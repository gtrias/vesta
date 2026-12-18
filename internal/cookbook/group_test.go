package cookbook

import (
	"encoding/json"
	"strings"
	"testing"
)

func groupCatalog(t *testing.T, groups string) *Catalog {
	t.Helper()
	c := poolCatalog(t, `{}`)
	if err := json.Unmarshal([]byte(groups), &c.Groups); err != nil {
		t.Fatal(err)
	}
	return c
}

func TestCheckGroups(t *testing.T) {
	for name, c := range map[string]struct {
		groups string
		want   string // "" for no error
	}{
		"fine":             {`{"duo": {"members": ["a", "x/c.cls"]}}`, ""},
		"short name":       {`{"duo": {"members": ["a.chat", "c"]}}`, ""},
		"empty":            {`{"duo": {"members": []}}`, "has no members"},
		"unknown":          {`{"duo": {"members": ["a", "zz"]}}`, `member "zz" is neither an alias nor a recipe`},
		"twice":            {`{"duo": {"members": ["a", "x/a.chat"]}}`, "lists x/a.chat twice"},
		"two groups":       {`{"duo": {"members": ["a"]}, "solo": {"members": ["a"]}}`, `is also in group "duo"`},
		"negative":         {`{"duo": {"members": ["a"], "headroom_mib": -1}}`, "must not be negative"},
		"explicit zero ok": {`{"duo": {"members": ["a"], "headroom_mib": 0}}`, ""},
	} {
		t.Run(name, func(t *testing.T) {
			var got []string
			for _, e := range groupCatalog(t, c.groups).checkGroups() {
				got = append(got, e.Error())
			}
			all := strings.Join(got, "\n")
			if c.want == "" && all != "" || !strings.Contains(all, c.want) {
				t.Fatalf("errors = %q, want %q", all, c.want)
			}
		})
	}
}

func TestGroupOf(t *testing.T) {
	c := groupCatalog(t, `{"duo": {"members": ["a", "c.cls"], "headroom_mib": 512}}`)
	name, g, ok := c.GroupOf("x/c.cls")
	if !ok || name != "duo" || g.Headroom() != 512 {
		t.Fatalf("GroupOf(c) = %q %+v %v", name, g, ok)
	}
	if _, _, ok := c.GroupOf("y/b.chat"); ok {
		t.Fatal("b is in no group")
	}
	if got := (Group{}).Headroom(); got != DefaultHeadroomMiB {
		t.Fatalf("default headroom = %d", got)
	}
}

func TestSlotIsThePositionInTheGroup(t *testing.T) {
	c := groupCatalog(t, `{"duo": {"members": ["c", "a"]}}`)
	if got := []int{c.Slot("x/c.cls"), c.Slot("x/a.chat"), c.Slot("y/b.chat")}; got[0] != 0 || got[1] != 1 || got[2] != 0 {
		t.Fatalf("slots = %v, want [0 1 0]: the second member needs a port of its own, a Deployment in no Group none", got)
	}
}

func TestHostLaunchMembersOnOnePortAreRefused(t *testing.T) {
	c := groupCatalog(t, `{"duo": {"members": ["a", "c"]}}`)
	c.Launches["chat"] = Launch{ID: "chat", Kind: "host", Port: 8080}
	c.Launches["cls"] = Launch{ID: "cls", Kind: "host", Port: 8080}
	var got []string
	for _, e := range c.checkGroups() {
		got = append(got, e.Error())
	}
	if all := strings.Join(got, "\n"); !strings.Contains(all, "same port 8080") {
		t.Fatalf("errors = %q, want the shared host port refused", all)
	}
	c.Launches["cls"] = Launch{ID: "cls", Kind: "host", Port: 8081}
	if errs := c.checkGroups(); len(errs) != 0 {
		t.Fatalf("distinct ports are fine: %v", errs)
	}
}
