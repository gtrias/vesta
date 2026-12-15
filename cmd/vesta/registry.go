package main

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/vestahq/vesta/internal/config"
)

const (
	// registryURL is the public Registry (ADR 0016: shared, so Vesta only reads it).
	registryURL = "https://github.com/sybil-solutions/local-ai-registry"
	// registryTarball is its default branch as a tarball, for a machine without git.
	registryTarball = "https://api.github.com/repos/sybil-solutions/local-ai-registry/tarball"
	// maxRegistryTarball bounds what the tarball may unpack to.
	maxRegistryTarball = 2 << 30
)

func init() {
	commands["registry"] = command{usage: "registry update", run: runRegistry}
}

// registryRepoDir is where `vesta init` puts the Registry: a git clone, or the unpacked tarball without git. host.json's
// registry is its registry/ subdirectory.
func registryRepoDir() string { return filepath.Join(config.DataDir(), "registry-repo") }

// registryDir is the directory host.json's registry points at for a repo at repoDir.
func registryDir(repoDir string) string { return filepath.Join(repoDir, "registry") }

// gitRun runs git and returns its combined output; tests replace it.
var gitRun = func(ctx context.Context, args ...string) (string, error) {
	out, err := exec.CommandContext(ctx, "git", args...).CombinedOutput()
	return string(out), err
}

// registryTarballURL and registryHTTP are what fetchRegistryTarball reads; tests replace them.
var (
	registryTarballURL = registryTarball
	registryHTTP       = http.DefaultClient
)

// cloneRegistry puts a shallow clone of the Registry at dir (it must not exist). It writes into a temporary sibling and
// renames it, so dir is there whole or not at all.
func cloneRegistry(ctx context.Context, dir string) error {
	if err := os.MkdirAll(filepath.Dir(dir), 0o755); err != nil {
		return err
	}
	tmp, err := os.MkdirTemp(filepath.Dir(dir), ".registry-*")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmp)
	if out, err := gitRun(ctx, "clone", "--quiet", "--depth", "1", registryURL, tmp); err != nil {
		return fmt.Errorf("git clone %s: %v: %s", registryURL, err, strings.TrimSpace(out))
	}
	return os.Rename(tmp, dir)
}

// fetchRegistryTarball downloads the Registry's tarball and unpacks it at dir, replacing what is there. Like cloneRegistry
// it swaps whole.
func fetchRegistryTarball(ctx context.Context, dir string) error {
	if err := os.MkdirAll(filepath.Dir(dir), 0o755); err != nil {
		return err
	}
	tmp, err := os.MkdirTemp(filepath.Dir(dir), ".registry-*")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmp)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, registryTarballURL, nil)
	if err != nil {
		return err
	}
	resp, err := registryHTTP.Do(req)
	if err != nil {
		return fmt.Errorf("download the Registry: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("download the Registry: %s", resp.Status)
	}
	if err := untarStrip(resp.Body, tmp); err != nil {
		return fmt.Errorf("unpack the Registry: %w", err)
	}
	old := dir + ".old"
	os.RemoveAll(old)
	if err := os.Rename(dir, old); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	if err := os.Rename(tmp, dir); err != nil {
		os.Rename(old, dir)
		return err
	}
	os.RemoveAll(old)
	return nil
}

// untarStrip unpacks a gzipped tar into dir without its first path component (GitHub's tarballs hold one directory).
// It writes regular files and directories only and refuses a path that leaves dir.
func untarStrip(r io.Reader, dir string) error {
	gz, err := gzip.NewReader(r)
	if err != nil {
		return err
	}
	tr := tar.NewReader(io.LimitReader(gz, maxRegistryTarball))
	for {
		h, err := tr.Next()
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return err
		}
		_, rel, ok := strings.Cut(strings.TrimPrefix(h.Name, "./"), "/")
		if !ok || rel == "" {
			continue
		}
		dst := filepath.Join(dir, filepath.FromSlash(rel))
		if !strings.HasPrefix(dst, filepath.Clean(dir)+string(filepath.Separator)) {
			return fmt.Errorf("%q leaves the directory", h.Name)
		}
		switch h.Typeflag {
		case tar.TypeDir:
			err = os.MkdirAll(dst, 0o755)
		case tar.TypeReg:
			if err = os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
				return err
			}
			err = writeFrom(dst, tr, h.FileInfo().Mode().Perm()|0o600)
		}
		if err != nil {
			return err
		}
	}
}

func writeFrom(path string, r io.Reader, mode fs.FileMode) error {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, mode)
	if err != nil {
		return err
	}
	if _, err := io.Copy(f, r); err != nil {
		f.Close()
		return err
	}
	return f.Close()
}

// gitRoot is the directory with a .git at or above dir, or "".
func gitRoot(dir string) string {
	for d := dir; ; d = filepath.Dir(d) {
		if _, err := os.Stat(filepath.Join(d, ".git")); err == nil {
			return d
		}
		if filepath.Dir(d) == d {
			return ""
		}
	}
}

func runRegistry(args []string, out io.Writer) error {
	if len(args) == 0 || args[0] != "update" {
		return usageErr("registry", "")
	}
	if len(args) > 1 {
		return usageWhy("registry", "update", fmt.Sprintf("unexpected %q", args[1]))
	}
	h, err := config.Load(config.DefaultPath())
	if err != nil {
		return err
	}
	return registryUpdate(context.Background(), h, out)
}

// registryUpdate moves each Registry of h to its upstream's newest commit: `git pull --ff-only` for one in a git clone
// (a fast-forward only, so a clone with local commits is never merged), a new tarball for the one `vesta init` unpacked
// without git. A Registry that is neither is named and left alone. Nothing runs by itself: Registry updates are the
// user's call.
func registryUpdate(ctx context.Context, h config.Host, out io.Writer) error {
	if len(h.Registry) == 0 {
		return errors.New("host.json names no Registry; `vesta init` clones one")
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Minute)
	defer cancel()
	var failed []string
	for _, r := range h.Registry {
		root := gitRoot(r.Path)
		if inRepoDir(r.Path) {
			// init's own directory: a parent repo (dotfiles in $HOME) is not its clone.
			_, gerr := os.Stat(filepath.Join(registryRepoDir(), ".git"))
			if gerr != nil {
				root = ""
			}
		}
		switch {
		case root != "":
			o, err := gitRun(ctx, "-C", root, "pull", "--ff-only", "--quiet")
			if err != nil {
				fmt.Fprintf(out, "%s: git pull failed: %s\n", r.Name, strings.TrimSpace(o))
				failed = append(failed, r.Name)
				continue
			}
			fmt.Fprintf(out, "%s: updated (%s)\n", r.Name, root)
		case inRepoDir(r.Path):
			if err := fetchRegistryTarball(ctx, registryRepoDir()); err != nil {
				fmt.Fprintf(out, "%s: %v\n", r.Name, err)
				failed = append(failed, r.Name)
				continue
			}
			fmt.Fprintf(out, "%s: replaced by the newest tarball (%s)\n", r.Name, registryRepoDir())
		default:
			fmt.Fprintf(out, "%s: %s is not a git clone, so there is nothing to pull; update it where it came from\n", r.Name, r.Path)
		}
	}
	if len(failed) > 0 {
		return fmt.Errorf("could not update %s", strings.Join(failed, ", "))
	}
	return nil
}

// inRepoDir reports whether path is inside the directory `vesta init` manages.
func inRepoDir(path string) bool {
	return strings.HasPrefix(filepath.Clean(path)+string(filepath.Separator), registryRepoDir()+string(filepath.Separator))
}
