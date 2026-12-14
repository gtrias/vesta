package clients

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"sync"
	"time"

	"github.com/vestahq/vesta/internal/atomicfile"
)

var nameRE = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,63}$`)

// ErrInvalid is wrapped by every error Keys.Add returns for a bad name, an unknown harness, or a duplicate client.
// Other errors from Add are store I/O failures.
var ErrInvalid = errors.New("invalid client")

// ValidHarness reports whether h names a harness a client can use.
func ValidHarness(h string) bool { return isConfigHarness(h) || slices.Contains(otherHarnesses, h) }

// ValidName reports whether name is a legal client name.
func ValidName(name string) bool { return nameRE.MatchString(name) }

// ErrNotFound is returned by Remove when no client has the given name.
var ErrNotFound = errors.New("client not found")

// Client is one named key holder. KeySHA256 is the hex SHA-256 of its token; the token itself is never stored here.
type Client struct {
	Name      string    `json:"name"`
	Harness   string    `json:"harness"` // one of Harnesses, "other", "web" or "peer"
	KeySHA256 string    `json:"key_sha256"`
	Created   time.Time `json:"created"`
}

// Keys is the client registry in dir. clients.json holds each client's key hash; keys/<name>.key holds the token.
type Keys struct {
	dir     string
	mu      sync.RWMutex
	clients []Client
}

type keysFile struct {
	Clients []Client `json:"clients"`
}

// OpenKeys opens (or creates) the registry in dir.
func OpenKeys(dir string) (*Keys, error) {
	if err := os.MkdirAll(filepath.Join(dir, "keys"), 0o700); err != nil {
		return nil, err
	}
	k := &Keys{dir: dir}
	data, err := os.ReadFile(k.file())
	if errors.Is(err, os.ErrNotExist) {
		return k, nil
	}
	if err != nil {
		return nil, err
	}
	var f keysFile
	if err := json.Unmarshal(data, &f); err != nil {
		return nil, fmt.Errorf("clients.json: %w", err)
	}
	k.clients = f.Clients
	return k, nil
}

func (k *Keys) file() string { return filepath.Join(k.dir, "clients.json") }

// KeyPath is where client name's token is stored (0600).
func (k *Keys) KeyPath(name string) string { return KeyPath(k.dir, name) }

// KeyPath is where client name's token is stored in the registry in dir, whether or not that client exists.
func KeyPath(dir, name string) string { return filepath.Join(dir, "keys", name+".key") }

// Add creates client name for harness and returns its token. The token is also written to KeyPath(name), except for
// a "web" client, whose token lives only in the paired browser's cookie. One client per Harness in Harnesses; any
// number of "other" and "web".
func (k *Keys) Add(name, harness string) (string, error) {
	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		return "", err
	}
	token := "vesta_" + base64.RawURLEncoding.EncodeToString(raw)
	if err := k.Import(name, harness, token); err != nil {
		return "", err
	}
	return token, nil
}

// Import creates client name for harness with a token that already exists, as Add does with a new one. A join that
// did not finish uses it to put back the key the peer held before.
func (k *Keys) Import(name, harness, token string) error {
	k.mu.Lock()
	defer k.mu.Unlock()
	if !nameRE.MatchString(name) {
		return fmt.Errorf("%w: client name %q: use lowercase letters, digits and dashes", ErrInvalid, name)
	}
	if !ValidHarness(harness) {
		return fmt.Errorf("%w: unknown harness %q: want %s", ErrInvalid, harness, HarnessList(otherHarnesses...))
	}
	for _, c := range k.clients {
		if c.Name == name {
			return fmt.Errorf("%w: client %q already exists", ErrInvalid, name)
		}
		if c.Harness == harness && isConfigHarness(harness) { // "other", "web" and "peer" clients may repeat
			return fmt.Errorf("%w: client %q already uses harness %s; one client per %s harness", ErrInvalid, c.Name, harness, harness)
		}
	}
	keyFile := harness != "web"
	if keyFile {
		if err := atomicfile.Write(k.KeyPath(name), []byte(token+"\n"), 0o600); err != nil {
			return err
		}
	}
	sum := sha256.Sum256([]byte(token))
	next := append(slices.Clone(k.clients), Client{
		Name:      name,
		Harness:   harness,
		KeySHA256: hex.EncodeToString(sum[:]),
		Created:   time.Now().UTC(),
	})
	if err := k.save(next); err != nil {
		if keyFile {
			_ = os.Remove(k.KeyPath(name)) // never registered: leave no usable token on disk
		}
		return err
	}
	k.clients = next
	return nil
}

// Remove deletes client name and its key file. A web client has no key file, so a missing one is not an error.
func (k *Keys) Remove(name string) error {
	k.mu.Lock()
	defer k.mu.Unlock()
	idx := slices.IndexFunc(k.clients, func(c Client) bool { return c.Name == name })
	if idx < 0 {
		return fmt.Errorf("%w: %q", ErrNotFound, name)
	}
	next := slices.Delete(slices.Clone(k.clients), idx, idx+1)
	if err := k.save(next); err != nil {
		return err
	}
	k.clients = next
	if err := os.Remove(k.KeyPath(name)); err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("client removed, key file remains: %w", err)
	}
	return nil
}

// Lookup returns the client whose key hash matches token. Every client is compared, so the match position is not observable.
func (k *Keys) Lookup(token string) (Client, bool) {
	k.mu.RLock()
	defer k.mu.RUnlock()
	sum := sha256.Sum256([]byte(token))
	got := []byte(hex.EncodeToString(sum[:]))
	var found Client
	ok := false
	for _, c := range k.clients {
		if subtle.ConstantTimeCompare([]byte(c.KeySHA256), got) == 1 {
			found, ok = c, true
		}
	}
	return found, ok
}

// List returns every client sorted by name.
func (k *Keys) List() []Client {
	k.mu.RLock()
	defer k.mu.RUnlock()
	out := make([]Client, len(k.clients))
	copy(out, k.clients)
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

func (k *Keys) save(clients []Client) error {
	data, err := json.MarshalIndent(keysFile{Clients: clients}, "", "  ")
	if err != nil {
		return err
	}
	return atomicfile.Write(k.file(), append(data, '\n'), 0o600)
}
