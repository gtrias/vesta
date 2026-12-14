package weights

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"

	"github.com/vestahq/vesta/internal/config"
	"github.com/vestahq/vesta/internal/cookbook"
	"github.com/vestahq/vesta/internal/fleet"
	"github.com/vestahq/vesta/internal/peerapi"
)

// peerSource is the other Hosts of the Fleet (hosts.json) that set serve_weights: each file is asked of each peer in
// order, with this Host's key for it, and the first answer whose bytes hash as listed wins. A peer that cannot be
// dialed is skipped for the rest of the fetch.
func peerSource(h config.Host) source {
	return peerSourceWith(h, func() (*fleet.Fleet, error) { return fleet.Open(config.ConfigDir(), h.Name) })
}

func peerSourceWith(h config.Host, open func() (*fleet.Fleet, error)) source {
	var (
		fl     *fleet.Fleet
		client = peerapi.New()
		opened bool
		openEr error
	)
	return blobSource{name: config.SourcePeers, candidates: func(w cookbook.Weights, e entry) []transfer {
		if !opened {
			fl, openEr = open()
			opened = true
		}
		if openEr != nil {
			return []transfer{failing(openEr)}
		}
		var out []transfer
		for _, p := range fl.Peers() {
			if client.Down(p.Name) {
				continue
			}
			out = append(out, peerTransfer(client, fl, p, w, e))
		}
		if len(out) == 0 {
			return []transfer{failing(errors.New("no peer to ask: hosts.json lists none that answers"))}
		}
		return out
	}}
}

// failing is a transfer that fails with err before it sends anything.
func failing(err error) transfer {
	return transfer{what: "peers", open: func(context.Context, http.Header) (*http.Response, error) { return nil, err },
		status: func(*http.Response, string) error { return err }}
}

// weightsPath is the route a peer serves file p of repo at revision on.
func weightsPath(repo, revision, p string) string {
	segs := strings.Split(p, "/")
	for i, s := range segs {
		segs[i] = url.PathEscape(s)
	}
	return peerapi.Weights + "/" + repo + "@" + revision + "/" + strings.Join(segs, "/")
}

func peerTransfer(client *peerapi.Client, fl *fleet.Fleet, p fleet.Peer, w cookbook.Weights, e entry) transfer {
	path := weightsPath(w.Repo, w.Revision, e.Path)
	return transfer{
		what: fmt.Sprintf("%s@%s: %s from host %s", w.Repo, w.Revision, e.Path, p.Name),
		open: func(ctx context.Context, header http.Header) (*http.Response, error) {
			ctx, cancel := context.WithCancel(ctx)
			res, err := client.Open(ctx, p, fl.Token, path, header)
			if err != nil {
				cancel()
				if pe, ok := errors.AsType[*peerapi.Error](err); ok && pe.Kind == peerapi.KindOutdated {
					return nil, errors.New("no copy (or an older vesta that cannot share)")
				}
				_, why := peerapi.Classify(err)
				return nil, errors.New(why)
			}
			res.Body = newIdleBody(res.Body, idleTimeout, cancel)
			return res, nil
		},
		status: func(resp *http.Response, what string) error { return fmt.Errorf("%s: %s", what, resp.Status) },
	}
}

// OpenShared opens the file at path in the store directory of repo at revision for a peer to read, with its size. Only a
// file the directory's manifest lists as verified at that size is shared; adopted directories, files being fetched and
// anything outside the manifest are not. The error wraps fs.ErrNotExist when there is no such file.
func OpenShared(h config.Host, repo, revision, path string) (*os.File, os.FileInfo, error) {
	w := cookbook.Weights{Repo: repo, Revision: revision}
	if err := check(w); err != nil {
		return nil, nil, fmt.Errorf("%w: %v", fs.ErrNotExist, err)
	}
	if !filepath.IsLocal(path) || IsAdopted(h, w) {
		return nil, nil, fs.ErrNotExist
	}
	dir := StoreDir(h, w)
	m, ok, err := ReadManifest(dir)
	if err != nil {
		return nil, nil, err
	}
	if !ok {
		return nil, nil, fs.ErrNotExist
	}
	var size int64 = -1
	for _, f := range m.Files {
		if f.Path == path {
			size = f.Size
		}
	}
	if size < 0 {
		return nil, nil, fs.ErrNotExist
	}
	f, err := os.Open(filepath.Join(dir, path))
	if err != nil {
		return nil, nil, err
	}
	fi, err := f.Stat()
	if err != nil || !fi.Mode().IsRegular() || fi.Size() != size {
		f.Close()
		return nil, nil, fs.ErrNotExist
	}
	return f, fi, nil
}
