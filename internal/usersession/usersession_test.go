package usersession

import (
	"context"
	"errors"
	"strings"
	"testing"
)

func probe(env map[string]string, systemctl bool, out string, err error) Probe {
	return Probe{
		Getenv: func(k string) string { return env[k] },
		LookPath: func(f string) (string, error) {
			if f == "systemctl" && !systemctl {
				return "", errors.New("not found")
			}
			return "/usr/bin/" + f, nil
		},
		Output: func(context.Context, string, ...string) (string, error) { return out, err },
	}
}

func TestCheckNamesWhyThereIsNoUserSession(t *testing.T) {
	for _, c := range []struct {
		name string
		p    Probe
		want string // "" = a user session
	}{
		{"works", probe(map[string]string{"XDG_RUNTIME_DIR": "/run/user/1000"}, true, "", nil), ""},
		{"no systemctl", probe(nil, false, "", nil), "does not run systemd"},
		{"no runtime dir", probe(nil, true, "", nil), "XDG_RUNTIME_DIR is empty"},
		{"manager does not answer", probe(map[string]string{"XDG_RUNTIME_DIR": "/run/user/1000"}, true,
			"Failed to connect to bus: No medium found\n", errors.New("exit status 1")), "Failed to connect to bus: No medium found"},
	} {
		got := c.p.Check(context.Background())
		if (c.want == "") != (got == Problem{}) || !strings.Contains(got.Reason, c.want) {
			t.Errorf("%s: %+v; want a reason containing %q", c.name, got, c.want)
		}
		if c.want != "" && got.Fix == "" {
			t.Errorf("%s: no fix", c.name)
		}
	}
}

func TestLinger(t *testing.T) {
	for _, c := range []struct {
		out  string
		err  error
		want bool
	}{{"yes\n", nil, true}, {"no\n", nil, false}} {
		got, err := probe(map[string]string{"USER": "genar"}, true, c.out, c.err).Linger(context.Background())
		if err != nil || got != c.want {
			t.Errorf("Linger(%q) = %v, %v; want %v", c.out, got, err, c.want)
		}
	}
	if _, err := probe(map[string]string{"USER": "genar"}, true, "Failed to get user\n", errors.New("exit 1")).Linger(context.Background()); err == nil {
		t.Error("a failed loginctl is an error")
	}
}
