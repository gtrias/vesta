// Package fleet keeps the other Hosts this Host knows (hosts.json and one token file per peer) and decides which Host
// serves a model. It does no HTTP and no SSH; the running serve owns it (spec decision 9).
package fleet

import (
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"

	"github.com/vestahq/vesta/internal/atomicfile"
)

// Peer is another Host this Host forwards requests to.
type Peer struct {
	Name  string   `json:"name"`
	SSH   string   `json:"ssh,omitempty"` // target given to host add; "" on the side that was joined
	URL   string   `json:"url"`           // endpoint base, no /v1
	Cards []string `json:"cards"`
}

// Self is this Host as its peers see it.
type Self struct {
	Name  string   `json:"name"`
	URL   string   `json:"url"` // "" when this Host listens only on loopback
	Cards []string `json:"cards"`
}

var (
	// ErrInvalid is wrapped by every error for a peer that may not be stored or a token that may not be used.
	ErrInvalid = errors.New("invalid peer")
	// ErrNotFound is wrapped when no peer has the given name.
	ErrNotFound = errors.New("peer not found")
	// ErrConflict is wrapped when another peer already has the URL.
	ErrConflict = errors.New("peer conflict")
)

// nameRE is a client name without the "peer-" prefix its client gets, so the client name stays within 64 characters.
var nameRE = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,58}$`)

type file struct {
	Hosts []Peer `json:"hosts"`
}

// Fleet is this Host's peers. It is safe for concurrent use. A nil *Fleet has no peers.
type Fleet struct {
	dir    string // config dir holding hosts.json and peers/
	local  string // this Host's name; no peer may use it
	mu     sync.RWMutex
	peers  []Peer
	tokens map[string]string // peer name -> token for calling it
}

// KeyPath is where the token for calling peer name is stored under configDir.
func KeyPath(configDir, name string) string { return filepath.Join(configDir, "peers", name+".key") }

// Open reads configDir/hosts.json and the peers' token files. A missing hosts.json is a fleet with no peers; a missing
// token file is a peer with no token yet.
func Open(configDir, local string) (*Fleet, error) {
	f := &Fleet{dir: configDir, local: local, tokens: map[string]string{}}
	path := filepath.Join(configDir, "hosts.json")
	raw, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return f, nil
	}
	if err != nil {
		return nil, err
	}
	var fl file
	if err := json.Unmarshal(raw, &fl); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	seen := map[string]bool{}
	for _, p := range fl.Hosts {
		if err := f.validate(p); err != nil {
			return nil, fmt.Errorf("%s: %w", path, err)
		}
		if seen[p.Name] {
			return nil, fmt.Errorf("%s: %w: %q is listed twice", path, ErrInvalid, p.Name)
		}
		seen[p.Name] = true
		tok, err := ReadKey(KeyPath(configDir, p.Name))
		switch {
		case err == nil:
			f.tokens[p.Name] = tok
		case !errors.Is(err, os.ErrNotExist):
			return nil, err
		}
	}
	f.peers = fl.Hosts
	return f, nil
}

// ReservedName is no Host's name: the web UI's Host switcher uses it for all Hosts at once (#host=fleet).
const ReservedName = "fleet"

// validate checks a peer before it is stored or used.
func (f *Fleet) validate(p Peer) error {
	switch {
	case !nameRE.MatchString(p.Name):
		return fmt.Errorf("%w: name %q: use lowercase letters, digits and dashes, at most 59", ErrInvalid, p.Name)
	case p.Name == f.local:
		return fmt.Errorf("%w: %q is this Host's own name", ErrInvalid, p.Name)
	case p.Name == ReservedName:
		return fmt.Errorf("%w: %q names the whole Fleet in the web UI", ErrInvalid, p.Name)
	case len(p.Cards) == 0:
		return fmt.Errorf("%w: %s has no cards", ErrInvalid, p.Name)
	}
	u, err := url.Parse(p.URL)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || (u.Path != "" && u.Path != "/") {
		return fmt.Errorf("%w: %s url %q: want http://host:port", ErrInvalid, p.Name, p.URL)
	}
	return nil
}

// PeersOf is src's peers, or none when src is nil: a Host without a Fleet.
func PeersOf(src interface{ Peers() []Peer }) []Peer {
	if src == nil {
		return nil
	}
	return src.Peers()
}

// ReadKey is the key in the file at path, without the newline a file written by hand or by echo ends with. It is the
// one way a peer's token and a Client's key are read.
func ReadKey(path string) (string, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(string(b)), nil
}

// Peers returns the peers in file order. The slice and its cards are copies.
func (f *Fleet) Peers() []Peer {
	if f == nil {
		return nil
	}
	f.mu.RLock()
	defer f.mu.RUnlock()
	out := make([]Peer, len(f.peers))
	for i, p := range f.peers {
		p.Cards = slices.Clone(p.Cards)
		out[i] = p
	}
	return out
}

// Token returns the token for calling peer name.
func (f *Fleet) Token(name string) (string, bool) {
	if f == nil {
		return "", false
	}
	f.mu.RLock()
	defer f.mu.RUnlock()
	t, ok := f.tokens[name]
	return t, ok
}

// Put adds p, or replaces the peer with the same name in place. A p with no SSH target keeps the one the replaced
// entry had: the side that was joined never knew one, and a join must not erase what host add recorded. The token
// stored for that name is dropped: a peer that joins again sends a new one. A URL another peer has is refused
// (ErrConflict): a Host that was renamed would otherwise stay listed under both names.
func (f *Fleet) Put(p Peer) error {
	if err := f.validate(p); err != nil {
		return err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if i := slices.IndexFunc(f.peers, func(q Peer) bool { return q.Name == p.Name }); i >= 0 && p.SSH == "" {
		p.SSH = f.peers[i].SSH
	}
	return f.store(p, "")
}

// store puts p in place of the peer with the same name (or last) and sets the token file to token, or removes it when
// token is "". The caller holds f.mu and has validated p.
func (f *Fleet) store(p Peer, token string) error {
	p.Cards = slices.Clone(p.Cards)
	if i := slices.IndexFunc(f.peers, func(q Peer) bool { return q.Name != p.Name && sameURL(q.URL, p.URL) }); i >= 0 {
		return fmt.Errorf("%w: %s is already listed as %s; run vesta host rm %s first", ErrConflict, p.URL, f.peers[i].Name, f.peers[i].Name)
	}
	next := slices.Clone(f.peers)
	if i := slices.IndexFunc(next, func(q Peer) bool { return q.Name == p.Name }); i >= 0 {
		next[i] = p
	} else {
		next = append(next, p)
	}
	if err := f.save(next); err != nil {
		return err
	}
	f.peers = next
	delete(f.tokens, p.Name)
	if token != "" {
		if err := os.MkdirAll(filepath.Join(f.dir, "peers"), 0o700); err != nil {
			return err
		}
		if err := atomicfile.Write(KeyPath(f.dir, p.Name), []byte(token+"\n"), 0o600); err != nil {
			return err
		}
		f.tokens[p.Name] = token
		return nil
	}
	if err := os.Remove(KeyPath(f.dir, p.Name)); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

// sameURL is whether two peer URLs name one endpoint: they differ at most by a trailing slash and the case of the host.
func sameURL(a, b string) bool {
	return strings.EqualFold(strings.TrimSuffix(a, "/"), strings.TrimSuffix(b, "/"))
}

// Restore puts the peer named name back as it was: prev is the entry it had (nil: it had none, so any entry goes) and
// token the token it had ("" for none). A join that did not finish uses it.
func (f *Fleet) Restore(name string, prev *Peer, token string) error {
	if prev == nil {
		if err := f.Remove(name); err != nil && !errors.Is(err, ErrNotFound) {
			return err
		}
		return nil
	}
	if err := f.validate(*prev); err != nil {
		return err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.store(*prev, token)
}

// SetCards replaces peer name's cards: the Host reported a different list. An empty list is refused.
func (f *Fleet) SetCards(name string, cards []string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	i := slices.IndexFunc(f.peers, func(p Peer) bool { return p.Name == name })
	if i < 0 {
		return fmt.Errorf("%w: %q", ErrNotFound, name)
	}
	p := f.peers[i]
	p.Cards = slices.Clone(cards)
	if err := f.validate(p); err != nil {
		return err
	}
	next := slices.Clone(f.peers)
	next[i] = p
	if err := f.save(next); err != nil {
		return err
	}
	f.peers = next
	return nil
}

// SetToken stores the token for calling peer name, in its 0600 token file.
func (f *Fleet) SetToken(name, token string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if !slices.ContainsFunc(f.peers, func(p Peer) bool { return p.Name == name }) {
		return fmt.Errorf("%w: %q", ErrNotFound, name)
	}
	if token == "" || strings.ContainsAny(token, " \t\r\n") {
		return fmt.Errorf("%w: token for %s is empty or holds whitespace", ErrInvalid, name)
	}
	if err := os.MkdirAll(filepath.Join(f.dir, "peers"), 0o700); err != nil {
		return err
	}
	if err := atomicfile.Write(KeyPath(f.dir, name), []byte(token+"\n"), 0o600); err != nil {
		return err
	}
	f.tokens[name] = token
	return nil
}

// Remove deletes peer name and its token file.
func (f *Fleet) Remove(name string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	i := slices.IndexFunc(f.peers, func(p Peer) bool { return p.Name == name })
	if i < 0 {
		return fmt.Errorf("%w: %q", ErrNotFound, name)
	}
	next := slices.Delete(slices.Clone(f.peers), i, i+1)
	if err := f.save(next); err != nil {
		return err
	}
	f.peers = next
	delete(f.tokens, name)
	if err := os.Remove(KeyPath(f.dir, name)); err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("peer removed, token file remains: %w", err)
	}
	return nil
}

// save writes peers to hosts.json (0600). The caller holds f.mu.
func (f *Fleet) save(peers []Peer) error {
	if peers == nil {
		peers = []Peer{}
	}
	data, err := json.MarshalIndent(file{Hosts: peers}, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(f.dir, 0o700); err != nil {
		return err
	}
	return atomicfile.Write(filepath.Join(f.dir, "hosts.json"), append(data, '\n'), 0o600)
}

// SelfURL is the endpoint base peers use to reach this Host: the first listen address that is neither loopback nor
// unspecified. It fails when there is none.
func SelfURL(listen []string) (string, error) {
	for _, a := range listen {
		host, _, err := net.SplitHostPort(a)
		if err != nil || host == "" || host == "localhost" {
			continue
		}
		if ip := net.ParseIP(host); ip != nil && (ip.IsLoopback() || ip.IsUnspecified()) {
			continue
		}
		return "http://" + a, nil
	}
	return "", errors.New("no listen address other Hosts can reach")
}
