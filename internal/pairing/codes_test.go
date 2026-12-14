package pairing

import (
	"encoding/base64"
	"testing"
	"time"
)

var t0 = time.Date(2026, 12, 1, 16, 0, 0, 0, time.UTC)

// fakeClock is a settable clock for New.
type fakeClock struct{ t time.Time }

func (c *fakeClock) now() time.Time { return c.t }

func TestCreateReturnsRandom128BitCode(t *testing.T) {
	c := New((&fakeClock{t: t0}).now)
	code, _ := c.Create("deck")
	raw, err := base64.RawURLEncoding.DecodeString(code)
	if err != nil || len(raw) != 16 {
		t.Fatalf("code %q: want 16 bytes in base64url, got %d bytes, err %v", code, len(raw), err)
	}
	other, _ := c.Create("phone")
	if other == code {
		t.Fatal("two codes are equal")
	}
}

func TestCreateExpiryIsTTLAhead(t *testing.T) {
	c := New((&fakeClock{t: t0}).now)
	_, expires := c.Create("deck")
	if want := t0.Add(10 * time.Minute); !expires.Equal(want) {
		t.Fatalf("expires = %v, want %v", expires, want)
	}
}

func TestConsumeOnceReturnsName(t *testing.T) {
	c := New((&fakeClock{t: t0}).now)
	code, _ := c.Create("deck")
	name, ok := c.Consume(code)
	if !ok || name != "deck" {
		t.Fatalf("Consume = %q, %v; want deck, true", name, ok)
	}
	if _, ok := c.Consume(code); ok {
		t.Fatal("second Consume of the same code succeeded")
	}
}

func TestConsumeUnknownCode(t *testing.T) {
	c := New((&fakeClock{t: t0}).now)
	if _, ok := c.Consume("nope"); ok {
		t.Fatal("unknown code consumed")
	}
}

func TestCodeExpiresAtTTL(t *testing.T) {
	clock := &fakeClock{t: t0}
	c := New(clock.now)
	code, _ := c.Create("deck")
	clock.t = t0.Add(10*time.Minute - time.Second)
	if _, ok := c.Consume(code); !ok {
		t.Fatal("code expired one second early")
	}
	clock.t = t0
	code, _ = c.Create("deck")
	clock.t = t0.Add(10 * time.Minute)
	if _, ok := c.Consume(code); ok {
		t.Fatal("code still valid at its expiry instant")
	}
}

func TestCreateReplacesPendingCodeForSameName(t *testing.T) {
	c := New((&fakeClock{t: t0}).now)
	old, _ := c.Create("deck")
	fresh, _ := c.Create("deck")
	if _, ok := c.Consume(old); ok {
		t.Fatal("replaced code still consumable")
	}
	if name, ok := c.Consume(fresh); !ok || name != "deck" {
		t.Fatalf("fresh code: %q, %v; want deck, true", name, ok)
	}
}

func TestCreateSweepsExpiredCodes(t *testing.T) {
	clock := &fakeClock{t: t0}
	c := New(clock.now)
	c.Create("deck")
	clock.t = t0.Add(11 * time.Minute)
	c.Create("phone")
	if n := c.pending(); n != 1 {
		t.Fatalf("%d codes kept after sweep, want 1", n)
	}
}

// pending returns how many codes are stored, expired ones included until the next sweep.
func (c *Codes) pending() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.codes)
}
