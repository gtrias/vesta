package weights

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync/atomic"
	"time"
)

// endpoint is the Hugging Face hub vesta fetches from: HF_ENDPOINT, as huggingface_hub reads it, else huggingface.co.
func endpoint() string {
	if e := os.Getenv("HF_ENDPOINT"); e != "" {
		return strings.TrimRight(e, "/")
	}
	return "https://huggingface.co"
}

// tokenFile is where huggingface_hub keeps its token: $HF_HOME/token, HF_HOME defaulting to
// $XDG_CACHE_HOME/huggingface, then ~/.cache/huggingface.
func tokenFile() string {
	home := os.Getenv("HF_HOME")
	if home == "" {
		cache := os.Getenv("XDG_CACHE_HOME")
		if cache == "" {
			if h, err := os.UserHomeDir(); err == nil {
				cache = filepath.Join(h, ".cache")
			}
		}
		home = filepath.Join(cache, "huggingface")
	}
	return filepath.Join(home, "token")
}

// token is HF_TOKEN, else the token in tokenFile, else "" (public repos need none).
func token() string {
	if t := os.Getenv("HF_TOKEN"); t != "" {
		return t
	}
	b, err := os.ReadFile(tokenFile())
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(b))
}

// treeEntry is one entry of a repo's tree at a commit. LFS files carry their sha256 in LFS.OID; OID is the git blob
// sha1 of the file as committed.
type treeEntry struct {
	Type string `json:"type"`
	Path string `json:"path"`
	Size int64  `json:"size"`
	OID  string `json:"oid"`
	LFS  *struct {
		OID string `json:"oid"`
	} `json:"lfs"`
}

// The hub's timeouts. A body is large, so the client has no overall Timeout: dialling and the reply's headers are
// bounded, and a body that sends nothing for idleTimeout is cut (idleBody). Tests shorten idleTimeout.
const (
	dialTimeout   = 30 * time.Second
	headerTimeout = 60 * time.Second
)

var idleTimeout = 60 * time.Second

var client = &http.Client{Transport: &http.Transport{
	Proxy:                 http.ProxyFromEnvironment,
	DialContext:           (&net.Dialer{Timeout: dialTimeout, KeepAlive: 30 * time.Second}).DialContext,
	TLSHandshakeTimeout:   10 * time.Second,
	ResponseHeaderTimeout: headerTimeout,
	ForceAttemptHTTP2:     true,
	MaxIdleConns:          4,
	IdleConnTimeout:       90 * time.Second,
}}

// stallError is a body that sent nothing for the window. The bytes before it stay in the .part.
type stallError struct{ window time.Duration }

func (e stallError) Error() string {
	w := e.window.String()
	if e.window >= time.Second {
		w = strconv.Itoa(int(e.window.Round(time.Second).Seconds())) + "s"
	}
	return "no data for " + w + "; run vesta install again to resume"
}

// idleBody is a response body that fails with a stallError when a Read waits longer than the window for bytes, by
// cancelling the request, and cancels the request when closed.
type idleBody struct {
	rc      io.ReadCloser
	window  time.Duration
	cancel  context.CancelFunc
	timer   *time.Timer
	stalled atomic.Bool
}

func newIdleBody(rc io.ReadCloser, window time.Duration, cancel context.CancelFunc) *idleBody {
	b := &idleBody{rc: rc, window: window, cancel: cancel}
	b.timer = time.AfterFunc(time.Hour, func() {
		b.stalled.Store(true)
		cancel()
	})
	b.timer.Stop()
	return b
}

func (b *idleBody) Read(p []byte) (int, error) {
	b.timer.Reset(b.window)
	n, err := b.rc.Read(p)
	b.timer.Stop()
	if err != nil && err != io.EOF && b.stalled.Load() {
		err = stallError{b.window}
	}
	return n, err
}

func (b *idleBody) Close() error {
	b.timer.Stop()
	err := b.rc.Close()
	b.cancel()
	return err
}

// get sends a GET with the hub token. A redirect to another host (the CDN) drops the token, as net/http does.
func get(ctx context.Context, u string, header http.Header) (*http.Response, error) {
	return doGet(ctx, u, header, token())
}

// getPlain sends a GET that carries no credentials: the token is the hub's, and goes to no other host.
func getPlain(ctx context.Context, u string, header http.Header) (*http.Response, error) {
	return doGet(ctx, u, header, "")
}

func doGet(ctx context.Context, u string, header http.Header, token string) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return nil, err
	}
	for k, v := range header {
		req.Header[k] = v
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	ctx, cancel := context.WithCancel(ctx)
	resp, err := client.Do(req.WithContext(ctx))
	if err != nil {
		cancel()
		return nil, err
	}
	resp.Body = newIdleBody(resp.Body, idleTimeout, cancel)
	return resp, nil
}

// statusError is the error of a reply that is not a success, what saying what was asked. A gated or private repo
// answers 401 or 403.
func statusError(resp *http.Response, what string) error {
	if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
		return fmt.Errorf("%s: %s: the repo is gated or private: set HF_TOKEN, or put a token in %s", what, resp.Status,
			tokenFile())
	}
	return fmt.Errorf("%s: %s", what, resp.Status)
}

var nextLink = regexp.MustCompile(`<([^>]+)>;\s*rel="next"`)

// tree lists every file and directory of repo at revision, following the hub's pages.
func tree(ctx context.Context, repo, revision string) ([]treeEntry, error) {
	u := fmt.Sprintf("%s/api/models/%s/tree/%s?recursive=1", endpoint(), repo, revision)
	var all []treeEntry
	for u != "" {
		resp, err := get(ctx, u, nil)
		if err != nil {
			return nil, err
		}
		if resp.StatusCode != http.StatusOK {
			resp.Body.Close()
			return nil, statusError(resp, "the tree of "+repo+"@"+revision)
		}
		var page []treeEntry
		err = json.NewDecoder(resp.Body).Decode(&page)
		resp.Body.Close()
		if err != nil {
			return nil, fmt.Errorf("the tree of %s@%s: %w", repo, revision, err)
		}
		all = append(all, page...)
		u = ""
		if m := nextLink.FindStringSubmatch(resp.Header.Get("Link")); m != nil {
			u = m[1]
		}
	}
	return all, nil
}

// resolveURL is where the hub serves file p of repo at revision.
func resolveURL(repo, revision, p string) string {
	segs := strings.Split(p, "/")
	for i, s := range segs {
		segs[i] = url.PathEscape(s)
	}
	return fmt.Sprintf("%s/%s/resolve/%s/%s", endpoint(), repo, revision, strings.Join(segs, "/"))
}
