package main

import (
	"bufio"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"text/tabwriter"
	"time"

	"github.com/vestahq/vesta/internal/config"
	"github.com/vestahq/vesta/internal/control"
	"github.com/vestahq/vesta/internal/fleet"
	"github.com/vestahq/vesta/internal/peerapi"
)

const hostUsage = `host add SSH-TARGET [--remote-vesta PATH]
host rm NAME [--remote-vesta PATH]
host ls
host check [--deep]`

// defaultRemoteVESTA is where vesta.service runs vesta; non-interactive SSH shells do not have ~/.local/bin on PATH.
const defaultRemoteVESTA = "~/.local/bin/vesta"

func init() {
	commands["host"] = command{usage: hostUsage, json: true, run: runHost, flags: func(sub string) *flag.FlagSet {
		switch sub {
		case "add", "rm":
			fs, _ := hostTargetFlags()
			return fs
		case "check":
			fs, _ := doctorFlags()
			return fs
		}
		return nil
	}}
}

// ctlFunc sends one request to a control API, as call does. Tests point each Host at its own handler.
type ctlFunc func(method, path string, body, out any) error

// session is one vesta command running on another Host: write to In, read Out to EOF, then Wait. Kill ends the process
// when the session is stuck; tests without a process leave it nil.
type session struct {
	In   io.WriteCloser
	Out  io.Reader
	Wait func() error
	Kill func()
}

// joinDeadline bounds a whole host add or the SSH half of host rm: ssh itself gives up on a Host that is off after
// sshConnectTimeout, and this ends a peer that connected and then says nothing. Tests shorten it.
var joinDeadline = 60 * time.Second

// sshConnectTimeout is how long ssh waits to connect, in seconds.
const sshConnectTimeout = 10

// sshArgs is the ssh command line that runs `remote args...` on target. BatchMode makes a missing key fail instead of
// asking; the timeouts make a Host that is off or went away mid-session fail in seconds, not in ssh's two minutes.
func sshArgs(target, remote string, args ...string) []string {
	return append([]string{
		"-o", "BatchMode=yes",
		"-o", fmt.Sprintf("ConnectTimeout=%d", sshConnectTimeout),
		"-o", "ServerAliveInterval=5", "-o", "ServerAliveCountMax=3",
		target, remote,
	}, args...)
}

// openSession starts `ssh -o BatchMode=yes TARGET REMOTE ARGS...` (see sshArgs). Its stderr is ours, so SSH and remote
// errors reach the user. Tests replace it.
var openSession = func(target, remote string, args ...string) (session, error) {
	cmd := exec.Command("ssh", sshArgs(target, remote, args...)...)
	cmd.Stderr = os.Stderr
	in, err := cmd.StdinPipe()
	if err != nil {
		return session{}, err
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		return session{}, err
	}
	if err := cmd.Start(); err != nil {
		return session{}, fmt.Errorf("ssh %s: %w", target, err)
	}
	return session{In: in, Out: out, Wait: cmd.Wait, Kill: func() { _ = cmd.Process.Kill() }}, nil
}

// end closes the session's stdin, drains its stdout and waits for it. The drain comes first: a pipe must be read to EOF
// before Wait, and a remote side still writing would otherwise block forever.
func (s session) end() error {
	s.In.Close()
	_, _ = io.Copy(io.Discard, s.Out)
	return s.Wait()
}

// guard ends the session if it is not over after d. The returned stop cancels that and says whether it had fired.
func (s session) guard(d time.Duration) (stop func() (expired bool)) {
	var fired atomic.Bool
	t := time.AfterFunc(d, func() {
		fired.Store(true)
		s.In.Close()
		if s.Kill != nil {
			s.Kill()
		}
	})
	return func() bool { t.Stop(); return fired.Load() }
}

// remoteHint says what to try when the remote vesta did not run: its exit 127 (command not found) or no output at all.
func remoteHint(remote string) string {
	return fmt.Sprintf("is vesta at %s on that Host? if it is elsewhere, pass --remote-vesta PATH", remote)
}

// hostsReply is GET /hosts.
type hostsReply struct {
	Self    fleet.Self   `json:"self"`
	Hosts   []fleet.Peer `json:"hosts"`
	Version string       `json:"version"` // the running daemon's vesta version; "" from a daemon that predates the field
}

// The JSON lines host add and peer join exchange (contract, "CLI wire protocol").
type joinHello struct {
	Name  string   `json:"name"`
	URL   string   `json:"url"`
	Cards []string `json:"cards"`
}

type joinReply struct {
	Name  string   `json:"name"`
	URL   string   `json:"url"`
	Cards []string `json:"cards"`
	Token string   `json:"token"` // the token the adding Host uses to call the joined one
	Error string   `json:"error,omitempty"`
}

type joinToken struct {
	Token string `json:"token"`
}

type joinAck struct {
	OK    bool   `json:"ok"`
	Error string `json:"error,omitempty"`
}

func runHost(args []string, out io.Writer) error {
	if len(args) == 0 {
		return usageErr("host", "")
	}
	switch args[0] {
	case "add":
		target, remote, err := parseTargetArgs("add", args[1:])
		if err != nil {
			return err
		}
		return hostAdd(target, remote, call, out)
	case "rm":
		name, remote, err := parseTargetArgs("rm", args[1:])
		if err != nil {
			return err
		}
		return hostRm(name, remote, call, out)
	case "ls":
		if len(args) != 1 {
			return usageErr("host", "ls")
		}
		return hostLs(call, out)
	case "check":
		return doctor("host", "check", args[1:], out)
	}
	return fmt.Errorf("unknown host command %q; %w", args[0], usageErr("host", ""))
}

// hostTargetFlags defines the flags of host add and host rm.
func hostTargetFlags() (fs *flag.FlagSet, remote *string) {
	fs = newFlagSet("host")
	remote = fs.String("remote-vesta", defaultRemoteVESTA, "where vesta is on the other Host: a `PATH` there")
	return fs, remote
}

// parseTargetArgs reads "ARG [--remote-vesta PATH]" of host's subcommand sub (add or rm). The argument comes first so
// the flag can follow it.
func parseTargetArgs(sub string, args []string) (string, string, error) {
	if len(args) == 0 || strings.HasPrefix(args[0], "-") {
		return "", "", usageErr("host", sub)
	}
	fs, remote := hostTargetFlags()
	if err := fs.Parse(args[1:]); err != nil {
		return "", "", usageWhy("host", sub, err.Error())
	}
	if fs.NArg() != 0 {
		return "", "", usageWhy("host", sub, fmt.Sprintf("unexpected arguments %q", fs.Args()))
	}
	return args[0], *remote, nil
}

// readToken reads a token from a 0600 key file on this Host.
func readToken(path string) (string, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(string(raw)), nil
}

// joinFailure is a host add that did not finish: what went wrong, and what state each side was left in, so a failed
// add never leaves the user guessing which direction still works.
type joinFailure struct {
	err   error
	here  string // this Host's state for the peer
	there string // the peer's state for this Host
}

func (f *joinFailure) Error() string {
	return fmt.Sprintf("%v\n  this Host: %s\n  the other Host: %s", f.err, f.here, f.there)
}

func (f *joinFailure) Unwrap() error { return f.err }

// joinReceipt is what host add reports: the peer as registered here, and what the probe after the join found wrong.
type joinReceipt struct {
	fleet.Peer
	Warning string `json:"warning,omitempty"`
}

// hostAdd registers this Host and the one at target with each other (spec "Registering Hosts"). Nothing is kept unless
// the whole exchange finishes: a failure puts this Host's entry, token and key for the peer back as they were, and the
// peer does the same on its side.
func hostAdd(target, remote string, ctl ctlFunc, out io.Writer) error {
	var me hostsReply
	if err := ctl(http.MethodGet, "/hosts", nil, &me); err != nil {
		return err
	}
	if me.Self.URL == "" {
		return fmt.Errorf("%s listens only on loopback: add an address the other Hosts can reach (a LAN or Tailscale address) to host.json listen, restart vesta serve, "+
			"and run host add again", me.Self.Name)
	}
	s, err := openSession(target, remote, "peer", "join")
	if err != nil {
		return err
	}
	stop := s.guard(joinDeadline)
	p, token, err := exchangeJoin(target, me.Self, s, ctl)
	werr := s.end()
	expired := stop()
	if err != nil {
		if f, ok := errors.AsType[*joinFailure](err); ok {
			switch {
			case expired:
				f.err = fmt.Errorf("ssh %s: no answer within %s; is the Host on, and does ssh reach it?", target, joinDeadline)
			case isEOF(f.err):
				f.err = fmt.Errorf("%w; %s", f.err, remoteHint(remote))
			}
		}
		return err
	}
	rc := joinReceipt{Peer: p, Warning: checkJoined(p, token)}
	if werr != nil { // the exchange finished and both sides kept the join; ssh's own exit is not what the user needs to act on
		if rc.Warning != "" {
			rc.Warning += "; "
		}
		rc.Warning += fmt.Sprintf("ssh %s ended with an error after the join finished: %v", target, werr)
	}
	if jsonOut {
		return printJSON(out, rc)
	}
	fmt.Fprintf(out, "added %s (%s) at %s; it knows %s too\n", p.Name, strings.Join(p.Cards, ", "), p.URL, me.Self.Name)
	if rc.Warning != "" {
		fmt.Fprintf(out, "warn: %s\n", rc.Warning)
	}
	return nil
}

func isEOF(err error) bool { return errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) }

// checkJoined asks the peer just added who it is, with the token it gave, and returns what looks wrong ("" when
// nothing): it does not answer at the URL it announced, or what answers there is another Host.
func checkJoined(p fleet.Peer, token string) string {
	pr := probePeer(context.Background(), p, token)
	switch {
	case pr.State != "up":
		return fmt.Sprintf("%s did not answer at %s (%s); it is registered, check that this Host can reach that address",
			p.Name, p.URL, cmp.Or(pr.Reason, pr.State))
	case pr.Host != "" && pr.Host != p.Name:
		return fmt.Sprintf("%s answers as %s; the URL it announced belongs to another Host", p.URL, pr.Host)
	}
	return ""
}

// exchangeJoin is host add's half of the JSON-line exchange with peer join. It returns the peer as registered here and
// the token for calling it. Every failure is a *joinFailure, and one after this Host registered the peer has rolled
// that registration back.
func exchangeJoin(target string, self fleet.Self, s session, ctl ctlFunc) (fleet.Peer, string, error) {
	enc := json.NewEncoder(s.In)
	dec := json.NewDecoder(bufio.NewReader(s.Out))
	unchanged := "nothing changed"
	pending := fmt.Sprintf("restores its side by itself when the SSH session ends, or within %s at the latest", control.DefaultJoinWindow)
	fail := func(err error) (fleet.Peer, string, error) {
		return fleet.Peer{}, "", &joinFailure{err: err, here: unchanged, there: pending}
	}
	if err := enc.Encode(joinHello{Name: self.Name, URL: self.URL, Cards: self.Cards}); err != nil {
		return fail(fmt.Errorf("send to %s: %w", target, err))
	}
	var rep joinReply
	if err := dec.Decode(&rep); err != nil {
		return fail(fmt.Errorf("peer join on %s gave no answer: %w", target, err))
	}
	if rep.Error != "" {
		return fleet.Peer{}, "", &joinFailure{err: fmt.Errorf("peer join on %s: %s", target, rep.Error),
			here: unchanged, there: "refused, nothing changed"}
	}
	p := fleet.Peer{Name: rep.Name, SSH: target, URL: rep.URL, Cards: rep.Cards}
	name := url.PathEscape(p.Name)
	var added struct {
		KeyPath string `json:"key_path"`
	}
	if err := ctl(http.MethodPost, "/hosts", p, &added); err != nil {
		return fail(err) // POST /hosts changes nothing when it fails
	}
	// From here this Host holds new state for the peer: any failure rolls it back.
	failBack := func(err error) (fleet.Peer, string, error) {
		return fleet.Peer{}, "", &joinFailure{err: err, here: rollBack(ctl, p.Name), there: pending}
	}
	if err := ctl(http.MethodPut, "/hosts/"+name+"/token", joinToken{Token: rep.Token}, nil); err != nil {
		return failBack(err)
	}
	mine, err := readToken(added.KeyPath)
	if err != nil {
		return failBack(err)
	}
	if err := enc.Encode(joinToken{Token: mine}); err != nil {
		return failBack(fmt.Errorf("send to %s: %w", target, err))
	}
	var ack joinAck
	if err := dec.Decode(&ack); err != nil {
		f := &joinFailure{err: fmt.Errorf("peer join on %s did not confirm: %w", target, err), here: rollBack(ctl, p.Name),
			there: fmt.Sprintf("unknown: it confirms last, so it may have kept this Host; run vesta host rm %s there, then add again", self.Name)}
		return fleet.Peer{}, "", f
	}
	if !ack.OK {
		f := &joinFailure{err: fmt.Errorf("peer join on %s: %s", target, ack.Error), here: rollBack(ctl, p.Name),
			there: "refused, it restored what it had"}
		return fleet.Peer{}, "", f
	}
	if err := ctl(http.MethodPost, "/hosts/"+name+"/commit", nil, nil); err != nil {
		return fleet.Peer{}, "", &joinFailure{err: err, here: rollBack(ctl, p.Name),
			there: "joined: it keeps this Host with the new key, which this Host no longer has; run host add again"}
	}
	return p, rep.Token, nil
}

// rollBack asks this Host's serve to put its state for peer name back and says what it found.
func rollBack(ctl ctlFunc, name string) string {
	var r struct {
		State string `json:"state"`
	}
	if err := ctl(http.MethodPost, "/hosts/"+url.PathEscape(name)+"/rollback", nil, &r); err != nil {
		return fmt.Sprintf("could not roll back (%v); it does so itself within %s", err, control.DefaultJoinWindow)
	}
	switch r.State {
	case "restored":
		return fmt.Sprintf("the entry, token and key for %s from before are back", name)
	case "removed":
		return fmt.Sprintf("%s was not known before and is not now", name)
	}
	return "nothing changed"
}

// hostRm removes peer name here, then asks it over SSH to forget this Host. Failing to reach it is a warning: this
// side is already clean.
func hostRm(name, remote string, ctl ctlFunc, out io.Writer) error {
	var me hostsReply
	if err := ctl(http.MethodGet, "/hosts", nil, &me); err != nil {
		return err
	}
	target := ""
	for _, p := range me.Hosts {
		if p.Name == name {
			target = p.SSH
		}
	}
	if err := ctl(http.MethodDelete, "/hosts/"+url.PathEscape(name), nil, nil); err != nil {
		return err
	}
	warning := ""
	stale := func(err error) string {
		why := err.Error()
		if ee, ok := errors.AsType[*exec.ExitError](err); ok && ee.ExitCode() == 127 {
			why += "; " + remoteHint(remote)
		}
		return fmt.Sprintf("%s may still list %s (%s); run `vesta host rm %s` there", name, me.Self.Name, why, me.Self.Name)
	}
	if target == "" {
		warning = fmt.Sprintf("no SSH target recorded for %s; run `vesta host rm %s` there too", name, me.Self.Name)
	} else if s, err := openSession(target, remote, "peer", "leave", "--name", me.Self.Name); err != nil {
		warning = stale(err)
	} else {
		stop := s.guard(joinDeadline)
		err := s.end()
		if stop() {
			err = fmt.Errorf("no answer within %s", joinDeadline)
		}
		if err != nil {
			warning = stale(err)
		}
	}
	if jsonOut {
		m := map[string]string{"removed": name}
		if warning != "" {
			m["warning"] = warning
		}
		return printJSON(out, m)
	}
	fmt.Fprintf(out, "removed %s\n", name)
	if warning != "" {
		fmt.Fprintf(out, "warn: %s\n", warning)
	}
	return nil
}

// peerProbe is what asking a peer's GET /v1/vesta/hello found.
type peerProbe struct {
	State   string   // "up", "down", "bad key" or "no key"
	Version string   // vesta's version, when the peer answered with one
	Host    string   // the name the peer calls itself, when it answered with one
	Cards   []string // the cards it reports, when it answered with them
	Down    string   // what its cards cannot do now ("gpu-unusable: ...", "gpu-lost: ..."), when it answered with that
	Reason  string   // why it is not plainly up: "timeout", "refused", "unreachable", an older vesta, a refused key
}

// hostProbeTimeout bounds one peer's probe. The peers are probed at once, so it bounds the whole of host ls: a peer
// that is off (the usual slow case) costs this long, so it is short. The hello answer is a few bytes on the tailnet.
const hostProbeTimeout = time.Second

// probePeer asks peer p who it is with token. Tests replace it.
var probePeer = func(ctx context.Context, p fleet.Peer, token string) peerProbe {
	return helloProbe(ctx, peerapi.New(), p, token)
}

func helloProbe(ctx context.Context, c *peerapi.Client, p fleet.Peer, token string) peerProbe {
	var hello peerapi.HelloReply
	err := c.Get(ctx, p, func(string) (string, bool) { return token, token != "" }, peerapi.Hello, hostProbeTimeout, &hello)
	if err == nil {
		return peerProbe{State: "up", Version: hello.Version, Host: hello.Host, Cards: hello.Cards, Down: cardsDown(hello)}
	}
	bucket, text := peerapi.Classify(err)
	switch bucket {
	case peerapi.BucketRefused:
		if pe, ok := errors.AsType[*peerapi.Error](err); ok && pe.Kind == peerapi.KindNoKey {
			return peerProbe{State: "no key", Reason: text}
		}
		return peerProbe{State: "bad key", Reason: text}
	case peerapi.BucketOutdated:
		return peerProbe{State: "up", Reason: text}
	}
	return peerProbe{State: "down", Reason: peerapi.Reason(err)}
}

// cardsDown says what a peer's cards cannot do, from its hello: "" when they work.
func cardsDown(h peerapi.HelloReply) string {
	switch {
	case h.GPUUnusable != "":
		return "gpu-unusable: " + h.GPUUnusable
	case len(h.GPULost) > 0:
		return "gpu-lost: " + strings.Join(h.GPULost, ", ") + " fell off the bus; the Host needs a reboot"
	}
	return ""
}

// hostRow is one peer in host ls.
type hostRow struct {
	fleet.Peer
	State     string `json:"state"`
	Version   string `json:"version,omitempty"`
	Reason    string `json:"reason,omitempty"`
	AnswersAs string `json:"answers_as,omitempty"` // the peer's own name when it is not the one listed here
	Down      string `json:"down,omitempty"`       // what its cards cannot do now: "gpu-unusable: why" or "gpu-lost: why"
}

// hostLs prints every peer with its cards, URL, version and whether it answers, probing the peers at once. A peer
// that reports other cards than listed here has them refreshed; one that answers under another name (it was renamed)
// is marked, and its cards are left alone.
func hostLs(ctl ctlFunc, out io.Writer) error {
	var me hostsReply
	if err := ctl(http.MethodGet, "/hosts", nil, &me); err != nil {
		return err
	}
	rows := make([]hostRow, len(me.Hosts))
	cards := make([][]string, len(me.Hosts)) // the cards a peer reported that differ from the listed ones
	var wg sync.WaitGroup
	for i, p := range me.Hosts {
		wg.Go(func() {
			token, _ := readToken(fleet.KeyPath(config.ConfigDir(), p.Name)) // a missing file is "no key"
			pr := probePeer(context.Background(), p, token)
			rows[i] = hostRow{Peer: p, State: pr.State, Version: pr.Version, Reason: pr.Reason, Down: pr.Down}
			switch {
			case pr.Host != "" && pr.Host != p.Name:
				rows[i].AnswersAs = pr.Host
				rows[i].Reason = fmt.Sprintf("answers as %s; vesta host rm %s, then vesta host add it again", pr.Host, p.Name)
			case len(pr.Cards) > 0 && !slices.Equal(pr.Cards, p.Cards):
				cards[i] = pr.Cards
			}
		})
	}
	wg.Wait()
	for i, c := range cards {
		if c == nil {
			continue
		}
		if err := ctl(http.MethodPut, "/hosts/"+url.PathEscape(rows[i].Name)+"/cards", map[string][]string{"cards": c}, nil); err != nil {
			rows[i].Reason = cmp.Or(rows[i].Reason, fmt.Sprintf("reports cards %s; could not save them: %v", strings.Join(c, ","), err))
			continue
		}
		rows[i].Cards = c
	}
	if jsonOut {
		return printJSON(out, rows)
	}
	if len(rows) == 0 {
		fmt.Fprintf(out, "%s has no peers; add one with vesta host add SSH-TARGET\n", me.Self.Name)
		return nil
	}
	return writeHostLs(out, me.Self.Name, me.Version, Version, rows)
}

// writeHostLs prints the host ls table. A version that differs from this Host's is marked. This Host's version is the
// one its daemon reports (daemon); a daemon that did not say (an older vesta) leaves this vesta binary's (binary), which
// is what the comparison then uses. The footer names this Host's version when any differs, and says so when the binary
// is not the daemon's.
func writeHostLs(out io.Writer, self, daemon, binary string, rows []hostRow) error {
	selfVersion := cmp.Or(daemon, binary)
	tw := tabwriter.NewWriter(out, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, "NAME\tCARDS\tURL\tVERSION\tSTATE\tREASON")
	differs := false
	for _, r := range rows {
		v := cmp.Or(r.Version, "-")
		if r.Version != "" && !sameVersion(r.Version, selfVersion) {
			v += " (differs)"
			differs = true
		}
		reason, _, _ := strings.Cut(r.Down, ":") // the table names the cause; the footer says why
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%s\n", r.Name, strings.Join(r.Cards, ","), r.URL, v, r.State, cmp.Or(r.Reason, reason, "-"))
	}
	if err := tw.Flush(); err != nil {
		return err
	}
	for _, r := range rows {
		if r.Down != "" {
			printWrapped(out, "", "  ", r.Name+": "+r.Down)
		}
	}
	switch {
	case daemon != "" && !sameVersion(daemon, binary):
		fmt.Fprintf(out, "%s runs %s; this vesta binary is %s\n", self, daemon, binary)
	case differs:
		fmt.Fprintf(out, "%s (this Host) runs %s\n", self, selfVersion)
	}
	return nil
}

// sameVersion is whether two version strings name the same build: one is a prefix of the other once "+dirty" is
// trimmed, so a Host deployed with a 7-hex stamp matches this vesta's 12 hex of the same commit.
func sameVersion(a, b string) bool {
	a, b = strings.TrimSuffix(a, "+dirty"), strings.TrimSuffix(b, "+dirty")
	return strings.HasPrefix(a, b) || strings.HasPrefix(b, a)
}
