package control

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httputil"
	"net/url"
	"strings"

	"github.com/vestahq/vesta/internal/fleet"
	"github.com/vestahq/vesta/internal/httpjson"
	"github.com/vestahq/vesta/internal/peerapi"
)

// WritePeerFailure replies 502 with {"error", "code"}: a peer's failure, never a 401 the caller would take for its own.
// peerapi.Classify says which code and what to tell; err is an *peerapi.Error.
func WritePeerFailure(w http.ResponseWriter, err error) {
	bucket, msg := peerapi.Classify(err)
	writePeer(w, bucket, msg)
}

func writePeer(w http.ResponseWriter, bucket peerapi.Bucket, msg string) {
	httpjson.Write(w, http.StatusBadGateway, map[string]string{"error": msg, "code": string(bucket)})
}

// bareNoRoute reports whether res's body is exactly the peer endpoint's answer to a route outside its allowlist, in
// either shape the endpoint writes it, and leaves the body readable. No route of the control API answers this text.
func bareNoRoute(res *http.Response) bool {
	head, _ := io.ReadAll(io.LimitReader(res.Body, 512))
	res.Body = struct {
		io.Reader
		io.Closer
	}{io.MultiReader(bytes.NewReader(head), res.Body), res.Body}
	var b struct {
		Error json.RawMessage `json:"error"`
	}
	if json.Unmarshal(head, &b) != nil {
		return false
	}
	var msg string
	var obj struct {
		Message string `json:"message"`
	}
	if json.Unmarshal(b.Error, &msg) == nil {
		return msg == NoSuchRoute
	}
	return json.Unmarshal(b.Error, &obj) == nil && obj.Message == NoSuchRoute
}

// NoSuchRoute is the text of a peer endpoint's 404 for a route outside its allowlist.
const NoSuchRoute = "no such route"

// Forward is one control route called on a peer Host with this Host's key for it. The web UI's Host switcher and
// `vesta --host` both use it.
type Forward struct {
	Peer  fleet.Peer
	Token string
	Route string // the control route without any prefix, such as "/ps"; the caller has checked PeerRoute
	// Transport has no response timeout: a stream stays open and a start may wait minutes. Nil uses peerapi's.
	Transport http.RoundTripper
	// Scrub removes from the outgoing headers what must not reach the peer (a browser's cookie); nil removes nothing.
	Scrub func(http.Header)
}

// ServeHTTP sends r to the peer's /v1/vesta/control route, streaming the reply as it comes. A failure that is the
// peer's, not the route's, is a 502 (WritePeerFailure): the peer did not answer, runs an older vesta, or refused the key.
// The call ends when r's context does.
func (f Forward) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	name := f.Peer.Name
	target, err := url.Parse(strings.TrimSuffix(f.Peer.URL, "/") + peerapi.ControlPrefix + f.Route)
	if err != nil {
		writePeer(w, peerapi.BucketUnreachable, "bad address for "+name+": "+err.Error())
		return
	}
	target.RawQuery = r.URL.RawQuery
	tr := f.Transport
	if tr == nil {
		tr = (*peerapi.Client)(nil).HTTP().Transport
	}
	rp := &httputil.ReverseProxy{
		Rewrite: func(pr *httputil.ProxyRequest) {
			pr.Out.URL = target
			pr.Out.Host = ""
			if f.Scrub != nil {
				f.Scrub(pr.Out.Header)
			}
			pr.Out.Header.Set("Authorization", "Bearer "+f.Token)
		},
		Transport:     tr,
		FlushInterval: -1,
		ModifyResponse: func(res *http.Response) error {
			if res.Header.Get(ReplyHeader) != "" {
				// An older vesta marks its reply before it checks the route, so its "no such route" carries the header.
				if res.StatusCode == http.StatusNotFound && bareNoRoute(res) {
					return &peerapi.Error{Host: name, Kind: peerapi.KindOutdated}
				}
				return nil
			}
			switch res.StatusCode {
			case http.StatusUnauthorized, http.StatusForbidden:
				return &peerapi.Error{Host: name, Kind: peerapi.KindBadKey}
			case http.StatusNotFound:
				return &peerapi.Error{Host: name, Kind: peerapi.KindOutdated}
			}
			return nil
		},
		ErrorHandler: func(w http.ResponseWriter, r *http.Request, err error) {
			if pe, ok := errors.AsType[*peerapi.Error](err); ok {
				WritePeerFailure(w, pe)
				return
			}
			if r.Context().Err() != nil { // the caller left, or this Host is stopping: nobody may take this for a success
				httpjson.Error(w, http.StatusServiceUnavailable, "call to "+name+" cancelled")
				return
			}
			WritePeerFailure(w, &peerapi.Error{Host: name, Kind: peerapi.KindUnreachable, Err: err})
		},
	}
	rp.ServeHTTP(w, r)
}
