package control

import (
	"errors"
	"fmt"
	"net"
	"net/http"
	"time"

	"github.com/vestahq/vesta/internal/clients"
	"github.com/vestahq/vesta/internal/httpjson"
)

// PairReply is what POST /ui/pair returns: the client name the code is for, one pairing URL per reachable
// listen address (non-loopback first), when the code expires, and whether the Host listens on loopback only.
type PairReply struct {
	Name    string    `json:"name"`
	URLs    []string  `json:"urls"`
	Expires time.Time `json:"expires"`
	// LoopbackOnly is true when every URL is a loopback address: no other device reaches them.
	LoopbackOnly bool `json:"loopback_only"`
}

// pairRoutes registers POST /ui/pair. It is reached only over the control socket: the UI's allowlist does not
// include it.
func pairRoutes(mux *http.ServeMux, d Deps) {
	mux.HandleFunc("POST /ui/pair", func(w http.ResponseWriter, r *http.Request) {
		if d.Pairing == nil {
			writeError(w, http.StatusServiceUnavailable, fmt.Errorf("pairing is not configured"))
			return
		}
		var req struct {
			Name string `json:"name"`
		}
		if !decode(w, r, &req) {
			return
		}
		if !clients.ValidName(req.Name) {
			writeError(w, http.StatusBadRequest, fmt.Errorf("client name %q: use lowercase letters, digits and dashes", req.Name))
			return
		}
		// Refuse a name held by another harness now, before a code is issued; consume checks it again.
		for _, c := range d.Keys.List() {
			if c.Name == req.Name && c.Harness != "web" {
				writeError(w, http.StatusConflict, fmt.Errorf("client %q already exists with harness %s", req.Name, c.Harness))
				return
			}
		}
		addrs, loopbackOnly, err := reachableListen(d.Host.Listen)
		if err != nil {
			writeError(w, http.StatusInternalServerError, err)
			return
		}
		code, expires := d.Pairing.Create(req.Name)
		urls := make([]string, 0, len(addrs))
		for _, a := range addrs {
			urls = append(urls, "http://"+a+"/ui/pair#code="+code)
		}
		httpjson.Write(w, http.StatusOK, PairReply{Name: req.Name, URLs: urls, Expires: expires, LoopbackOnly: loopbackOnly})
	})
}

// reachableListen returns the concrete listen addresses, non-loopback first (a tailnet or LAN address is the one
// another device reaches), and whether only loopback ones are left. Wildcards (empty host, 0.0.0.0, ::) are skipped
// because no other device can reach them by that address.
func reachableListen(listen []string) (addrs []string, loopbackOnly bool, err error) {
	var lan, loop []string
	for _, a := range listen {
		host, _, err := net.SplitHostPort(a)
		if err != nil {
			continue
		}
		ip := net.ParseIP(host)
		switch {
		case host == "" || (ip != nil && ip.IsUnspecified()):
			continue
		case host == "localhost" || (ip != nil && ip.IsLoopback()):
			loop = append(loop, a)
		default:
			lan = append(lan, a)
		}
	}
	addrs = append(lan, loop...)
	if len(addrs) == 0 {
		return nil, false, errors.New("no listen address to pair with: every configured address is a wildcard")
	}
	return addrs, len(lan) == 0, nil
}
