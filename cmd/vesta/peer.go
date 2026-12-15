package main

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"

	"github.com/vestahq/vesta/internal/fleet"
)

func init() {
	commands["peer"] = command{
		usage: "peer join | peer leave --name NAME  (run by host add and host rm over SSH)",
		run:   runPeer,
	}
}

func runPeer(args []string, out io.Writer) error {
	switch {
	case len(args) == 1 && args[0] == "join":
		return peerJoin(call, os.Stdin, out)
	case len(args) == 3 && args[0] == "leave" && args[1] == "--name":
		return peerLeave(args[2], call)
	}
	return fmt.Errorf("usage: vesta peer join | peer leave --name NAME: %w", errUsage)
}

// peerJoin is the joined Host's half of host add: it reads the adding Host's lines from in and answers on out. out is
// the protocol channel, so nothing else may be written to it; errors also go to stderr through main.
func peerJoin(ctl ctlFunc, in io.Reader, out io.Writer) error {
	enc := json.NewEncoder(out)
	dec := json.NewDecoder(bufio.NewReader(in))
	refuse := func(err error) error {
		_ = enc.Encode(joinReply{Error: err.Error()})
		return err
	}
	var hello joinHello
	if err := dec.Decode(&hello); err != nil {
		return refuse(fmt.Errorf("read join request: %w", err))
	}
	var me hostsReply
	if err := ctl(http.MethodGet, "/hosts", nil, &me); err != nil {
		return refuse(err)
	}
	if me.Self.URL == "" {
		return refuse(fmt.Errorf("%s listens only on loopback: add an address the other Hosts can reach (a LAN or Tailscale address) to host.json listen", me.Self.Name))
	}
	if hello.Name == me.Self.Name {
		return refuse(fmt.Errorf("both Hosts are named %s; rename one in its host.json", hello.Name))
	}
	var added struct {
		KeyPath string `json:"key_path"`
	}
	if err := ctl(http.MethodPost, "/hosts", fleet.Peer{Name: hello.Name, URL: hello.URL, Cards: hello.Cards}, &added); err != nil {
		return refuse(err)
	}
	// From here this Host holds new state for the adding Host: it keeps it only once the exchange is over.
	name := url.PathEscape(hello.Name)
	committed := false
	defer func() {
		if !committed {
			_ = ctl(http.MethodPost, "/hosts/"+name+"/rollback", nil, nil)
		}
	}()
	token, err := readToken(added.KeyPath)
	if err != nil {
		return refuse(err)
	}
	if err := enc.Encode(joinReply{Name: me.Self.Name, URL: me.Self.URL, Cards: me.Self.Cards, Token: token}); err != nil {
		return err
	}
	fail := func(err error) error {
		_ = enc.Encode(joinAck{Error: err.Error()})
		return err
	}
	var tok joinToken
	if err := dec.Decode(&tok); err != nil {
		return fail(fmt.Errorf("read token: %w", err))
	}
	if err := ctl(http.MethodPut, "/hosts/"+name+"/token", tok, nil); err != nil {
		return fail(err)
	}
	if err := ctl(http.MethodPost, "/hosts/"+name+"/commit", nil, nil); err != nil {
		return fail(err)
	}
	committed = true
	return enc.Encode(joinAck{OK: true})
}

// peerLeave forgets Host name, if this Host knows it.
func peerLeave(name string, ctl ctlFunc) error {
	var me hostsReply
	if err := ctl(http.MethodGet, "/hosts", nil, &me); err != nil {
		return err
	}
	for _, p := range me.Hosts {
		if p.Name == name {
			return ctl(http.MethodDelete, "/hosts/"+url.PathEscape(name), nil, nil)
		}
	}
	return nil
}
