package install

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
)

// Unpacker downloads the archive at url, checks that its sha256 is sha, and unpacks it into dir, which it makes. It
// leaves dir absent when it fails. fetchArchive is the real one; tests inject fakes.
type Unpacker func(ctx context.Context, url, sha, dir string, log io.Writer) error

// maxUnpacked bounds what an archive may unpack to, so a hostile or corrupt one cannot fill the disk.
const maxUnpacked = 16 << 30

// fetchArchive downloads url to a file beside dir while hashing it, refuses it when the hash is not sha, unpacks it
// into a temporary directory and renames that to dir, so dir is there whole or not at all.
func fetchArchive(ctx context.Context, url, sha, dir string, log io.Writer) error {
	parent := filepath.Dir(dir)
	if err := os.MkdirAll(parent, 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(parent, ".download-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	defer tmp.Close()

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return err
	}
	fmt.Fprintf(log, "vesta install: downloading %s\n", url)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return fmt.Errorf("download %s: %w", url, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("download %s: %s", url, resp.Status)
	}
	h := sha256.New()
	if _, err := io.Copy(io.MultiWriter(tmp, h), resp.Body); err != nil {
		return fmt.Errorf("download %s: %w", url, err)
	}
	if got := hex.EncodeToString(h.Sum(nil)); got != sha {
		return fmt.Errorf("download %s: sha256 is %s, the launch pins %s", url, got, sha)
	}
	fmt.Fprintf(log, "vesta install: sha256 %s verified, unpacking into %s\n", sha, dir)
	if _, err := tmp.Seek(0, io.SeekStart); err != nil {
		return err
	}
	stage, err := os.MkdirTemp(parent, ".unpack-*")
	if err != nil {
		return err
	}
	defer os.RemoveAll(stage)
	if err := untar(tmp, stage); err != nil {
		return fmt.Errorf("unpack %s: %w", url, err)
	}
	if err := os.RemoveAll(dir); err != nil {
		return err
	}
	return os.Rename(stage, dir)
}

// untar unpacks a gzipped tar stream into dir. It refuses a path or a link that leaves dir, and anything but files,
// directories and symbolic links.
func untar(r io.Reader, dir string) error {
	gz, err := gzip.NewReader(r)
	if err != nil {
		return err
	}
	defer gz.Close()
	tr := tar.NewReader(gz)
	var total int64
	for {
		h, err := tr.Next()
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return err
		}
		dst, err := inside(dir, h.Name)
		if err != nil {
			return err
		}
		switch h.Typeflag {
		case tar.TypeDir:
			if err := os.MkdirAll(dst, 0o755); err != nil {
				return err
			}
		case tar.TypeReg:
			if total += h.Size; total > maxUnpacked {
				return fmt.Errorf("unpacks to more than %d GiB", maxUnpacked>>30)
			}
			if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
				return err
			}
			f, err := os.OpenFile(dst, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, os.FileMode(h.Mode).Perm()|0o600)
			if err != nil {
				return err
			}
			_, err = io.Copy(f, tr)
			if cerr := f.Close(); err == nil {
				err = cerr
			}
			if err != nil {
				return err
			}
		case tar.TypeSymlink:
			if filepath.IsAbs(h.Linkname) {
				return fmt.Errorf("link %s -> %s: absolute target", h.Name, h.Linkname)
			}
			if _, err := inside(dir, filepath.Join(filepath.Dir(h.Name), h.Linkname)); err != nil {
				return fmt.Errorf("link %s -> %s: %w", h.Name, h.Linkname, err)
			}
			if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
				return err
			}
			if err := os.Symlink(h.Linkname, dst); err != nil {
				return err
			}
		case tar.TypeXGlobalHeader:
		default:
			return fmt.Errorf("%s: unsupported entry type %q", h.Name, h.Typeflag)
		}
	}
}

// inside is name joined to dir, or an error when it is not inside dir.
func inside(dir, name string) (string, error) {
	p := filepath.Join(dir, name)
	if p != dir && !strings.HasPrefix(p, dir+string(filepath.Separator)) {
		return "", fmt.Errorf("%s: path leaves the archive's directory", name)
	}
	return p, nil
}
