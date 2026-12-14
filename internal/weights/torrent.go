package weights

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/vestahq/vesta/internal/config"
	"github.com/vestahq/vesta/internal/cookbook"
)

// stageDir is where the torrent source downloads, inside the weights directory so that moving a verified file into
// place is a rename on one file system and nothing unverified is ever at a file's path.
const stageDir = ".torrent-staging"

// metadataWait and stallWait bound aria2c: the seconds it may look for a magnet's metadata, and a download that moves
// no bytes. Neither is a total: a slow download of a large file is not cut. Tests shorten them.
var (
	metadataWait = 300
	stallWait    = 300
)

// torrentSource downloads the files from the swarm of a magnet in the weights lock with aria2c, a subprocess of the
// daemon: it never seeds (--seed-time=0), never reads a web seed, and takes only the files asked for. What arrives is
// hashed against the lock before it moves out of the staging directory.
type torrentSource struct {
	aria2     string
	maxUpload string
	magnets   []LockSource
}

func (torrentSource) Name() string { return config.SourceTorrent }

func (t torrentSource) Fetch(ctx context.Context, w cookbook.Weights, files []entry, dir string, log io.Writer) ([]entry, error) {
	if _, err := exec.LookPath(t.aria2); err != nil {
		return nil, fmt.Errorf("%s is not installed: install aria2, or set torrent.aria2c in host.json", t.aria2)
	}
	var errs []error
	for _, m := range t.magnets {
		done, err := t.fetchMagnet(ctx, m, files, dir, log)
		if err == nil {
			return done, nil
		}
		if ctx.Err() != nil {
			return done, err
		}
		errs = append(errs, err)
		if len(done) > 0 {
			return done, errors.Join(errs...)
		}
	}
	if len(errs) == 1 {
		return nil, errs[0]
	}
	return nil, errors.Join(errs...)
}

// fetchMagnet gets files from the swarm of m: its metadata, the index aria2c gives each wanted file, the selected files,
// then each file hashed and moved into place. The staging directory is removed once every file is in place; after a
// failure it stays for aria2c to resume.
func (t torrentSource) fetchMagnet(ctx context.Context, m LockSource, files []entry, dir string, log io.Writer) ([]entry, error) {
	stage := filepath.Join(dir, stageDir)
	if err := os.MkdirAll(stage, 0o755); err != nil {
		return nil, err
	}
	torrent, err := t.metadata(ctx, m, stage, log)
	if err != nil {
		return nil, err
	}
	listed, err := t.list(ctx, torrent)
	if err != nil {
		return nil, err
	}
	// A torrent may hold fewer files than the revision (Pirate Face leaves out dot files): it supplies those it has, and
	// the error names the rest for the next source.
	var idx []string
	var have []entry
	var staged []string
	var errs []error
	for _, e := range files {
		n, rel, ok := listed.find(e.Path)
		if !ok {
			errs = append(errs, fmt.Errorf("%s: the torrent does not contain it", e.Path))
			continue
		}
		idx = append(idx, strconv.Itoa(n))
		have = append(have, e)
		staged = append(staged, filepath.Join(stage, filepath.FromSlash(rel)))
	}
	if len(have) == 0 {
		os.RemoveAll(stage) // only the metadata is in it
		return nil, errors.Join(errs...)
	}
	files = have
	fmt.Fprintf(log, "  torrent: %d of %d files are in %s\n", len(have), len(have)+len(errs), shortMagnet(m))
	args := []string{
		"--dir=" + stage, "--select-file=" + strings.Join(idx, ","),
		"--seed-time=0", "--max-upload-limit=" + t.maxUpload, "--bt-stop-timeout=" + strconv.Itoa(stallWait),
		"--file-allocation=none", "--continue=true", "--auto-file-renaming=false",
		"--allow-overwrite=true", "--bt-enable-lpd=false", "--summary-interval=30", "--console-log-level=warn",
		"--download-result=hide",
	}
	if trs := trackers(m.Magnet); len(trs) > 0 {
		args = append(args, "--bt-tracker="+strings.Join(trs, ","))
	}
	if err := t.run(ctx, append(args, torrent), log, nil); err != nil {
		return nil, fmt.Errorf("aria2c: %w", err)
	}
	var done []entry
	missing := len(errs) // files the torrent lacks: not a reason to keep what it downloaded
	for i, e := range files {
		got, want, err := hashFile(staged[i], e)
		if err == nil && got != want {
			os.Remove(staged[i])
			dropControl(stage) // aria2c would trust its record of the pieces the bad file held
			err = fmt.Errorf("%s: torrent bytes hash %s, the listing has %s", e.Path, got, want)
		}
		if err != nil {
			errs = append(errs, err)
			continue
		}
		dst := filepath.Join(dir, e.Path)
		if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
			return done, err
		}
		if err := os.Rename(staged[i], dst); err != nil {
			return done, err
		}
		done = append(done, e)
	}
	if len(errs) > missing { // a file that did not hash or could not be read: keep the staging for a look and a resume
		return done, errors.Join(errs...)
	}
	if err := os.RemoveAll(stage); err != nil {
		return done, err
	}
	return done, errors.Join(errs...)
}

// dropControl removes aria2c's control files (the record of which pieces are done) from stage, so that a later fetch
// downloads what a bad file held again instead of trusting it.
func dropControl(stage string) {
	found, _ := filepath.Glob(filepath.Join(stage, "*.aria2"))
	for _, f := range found {
		os.Remove(f)
	}
}

// metadata fetches m's torrent file into stage and returns its path. A torrent file of the magnet's infohash that an
// interrupted fetch left is reused; the others in stage are not this magnet's and go. The wait for peers to send the
// metadata is bounded by metadataWait, as aria2c would wait for ever.
func (t torrentSource) metadata(ctx context.Context, m LockSource, stage string, log io.Writer) (string, error) {
	if m.InfohashV1 != "" {
		keep := filepath.Join(stage, m.InfohashV1+".torrent")
		if _, err := os.Stat(keep); err == nil {
			return keep, nil
		}
	}
	stale, _ := filepath.Glob(filepath.Join(stage, "*.torrent"))
	for _, f := range stale {
		os.Remove(f)
	}
	fmt.Fprintf(log, "  torrent: looking for the swarm of %s\n", shortMagnet(m))
	mctx, cancel := context.WithTimeout(ctx, time.Duration(metadataWait)*time.Second)
	defer cancel()
	args := []string{"--bt-metadata-only=true", "--bt-save-metadata=true", "--dir=" + stage, "--seed-time=0",
		"--bt-enable-lpd=false", "--console-log-level=warn", "--download-result=hide"}
	if trs := trackers(m.Magnet); len(trs) > 0 {
		args = append(args, "--bt-tracker="+strings.Join(trs, ","))
	}
	if err := t.run(mctx, append(args, v1Magnet(m.Magnet)), log, nil); err != nil {
		if ctx.Err() == nil && mctx.Err() != nil {
			return "", fmt.Errorf("no peer sent the torrent's metadata in %ds", metadataWait)
		}
		return "", fmt.Errorf("aria2c, metadata: %w", err)
	}
	found, _ := filepath.Glob(filepath.Join(stage, "*.torrent"))
	if len(found) != 1 {
		return "", fmt.Errorf("aria2c saved %d torrent files for the magnet, want 1", len(found))
	}
	return found[0], nil
}

// torrentFiles is what aria2c -S lists: each file's 1-based index and its path under the download directory.
type torrentFiles []struct {
	n    int
	path string
}

var fileLine = regexp.MustCompile(`^\s*(\d+)\|(.+)$`)

// list reads the files of torrent with aria2c -S.
func (t torrentSource) list(ctx context.Context, torrent string) (torrentFiles, error) {
	var out bytes.Buffer
	if err := t.run(ctx, []string{"-S", torrent}, io.Discard, &out); err != nil {
		return nil, fmt.Errorf("aria2c -S: %w", err)
	}
	var files torrentFiles
	for _, line := range strings.Split(out.String(), "\n") {
		if m := fileLine.FindStringSubmatch(strings.TrimRight(line, "\r")); m != nil {
			n, _ := strconv.Atoi(m[1])
			files = append(files, struct {
				n    int
				path string
			}{n, strings.TrimPrefix(strings.TrimSpace(m[2]), "./")})
		}
	}
	if len(files) == 0 {
		return nil, errors.New("aria2c -S listed no files")
	}
	return files, nil
}

// find is the index and the path under the download directory of the file at p in the revision: a multi-file torrent
// keeps its files under one directory named after the torrent.
func (fs torrentFiles) find(p string) (n int, rel string, ok bool) {
	for _, f := range fs {
		if _, rest, cut := strings.Cut(f.path, "/"); cut && rest == p {
			return f.n, f.path, true
		}
	}
	return 0, "", false
}

// run runs aria2c with args; its output goes to stdout when given, else to log (with its errors).
func (t torrentSource) run(ctx context.Context, args []string, log io.Writer, stdout *bytes.Buffer) error {
	cmd := exec.CommandContext(ctx, t.aria2, args...)
	cmd.Stderr = log
	if stdout != nil {
		cmd.Stdout = stdout
	} else {
		cmd.Stdout = log
	}
	err := cmd.Run()
	if err != nil && ctx.Err() != nil {
		return ctx.Err()
	}
	return err
}

// v1Magnet is magnet without what aria2c has no use for and a link could trip it on: the BitTorrent v2 infohash (a hybrid
// torrent keeps its v1 one) and the web seeds, which the torrent source never reads.
func v1Magnet(magnet string) string {
	head, q, ok := strings.Cut(magnet, "?")
	if !ok {
		return magnet
	}
	vals, err := url.ParseQuery(q)
	if err != nil {
		return magnet
	}
	vals["xt"] = slices.DeleteFunc(vals["xt"], func(xt string) bool { return strings.HasPrefix(xt, "urn:btmh:") })
	delete(vals, "ws")
	if len(vals["xt"]) == 0 {
		return magnet
	}
	return head + "?" + vals.Encode()
}

// trackers are the announce URLs a magnet link carries; aria2c does not keep them in the metadata it saves.
func trackers(magnet string) []string {
	_, q, _ := strings.Cut(magnet, "?")
	vals, err := url.ParseQuery(q)
	if err != nil {
		return nil
	}
	return slices.Clone(vals["tr"])
}

// shortMagnet names a magnet in the log by its infohash: the lock's, else the btih of the link.
func shortMagnet(m LockSource) string {
	if m.InfohashV1 != "" {
		return m.InfohashV1
	}
	if _, q, ok := strings.Cut(m.Magnet, "?"); ok {
		if vals, err := url.ParseQuery(q); err == nil {
			for _, xt := range vals["xt"] {
				if h, ok := strings.CutPrefix(xt, "urn:btih:"); ok {
					return h
				}
			}
		}
	}
	return "a magnet"
}
