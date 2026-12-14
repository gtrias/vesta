package weights

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"path/filepath"
	"slices"
	"strings"

	"github.com/vestahq/vesta/internal/config"
	"github.com/vestahq/vesta/internal/cookbook"
)

// source is a place weights come from. Fetch leaves each of files that it supplies at dir/<path>, its bytes hashed as
// the file's entry says, and returns those; the error says why it stopped short of all of them. A source never decides
// what is correct: the entry does.
type source interface {
	Name() string
	Fetch(ctx context.Context, w cookbook.Weights, files []entry, dir string, log io.Writer) (done []entry, err error)
}

// sourcesFor builds the sources h is configured to fetch w from, in order, and the reasons for those it left out: a
// source that has nothing to offer for this revision.
func sourcesFor(h config.Host, w cookbook.Weights) (srcs []source, left []string, err error) {
	lock, err := ReadLock(h.Cookbook)
	if err != nil {
		return nil, nil, err
	}
	le, locked := lock[key(w)]
	for _, name := range h.FetchSources() {
		switch name {
		case config.SourceHF:
			srcs = append(srcs, hfSource())
		case config.SourcePeers:
			if !locked {
				left = append(left, "peers: no weights lock entry, so a peer's bytes could not be checked; run vesta cookbook lock")
				continue
			}
			srcs = append(srcs, peerSource(h))
		case config.SourceHTTP:
			if urls := le.sourcesOf(LockHTTP); len(urls) > 0 {
				srcs = append(srcs, httpSource(urls))
			} else {
				left = append(left, "http: the weights lock lists no http source for this revision")
			}
		case config.SourceTorrent:
			if ts := le.sourcesOf(LockTorrent); len(ts) > 0 {
				srcs = append(srcs, torrentSource{aria2: h.Torrent.Aria2(), maxUpload: h.Torrent.Upload(), magnets: ts})
			} else if locked {
				left = append(left, "torrent: the weights lock lists no torrent for this revision")
			} else {
				left = append(left, "torrent: no weights lock entry; run vesta cookbook lock")
			}
		}
	}
	return srcs, left, nil
}

// fetchFrom gets pending, files that are not in place, from h's sources in order, each source those the earlier ones
// did not supply. It returns what arrived verified; the error is the one source's own when only one ran, else every
// source's verdict. A cancelled ctx ends it with that source's error.
func fetchFrom(ctx context.Context, h config.Host, w cookbook.Weights, dir string, pending []entry, log io.Writer) ([]entry, error) {
	srcs, left, err := sourcesFor(h, w)
	if err != nil {
		return nil, err
	}
	var got []entry
	var verdicts []string
	var last error
	for _, s := range srcs {
		if len(pending) == 0 {
			break
		}
		if len(srcs) > 1 {
			fmt.Fprintf(log, "weights %s: %d files from %s\n", key(w), len(pending), s.Name())
		}
		done, err := s.Fetch(ctx, w, pending, dir, log)
		got = append(got, done...)
		pending = slices.DeleteFunc(pending, func(e entry) bool {
			return slices.ContainsFunc(done, func(d entry) bool { return d.Path == e.Path })
		})
		if err == nil && len(pending) > 0 {
			err = fmt.Errorf("did not supply %s", pending[0].Path)
		}
		if err != nil {
			if ctx.Err() != nil {
				return got, err
			}
			last = err
			verdicts = append(verdicts, s.Name()+": "+err.Error())
			fmt.Fprintf(log, "  %s: %v\n", s.Name(), err)
		}
	}
	if len(pending) == 0 {
		return got, nil
	}
	if len(srcs) == 1 && len(left) == 0 && last != nil {
		return got, last
	}
	return got, fmt.Errorf("%s: %d files from no source: %s", key(w), len(pending), strings.Join(append(verdicts, left...), "; "))
}

// blobSource fetches each file over HTTP from the first of its candidates that gives bytes with the listed hash.
type blobSource struct {
	name       string
	candidates func(w cookbook.Weights, e entry) []transfer
}

func (s blobSource) Name() string { return s.name }

func (s blobSource) Fetch(ctx context.Context, w cookbook.Weights, files []entry, dir string, log io.Writer) ([]entry, error) {
	var done []entry
	for _, e := range files {
		dst := filepath.Join(dir, e.Path)
		var errs []error
		ok := false
		for _, tr := range s.candidates(w, e) {
			err := download(ctx, tr, e, dst, log)
			if err == nil {
				ok = true
				break
			}
			if ctx.Err() != nil {
				return done, err
			}
			errs = append(errs, err)
		}
		if !ok {
			switch len(errs) {
			case 0:
				return done, fmt.Errorf("%s: %s has nothing to try", e.Path, s.name)
			case 1:
				return done, errs[0]
			}
			return done, fmt.Errorf("%s: %w", e.Path, errors.Join(errs...))
		}
		done = append(done, e)
	}
	return done, nil
}

// hfSource is the Hugging Face hub (or the mirror HF_ENDPOINT names), with its token.
func hfSource() source {
	return blobSource{name: config.SourceHF, candidates: func(w cookbook.Weights, e entry) []transfer {
		u := resolveURL(w.Repo, w.Revision, e.Path)
		return []transfer{{
			what:   fmt.Sprintf("%s@%s: %s", w.Repo, w.Revision, e.Path),
			open:   func(ctx context.Context, header http.Header) (*http.Response, error) { return get(ctx, u, header) },
			status: statusError,
		}}
	}}
}

// httpSource is the http URL templates of the weights lock, tried in order for each file, with no credentials.
func httpSource(srcs []LockSource) source {
	return blobSource{name: config.SourceHTTP, candidates: func(w cookbook.Weights, e entry) []transfer {
		var out []transfer
		for _, s := range srcs {
			u := expandURL(s.URL, w, e.Path)
			out = append(out, transfer{
				what: fmt.Sprintf("%s@%s: %s from %s", w.Repo, w.Revision, e.Path, hostOf(u)),
				open: func(ctx context.Context, header http.Header) (*http.Response, error) {
					return getPlain(ctx, u, header)
				},
				status: func(resp *http.Response, what string) error { return fmt.Errorf("%s: %s", what, resp.Status) },
			})
		}
		return out
	}}
}

// expandURL fills a template's {repo}, {revision} and {path}; the path's segments are escaped.
func expandURL(tmpl string, w cookbook.Weights, p string) string {
	segs := strings.Split(p, "/")
	for i, s := range segs {
		segs[i] = url.PathEscape(s)
	}
	return strings.NewReplacer("{repo}", w.Repo, "{revision}", w.Revision, "{path}", strings.Join(segs, "/")).Replace(tmpl)
}

func hostOf(u string) string {
	if p, err := url.Parse(u); err == nil && p.Host != "" {
		return p.Host
	}
	return u
}
