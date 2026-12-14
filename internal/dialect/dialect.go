// Package dialect translates the OpenAI-style reasoning effort of a request into what one engine's chat template
// takes. Each engine has one Dialect; the Cookbook names it per launch, and cookbook.Catalog.Offer hands it out.
package dialect

import (
	"fmt"
	"maps"
	"slices"
	"strings"
)

// Dialect is one engine's convention for reasoning effort. Chat, Messages and Responses read a request body and
// return the top-level members they change (see Edit) and the level applied, or "" when the body named no effort. The
// body holds at least the members named in Reads and is never mutated, so a caller keeps its body and may apply a
// different Dialect to it per candidate. A zero Edit means the body goes as it is.
type Dialect interface {
	Name() string
	Levels() []string // the levels the engine really honors, canonical order
	Chat(body map[string]any) (edit Edit, applied string, err error)
	Messages(body map[string]any) (edit Edit, applied string, err error)
	// Responses translates reasoning.effort in an OpenAI Responses request, as Chat does reasoning_effort.
	Responses(body map[string]any) (edit Edit, applied string, err error)
}

// Reads names the top-level members of a request body that any Dialect reads. A caller that holds the body as raw
// JSON decodes only these members to apply a Dialect: tools, messages and input, which hold the bytes, are not needed.
var Reads = []string{"chat_template_kwargs", "output_config", "reasoning", "reasoning_budget", "reasoning_effort", "thinking"}

// Edit is what a Dialect changes in a request body: the top-level members it sets (a new value for an existing member,
// or a new member) and the ones it deletes. Every other member, and the bytes of it, stays as the client sent it. A
// member is in Set or in Delete, never both. The zero Edit changes nothing.
type Edit struct {
	Set    map[string]any
	Delete []string // sorted
}

// IsZero reports whether e changes nothing.
func (e Edit) IsZero() bool { return len(e.Set) == 0 && len(e.Delete) == 0 }

// Apply returns a copy of body with e's changes: the decoded form of what splicing e into the body's bytes gives.
func (e Edit) Apply(body map[string]any) map[string]any {
	out := make(map[string]any, len(body)+len(e.Set))
	maps.Copy(out, body)
	for _, k := range e.Delete {
		delete(out, k)
	}
	maps.Copy(out, e.Set)
	return out
}

// draft is a Dialect's working copy of the members it reads. It copies a member before it changes it and records which
// members it touched, so edit returns only those and the caller's body is never mutated. The copies are one level
// deep: a nested object it changes is copied (its values stay shared), and no member is deep-copied.
type draft struct {
	in      map[string]any
	body    map[string]any
	touched map[string]struct{}
}

func newDraft(in map[string]any) *draft {
	return &draft{in: in, body: maps.Clone(in), touched: map[string]struct{}{}}
}

// set writes the member k.
func (d *draft) set(k string, v any) {
	d.body[k] = v
	d.touched[k] = struct{}{}
}

// remove deletes the member k; it is a no-op when the body has none.
func (d *draft) remove(k string) {
	if _, ok := d.body[k]; ok {
		delete(d.body, k)
		d.touched[k] = struct{}{}
	}
}

// object returns the object member k as a map the dialect may change, copying it on first use. A member that is absent
// or not an object is replaced by a new empty one.
func (d *draft) object(k string) map[string]any {
	m, _ := d.body[k].(map[string]any)
	if _, own := d.touched[k]; own && m != nil {
		return m
	}
	m = maps.Clone(m)
	if m == nil {
		m = map[string]any{}
	}
	d.set(k, m)
	return m
}

// removeIn deletes the keys subs of the object member k, copying k only when one of them is there.
func (d *draft) removeIn(k string, subs ...string) {
	m, _ := d.body[k].(map[string]any)
	if !slices.ContainsFunc(subs, func(s string) bool { _, ok := m[s]; return ok }) {
		return
	}
	m = d.object(k)
	for _, s := range subs {
		delete(m, s)
	}
}

// dropEmpty deletes the object member k when it has no keys left.
func (d *draft) dropEmpty(k string) {
	if m, ok := d.body[k].(map[string]any); ok && len(m) == 0 {
		d.remove(k)
	}
}

// edit returns the changes the draft recorded: a touched member the body still has is set, one it lost is deleted.
func (d *draft) edit() Edit {
	var e Edit
	for k := range d.touched {
		if v, ok := d.body[k]; ok {
			if e.Set == nil {
				e.Set = map[string]any{}
			}
			e.Set[k] = v
		} else if _, had := d.in[k]; had {
			e.Delete = append(e.Delete, k)
		}
	}
	slices.Sort(e.Delete)
	return e
}

// Canonical is the ordered scale of level names a client may send.
var Canonical = []string{"none", "minimal", "low", "medium", "high", "xhigh"}

// spellings maps client names outside Canonical onto one of its levels.
var spellings = map[string]string{
	"off":      "none",
	"disabled": "none",
	"false":    "none",
	"no_think": "none",
	"max":      "xhigh",
	"maximum":  "xhigh",
}

// normalize returns the canonical level for a client value. JSON false means none.
func normalize(v any) (string, error) {
	if b, ok := v.(bool); ok && !b {
		return "none", nil
	}
	s, ok := v.(string)
	if !ok {
		return "", fmt.Errorf("reasoning effort must be a string, got %T", v)
	}
	s = strings.ToLower(strings.TrimSpace(s))
	if slices.Contains(Canonical, s) {
		return s, nil
	}
	if c, ok := spellings[s]; ok {
		return c, nil
	}
	return "", fmt.Errorf("unknown reasoning effort %q: use none, minimal, low, medium, high or xhigh", s)
}

// requested reads the effort named under key; see effortOf.
func requested(body map[string]any, key string) (string, bool, error) {
	return effortOf(body[key])
}

// effortOf normalizes one effort value. An absent, null or empty value is no request: ok is false, err is nil.
func effortOf(v any) (level string, ok bool, err error) {
	if v == nil || v == "" {
		return "", false, nil
	}
	level, err = normalize(v)
	if err != nil {
		return "", false, err
	}
	return level, true, nil
}

// Nearest returns the entry of levels closest to want in Canonical order. A tie goes to the lower level, so "minimal"
// becomes "none" on an engine without minimal. It returns "" when want is not canonical or levels holds no canonical
// entry.
func Nearest(levels []string, want string) string {
	w := slices.Index(Canonical, want)
	if w < 0 {
		return ""
	}
	bestIdx, bestGap := -1, 0
	for _, l := range levels {
		i := slices.Index(Canonical, l)
		if i < 0 {
			continue
		}
		gap := i - w
		if gap < 0 {
			gap = -gap
		}
		if bestIdx < 0 || gap < bestGap || gap == bestGap && i < bestIdx {
			bestIdx, bestGap = i, gap
		}
	}
	if bestIdx < 0 {
		return ""
	}
	return Canonical[bestIdx]
}

// registry maps a dialect name (Catalog.Dialects values) to its implementation.
var registry = map[string]Dialect{
	"basalt":           basalt{},
	"llamacpp-inkling": llamacppInkling,
	"llamacpp-qwen4":   llamacppQwen4,
	"none":             none{},
	"passthrough":      passthrough{},
	"tabbyapi":         tabbyapi,
	"vllm-qwen3":       vllmQwen3,
}

// Get returns the dialect named name.
func Get(name string) (Dialect, error) {
	d, ok := registry[name]
	if !ok {
		return nil, fmt.Errorf("unknown dialect %q", name)
	}
	return d, nil
}
