package deploy

import (
	"slices"
	"time"

	"github.com/vestahq/vesta/internal/cookbook"
	"github.com/vestahq/vesta/internal/fit"
	"github.com/vestahq/vesta/internal/units"
)

// sharePlan is what a start does about the other live Deployments (ADR 0021): keep names the ones that stay loaded
// beside it, and need is the card memory in MiB its engine is held to (0: the whole card, so nothing stays).
type sharePlan struct {
	keep map[string]bool
	need uint64
}

// needMiB is the card memory a member of g needs in MiB: the peak measured on this Host, rounded up, plus the Group's
// headroom. ok is false when no peak is measured.
func (m *Manager) needMiB(recipeID string, g cookbook.Group) (need uint64, ok bool) {
	if m.st == nil {
		return 0, false
	}
	p, found, err := m.st.PeakFor(recipeID)
	if err != nil || !found || p.VRAM == 0 {
		return 0, false
	}
	return (p.VRAM+units.MiB-1)/units.MiB + uint64(g.Headroom()), true
}

// planShare decides, for the start of rec, which live Deployments stay. Only a member of a Group shares, and only with
// live members of the same Group that were started with a need (the others hold the whole card). A member with a
// measured peak is always started with its need, so the next member can join it; one without starts alone and holds the
// whole card, which is how its peak gets measured. When the members that stay and rec do not all fit, the member that
// has been idle longest stops first. force starts rec alone. Callers hold opMu.
func (m *Manager) planShare(cat *cookbook.Catalog, rec cookbook.Recipe, v fit.Verdict, force bool) (sharePlan, error) {
	name, g, ok := cat.GroupOf(rec.ID)
	if !ok || force {
		return sharePlan{}, nil
	}
	need, measured := m.needMiB(rec.ID, g)
	m.mu.Lock()
	var members []*run
	for _, o := range m.liveRunsLocked("") {
		if o.name == rec.Short() || o.need == 0 || o.stuck {
			continue
		}
		if n, _, in := cat.GroupOf(o.recipe); in && n == name {
			members = append(members, o)
		}
	}
	m.mu.Unlock()
	if !measured {
		if len(members) > 0 {
			return sharePlan{}, unmeasuredError{key: rec.Short(), group: name, member: rec.Short()}
		}
		return sharePlan{}, nil
	}
	if len(members) == 0 {
		if v.CardFreeKnown && need > v.CardFree>>20 {
			return sharePlan{}, groupShortError{key: rec.Short(), group: name, needMiB: need, freeMiB: v.CardFree >> 20, headroomMiB: uint64(g.Headroom())}
		}
		return sharePlan{need: need}, nil
	}
	// The longest idle first; a member serving requests goes last.
	m.mu.Lock()
	idleSince := func(r *run) time.Time {
		if r.users > 0 {
			return m.now()
		}
		if r.lastUsed.After(r.status.Since) {
			return r.lastUsed
		}
		return r.status.Since
	}
	slices.SortFunc(members, func(a, b *run) int { return idleSince(a).Compare(idleSince(b)) })
	m.mu.Unlock()
	if !v.CardFreeKnown {
		// Without a reading of the card nothing says that they fit together: start alone, with the need.
		return sharePlan{need: need}, nil
	}
	budget := v.CardFree >> 20
	sum := need
	for _, o := range members {
		sum += o.need
	}
	keep := map[string]bool{}
	for _, o := range members {
		keep[o.name] = true
	}
	for _, o := range members {
		if sum <= budget {
			break
		}
		delete(keep, o.name)
		sum -= o.need
	}
	if need > budget {
		return sharePlan{}, groupShortError{key: rec.Short(), group: name, needMiB: need, freeMiB: budget, headroomMiB: uint64(g.Headroom())}
	}
	return sharePlan{keep: keep, need: need}, nil
}

// span is a time during which a Deployment held the card.
type span struct{ from, to time.Time } // to is zero while it still does

// maxPast bounds past: SharedDuring looks at requests, which are minutes long, not at history.
const maxPast = 64

// rememberSpanLocked keeps the holding span of r, which a newer run replaces. Callers hold mu.
func (m *Manager) rememberSpanLocked(r *run) {
	if r.grantedAt.IsZero() {
		return
	}
	s := span{from: r.grantedAt}
	if !r.live() {
		s.to = r.status.Since
	}
	m.past = append(m.past, s)
	if len(m.past) > maxPast {
		m.past = m.past[len(m.past)-maxPast:]
	}
}

// SharedDuring reports whether more than one Deployment held the card at any point between from and to: a request
// that ran then was served on a shared card (ADR 0021), so its speed is not the model's own.
func (m *Manager) SharedDuring(from, to time.Time) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	spans := slices.Clone(m.past)
	for _, r := range m.runs {
		if r.grantedAt.IsZero() {
			continue
		}
		s := span{from: r.grantedAt}
		if !r.live() {
			s.to = r.status.Since
		}
		spans = append(spans, s)
	}
	for i, a := range spans {
		for _, b := range spans[i+1:] {
			lo := a.from
			if b.from.After(lo) {
				lo = b.from
			}
			if lo.Before(from) {
				lo = from
			}
			hi := to
			for _, e := range []time.Time{a.to, b.to} {
				if !e.IsZero() && e.Before(hi) {
					hi = e
				}
			}
			if lo.Before(hi) {
				return true
			}
		}
	}
	return false
}
