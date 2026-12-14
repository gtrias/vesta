package control

import (
	"bytes"
	"encoding/json"
	"strings"

	"github.com/vestahq/vesta/internal/peerapi"
)

// Unreached is a peer a Fleet-wide report could not read, and why: peerapi.Error.Reason, such as "timeout", "refused",
// "bad key" or "older vesta".
type Unreached struct {
	Name   string `json:"name"`
	Reason string `json:"reason"`
}

// UnmarshalJSON also reads the bare name an older daemon sends ("guanaco"), so a newer vesta can still print its
// Fleet-wide reports while the daemon is being deployed; the reason is then empty.
func (u *Unreached) UnmarshalJSON(b []byte) error {
	if b = bytes.TrimSpace(b); len(b) > 0 && b[0] == '"' {
		u.Reason = ""
		return json.Unmarshal(b, &u.Name)
	}
	type plain Unreached
	return json.Unmarshal(b, (*plain)(u))
}

// unreached names peer name as one a call to it failed with err for.
func unreached(name string, err error) Unreached {
	return Unreached{Name: name, Reason: peerapi.Reason(err)}
}

func (u Unreached) String() string {
	if u.Reason == "" {
		return u.Name
	}
	return u.Name + " (" + u.Reason + ")"
}

// JoinUnreached lists peers for a line of text: "guanaco (timeout), dev-old (older vesta)".
func JoinUnreached(us []Unreached) string {
	parts := make([]string, len(us))
	for i, u := range us {
		parts[i] = u.String()
	}
	return strings.Join(parts, ", ")
}
