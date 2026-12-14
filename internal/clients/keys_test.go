package clients

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestAddWritesKeyFile0600AndHashOnly(t *testing.T) {
	dir := t.TempDir()
	k, err := OpenKeys(dir)
	if err != nil {
		t.Fatal(err)
	}
	token, err := k.Add("omp-laptop", "omp")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(token, "vesta_") || len(token) < 40 {
		t.Fatalf("token %q has the wrong shape", token)
	}
	info, err := os.Stat(k.KeyPath("omp-laptop"))
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("key file mode %o, want 600", info.Mode().Perm())
	}
	raw, err := os.ReadFile(k.KeyPath("omp-laptop"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.TrimSpace(string(raw)) != token {
		t.Fatal("key file does not hold the token")
	}
	db, err := os.ReadFile(filepath.Join(dir, "clients.json"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(db), token) {
		t.Fatal("clients.json holds the plaintext token")
	}
}

func TestLookupMatchesOnlyTheRightToken(t *testing.T) {
	k, err := OpenKeys(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	token, err := k.Add("omp-laptop", "omp")
	if err != nil {
		t.Fatal(err)
	}
	c, ok := k.Lookup(token)
	if !ok || c.Name != "omp-laptop" || c.Harness != "omp" {
		t.Fatalf("Lookup = %+v, %v", c, ok)
	}
	if _, ok := k.Lookup(token + "x"); ok {
		t.Fatal("wrong token accepted")
	}
	if _, ok := k.Lookup(""); ok {
		t.Fatal("empty token accepted")
	}
}

func TestClientsSurviveReopen(t *testing.T) {
	dir := t.TempDir()
	k, err := OpenKeys(dir)
	if err != nil {
		t.Fatal(err)
	}
	token, err := k.Add("claude", "claude-code")
	if err != nil {
		t.Fatal(err)
	}
	k2, err := OpenKeys(dir)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := k2.Lookup(token); !ok {
		t.Fatal("client lost on reopen")
	}
	if got := k2.List(); len(got) != 1 || got[0].Name != "claude" {
		t.Fatalf("List = %+v", got)
	}
}

func TestAddRejectsBadAndDuplicateClients(t *testing.T) {
	k, err := OpenKeys(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := k.Add("omp", "omp"); err != nil {
		t.Fatal(err)
	}
	cases := []struct{ name, harness string }{
		{"Bad Name", "other"}, // name not lowercase/dashes
		{"x", "vim"},          // unknown harness
		{"omp", "other"},      // duplicate name
		{"omp2", "omp"},       // second omp client
	}
	for _, c := range cases {
		if _, err := k.Add(c.name, c.harness); err == nil {
			t.Errorf("Add(%q, %q) accepted", c.name, c.harness)
		}
	}
	if _, err := k.Add("other-1", "other"); err != nil {
		t.Fatalf("second other client rejected: %v", err)
	}
}

func TestFailedSaveLeavesRegistryUnchanged(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root ignores directory permissions")
	}
	dir := t.TempDir()
	k, err := OpenKeys(dir)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := k.Add("omp", "omp"); err != nil {
		t.Fatal(err)
	}
	before, err := os.ReadFile(filepath.Join(dir, "clients.json"))
	if err != nil {
		t.Fatal(err)
	}
	// keys/ stays writable so the key file is written; only the save into dir fails.
	if err := os.Chmod(dir, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Chmod(dir, 0o700) })
	if _, err := k.Add("claude", "claude-code"); err == nil {
		t.Fatal("Add succeeded although clients.json cannot be saved")
	}
	if err := os.Chmod(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	after, err := os.ReadFile(filepath.Join(dir, "clients.json"))
	if err != nil {
		t.Fatal(err)
	}
	if string(before) != string(after) {
		t.Fatal("clients.json changed by a failed Add")
	}
	if got := k.List(); len(got) != 1 || got[0].Name != "omp" {
		t.Fatalf("List = %+v after failed Add", got)
	}
	raw, err := os.ReadFile(k.KeyPath("claude"))
	if err == nil {
		if _, ok := k.Lookup(strings.TrimSpace(string(raw))); ok {
			t.Fatal("token of a failed Add is accepted by Lookup")
		}
	} else if !os.IsNotExist(err) {
		t.Fatal(err)
	}
	if _, err := os.Stat(k.KeyPath("claude")); !os.IsNotExist(err) {
		t.Fatal("key file of a failed Add left on disk")
	}
}

func TestLookupFindsEveryClient(t *testing.T) {
	k, err := OpenKeys(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	tokens := map[string]string{}
	for _, c := range []struct{ name, harness string }{{"a", "other"}, {"b", "other"}, {"omp", "omp"}, {"claude", "claude-code"}} {
		tok, err := k.Add(c.name, c.harness)
		if err != nil {
			t.Fatal(err)
		}
		tokens[c.name] = tok
	}
	for name, tok := range tokens {
		c, ok := k.Lookup(tok)
		if !ok || c.Name != name {
			t.Fatalf("Lookup(%s token) = %+v, %v", name, c, ok)
		}
	}
}

func TestAddValidationIsErrInvalid(t *testing.T) {
	k, err := OpenKeys(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := k.Add("omp", "omp"); err != nil {
		t.Fatal(err)
	}
	cases := []struct{ name, harness string }{
		{"Bad Name", "omp"},
		{"x", "vim"},
		{"omp", "other"},
		{"omp2", "omp"},
	}
	for _, c := range cases {
		if _, err := k.Add(c.name, c.harness); !errors.Is(err, ErrInvalid) {
			t.Errorf("Add(%q, %q) = %v; want ErrInvalid", c.name, c.harness, err)
		}
	}
}

func TestAddIOErrorIsNotErrInvalid(t *testing.T) {
	dir := t.TempDir()
	k, err := OpenKeys(dir)
	if err != nil {
		t.Fatal(err)
	}
	// Turn the key directory into a file: the write fails for any user, root included.
	keysDir := filepath.Dir(k.KeyPath("fresh"))
	if err := os.RemoveAll(keysDir); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(keysDir, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := k.Add("fresh", "omp"); err == nil || errors.Is(err, ErrInvalid) {
		t.Fatalf("Add on a broken store = %v; want a non-validation error", err)
	}
}

func TestWebClientsNeedNoKeyFileAndMayBeMany(t *testing.T) {
	k, err := OpenKeys(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	a, err := k.Add("deck-a", "web")
	if err != nil {
		t.Fatal(err)
	}
	b, err := k.Add("deck-b", "web")
	if err != nil {
		t.Fatalf("second web client: %v", err)
	}
	if _, err := os.Stat(k.KeyPath("deck-a")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("web client wrote a key file: %v", err)
	}
	for _, tok := range []string{a, b} {
		c, ok := k.Lookup(tok)
		if !ok || c.Harness != "web" {
			t.Fatalf("Lookup(%q) = %+v, %v; want a web client", tok, c, ok)
		}
	}
}

func TestRemoveDeletesClientAndKeyFile(t *testing.T) {
	dir := t.TempDir()
	k, err := OpenKeys(dir)
	if err != nil {
		t.Fatal(err)
	}
	token, err := k.Add("omp-laptop", "omp")
	if err != nil {
		t.Fatal(err)
	}
	if err := k.Remove("omp-laptop"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(k.KeyPath("omp-laptop")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("key file survives Remove: %v", err)
	}
	if _, ok := k.Lookup(token); ok {
		t.Fatal("removed token still authenticates")
	}
	reopened, err := OpenKeys(dir)
	if err != nil {
		t.Fatal(err)
	}
	if n := len(reopened.List()); n != 0 {
		t.Fatalf("removed client survives reopen: %d clients", n)
	}
	if err := k.Remove("omp-laptop"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("second Remove = %v, want ErrNotFound", err)
	}
}

func TestRemoveWebClientWithoutKeyFile(t *testing.T) {
	k, err := OpenKeys(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	token, err := k.Add("deck", "web")
	if err != nil {
		t.Fatal(err)
	}
	if err := k.Remove("deck"); err != nil {
		t.Fatalf("Remove of a web client: %v", err)
	}
	if _, ok := k.Lookup(token); ok {
		t.Fatal("removed web token still authenticates")
	}
}

func TestValidName(t *testing.T) {
	for _, ok := range []string{"omp-laptop", "deck", "a1"} {
		if !ValidName(ok) {
			t.Errorf("ValidName(%q) = false, want true", ok)
		}
	}
	for _, bad := range []string{"", "Deck", "a b", "-x", "a_b"} {
		if ValidName(bad) {
			t.Errorf("ValidName(%q) = true, want false", bad)
		}
	}
}

func TestPeerClientsRepeatAndGetKeyFiles(t *testing.T) {
	k, err := OpenKeys(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	a, err := k.Add("peer-vicuna", "peer")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := k.Add("peer-alpaca", "peer"); err != nil {
		t.Fatalf("second peer client rejected: %v", err)
	}
	c, ok := k.Lookup(a)
	if !ok || c.Name != "peer-vicuna" || c.Harness != "peer" {
		t.Fatalf("Lookup = %+v, %v", c, ok)
	}
	raw, err := os.ReadFile(k.KeyPath("peer-vicuna"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.TrimSpace(string(raw)) != a {
		t.Fatal("key file does not hold the peer token")
	}
}

func TestWrittenHarnessesAreOnePerClient(t *testing.T) {
	k, err := OpenKeys(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	for _, h := range []string{"opencode", "pi", "codex", "hermes"} {
		if !ValidHarness(h) {
			t.Fatalf("ValidHarness(%q) = false", h)
		}
		if _, err := k.Add(h, h); err != nil {
			t.Fatalf("Add %s: %v", h, err)
		}
		if _, err := k.Add(h+"-2", h); !errors.Is(err, ErrInvalid) {
			t.Fatalf("second %s client: err = %v, want ErrInvalid", h, err)
		}
	}
}

func TestImportRegistersAKnownTokenAndReopens(t *testing.T) {
	dir := t.TempDir()
	k, err := OpenKeys(dir)
	if err != nil {
		t.Fatal(err)
	}
	if err := k.Import("peer-vicuna", "peer", "vesta_known"); err != nil {
		t.Fatal(err)
	}
	if c, ok := k.Lookup("vesta_known"); !ok || c.Name != "peer-vicuna" || c.Harness != "peer" {
		t.Fatalf("Lookup = %+v, %v", c, ok)
	}
	raw, err := os.ReadFile(k.KeyPath("peer-vicuna"))
	if err != nil || strings.TrimSpace(string(raw)) != "vesta_known" {
		t.Fatalf("key file = %q, %v", raw, err)
	}
	if err := k.Import("peer-vicuna", "peer", "vesta_other"); !errors.Is(err, ErrInvalid) {
		t.Fatalf("a second client of the same name: %v", err)
	}
	reopened, err := OpenKeys(dir)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := reopened.Lookup("vesta_known"); !ok {
		t.Fatal("the imported client did not survive a reopen")
	}
}
