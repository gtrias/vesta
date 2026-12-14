package cookbook

import (
	"strings"
	"testing"
)

func TestCheckRoles(t *testing.T) {
	for name, c := range map[string]struct {
		roles map[string]map[string]string
		want  string // "" for no error
	}{
		"fine": {map[string]map[string]string{"omp": {"default": "default", "anything": "default"},
			"claude-code": {"sonnet": "default"}, "codex": {"model": "default"}}, ""},
		"harness":   {map[string]map[string]string{"pi": {"default": "default"}}, `Vesta does not read the Roles of harness "pi"`},
		"no role":   {map[string]map[string]string{"claude-code": {"default": "default"}}, `claude-code has no Role "default"`},
		"no pool":   {map[string]map[string]string{"omp": {"plan": "plan"}}, `points at "plan", which is not a Pool`},
		"codex too": {map[string]map[string]string{"codex": {"plan": "default"}}, `codex has no Role "plan"`},
	} {
		cat := &Catalog{Pools: map[string]Pool{"default": {Members: []PoolMember{{Alias: "a"}}}}, Roles: c.roles}
		errs := cat.checkRoles()
		switch {
		case c.want == "" && len(errs) > 0:
			t.Errorf("%s: %v", name, errs)
		case c.want != "" && (len(errs) != 1 || !strings.Contains(errs[0].Error(), c.want)):
			t.Errorf("%s: errors %v, want one with %q", name, errs, c.want)
		}
	}
}
