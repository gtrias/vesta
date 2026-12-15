package roles

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"time"

	"github.com/vestahq/vesta/internal/audition"
	"github.com/vestahq/vesta/internal/cookbook"
	"github.com/vestahq/vesta/internal/duration"
	"github.com/vestahq/vesta/internal/quota"
)

// Omp is what omp keeps on this Host that the Cookbook's references can be checked against. Present is false on a
// Host without omp, and then nothing is checked.
type Omp struct {
	Present   bool
	Models    quota.Models // omp's model cache, for the Providers of the Plans omp holds; nil when it has none
	ModelsErr error
	Readings  []quota.Reading // the newest reading of each limit in omp's usage_history
	UsageErr  error
}

// ReadOmp reads omp's model cache for the Providers of the Plans omp holds, and its usage readings, at their default
// places. Both are read-only. A missing file is no omp data, not an error.
func ReadOmp(ctx context.Context, cat *cookbook.Catalog) Omp {
	var o Omp
	usage, uerr := quota.OmpDB()
	models, merr := quota.OmpModelsDB()
	if uerr == nil {
		o.Present = exists(usage)
		o.Readings, o.UsageErr = quota.ReadOmp(ctx, usage, "")
	}
	if merr == nil {
		o.Present = o.Present || exists(models)
		var providers []string
		for _, p := range cat.Plans {
			if p.Holds("omp") {
				providers = append(providers, p.Provider)
			}
		}
		o.Models, o.ModelsErr = quota.ReadOmpModels(ctx, models, providers)
	}
	return o
}

func exists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

// Warn reads omp's data and the Cookbook's Auditions under cookbookDir and returns what Warnings says about them.
// current is each Harness's Role -> model now (Current); nil when unknown.
func Warn(ctx context.Context, cat *cookbook.Catalog, cookbookDir string, current map[string]map[string]string) []string {
	return Warnings(cat, ReadOmp(ctx, cat), current, cookbookDir, time.Now())
}

// Warnings lists what in the Cookbook omp cannot resolve or has no approval for, never as an error. Nothing when omp
// is not present on this Host. It covers:
//   - a Plan omp holds whose Provider or model is not in omp's model cache: omp's extension cannot resolve it and
//     Vesta's /choose per prompt is wasted;
//   - a Plan's quota or ceiling limit with no reading in omp's usage_history, which leaves the Plan with no Pace, or
//     whose newest reading is older than the limit's window (a quota's days; a ceiling's, the hours or days its limit id
//     ends in, as in anthropic:5h), so omp is no longer polling it and the Plan's Pace or ceiling never changes;
//   - a member of a Pool of a Role an Exam covers (its bars.json names the Role, or it holds a saved report for it)
//     whose Exam report is missing, stale or below the Role's bar (Examine): a Pool's membership is approval, and the
//     warning only warns. The model the Role uses now, or the Pool's first member, is the reference and needs none;
//   - a member of a Pool of an Audition Role (omp's default and task) that no Exam covers, without a saved Audition
//     for that Role that is still current. The Pool's first member and the model the Role uses now are the
//     references and need none.
func Warnings(cat *cookbook.Catalog, omp Omp, current map[string]map[string]string, cookbookDir string, now time.Time) []string {
	if cat == nil || !omp.Present {
		return nil
	}
	var out []string
	for _, name := range slices.Sorted(maps.Keys(cat.Plans)) {
		p := cat.Plans[name]
		if p.Holds("omp") {
			switch {
			case omp.ModelsErr != nil:
				out = append(out, fmt.Sprintf("plan %q: omp's model cache could not be read: %v", name, omp.ModelsErr))
			case omp.Models == nil:
			case len(omp.Models[p.Provider]) == 0:
				out = append(out, fmt.Sprintf("plan %q: provider %q is not in omp's model cache (models.db), so omp cannot resolve its models",
					name, p.Provider))
			default:
				for _, m := range p.Models {
					if !omp.Models.Has(p.Provider, m) {
						out = append(out, fmt.Sprintf("plan %q: model %s/%s is not in omp's model cache (models.db), so omp cannot resolve it",
							name, p.Provider, m))
					}
				}
			}
		}
		if omp.UsageErr != nil || len(omp.Readings) == 0 {
			continue
		}
		for _, l := range []struct {
			kind, id string
			window   time.Duration
		}{
			{"quota", limitOf(p.Quota), quotaWindow(p.Quota)},
			{"ceiling", ceilingOf(p.Ceiling), limitWindow(ceilingOf(p.Ceiling))},
		} {
			if l.id == "" {
				continue
			}
			i := slices.IndexFunc(omp.Readings, func(r quota.Reading) bool {
				return r.Provider == p.Provider && r.Limit == l.id
			})
			if i < 0 {
				out = append(out, fmt.Sprintf("plan %q: %s limit %s has no reading in omp's usage_history, so vesta plans shows none",
					name, l.kind, l.id))
				continue
			}
			if age := now.Sub(omp.Readings[i].RecordedAt); l.window > 0 && age > l.window {
				out = append(out, fmt.Sprintf("plan %q: %s limit %s: omp's newest reading is %s old, over its %s window, so omp has stopped polling it and vesta plans cannot use it",
					name, l.kind, l.id, duration.Short(age.Round(time.Minute)), duration.Short(l.window)))
			}
		}
	}
	return append(out, evidenceWarnings(cat, current, cookbookDir)...)
}

func limitOf(q *cookbook.Quota) string {
	if q == nil {
		return ""
	}
	return q.Limit
}

func ceilingOf(c *cookbook.Ceiling) string {
	if c == nil {
		return ""
	}
	return c.Limit
}

// quotaWindow is a quota window's length, 0 for no quota.
func quotaWindow(q *cookbook.Quota) time.Duration {
	if q == nil {
		return 0
	}
	return time.Duration(q.Days) * 24 * time.Hour
}

// windowSuffix finds the window a limit id ends in: anthropic:5h, zai:credits:1w, rolling-5h.
var windowSuffix = regexp.MustCompile(`(?:^|[:-])(\d+)([hdw])$`)

// limitWindow is the window a limit id names by its ending, 0 when it names none (openai-codex:primary).
func limitWindow(id string) time.Duration {
	m := windowSuffix.FindStringSubmatch(id)
	if m == nil {
		return 0
	}
	n, err := strconv.Atoi(m[1])
	if err != nil {
		return 0
	}
	unit := map[string]time.Duration{"h": time.Hour, "d": 24 * time.Hour, "w": 7 * 24 * time.Hour}[m[2]]
	return time.Duration(n) * unit
}

// evidenceWarnings reports the members of Pools that lack the evidence their Role asks for: a passing Exam report for a
// Role an Exam covers, else a current saved Audition for omp's default and task Roles.
func evidenceWarnings(cat *cookbook.Catalog, current map[string]map[string]string, cookbookDir string) []string {
	var out []string
	for _, h := range slices.Sorted(maps.Keys(cat.Roles)) {
		for _, role := range slices.Sorted(maps.Keys(cat.Roles[h])) {
			if x := Examine(cat, cookbookDir, h, role, current[h][role]); x != nil {
				out = append(out, examWarnings(cat.Roles[h][role], h, role, x)...)
			} else if h == "omp" && (role == audition.RoleDefault || role == audition.RoleTask) {
				out = append(out, auditionWarnings(cat, role, current, cookbookDir)...)
			}
		}
	}
	return out
}

// examWarnings is one warning for each member of the Role's Pool whose Exam status is not passed or reference.
func examWarnings(pool, harness, role string, x *RoleExam) []string {
	var out []string
	for _, m := range x.Members {
		if m.InPool && m.Status != ExamPassed && m.Status != ExamReference {
			out = append(out, fmt.Sprintf("pool %q member %s (%s Role %s): exam %s: %s", pool, m.Member, harness, role, m.Status, m.Why))
		}
	}
	return out
}

// auditionWarnings reports the members of the Pool of omp's Role role that lack a current saved Audition.
func auditionWarnings(cat *cookbook.Catalog, role string, current map[string]map[string]string, cookbookDir string) []string {
	var out []string
	poolName, ok := cat.Roles["omp"][role]
	if !ok {
		return nil
	}
	members := cat.Pools[poolName].Members
	if len(members) == 0 {
		return nil
	}
	names := make([]string, len(members))
	for i, m := range members {
		names[i] = inHarness("omp", m, cat.Plans)
	}
	inUse := current["omp"][role]
	for i, m := range members {
		if i == 0 || names[i] == inUse {
			continue
		}
		if why := auditionProblem(cookbookDir, role, names[i], func(ref string) bool {
			return ref == inUse || slices.Contains(names, ref)
		}); why != "" {
			out = append(out, fmt.Sprintf("pool %q member %s (omp Role %s): %s", poolName, m, role, why))
		}
	}
	return out
}

// auditionProblem says why the Cookbook has no current Audition of candidate for role, "" when it has one. It is
// current when its file is not marked stale and its reference is still a model the Role uses or may use (usable).
func auditionProblem(cookbookDir, role, candidate string, usable func(reference string) bool) string {
	path := (audition.Body{Role: role, Candidate: candidate}).Path()
	b, err := os.ReadFile(filepath.Join(cookbookDir, filepath.FromSlash(path)))
	if errors.Is(err, fs.ErrNotExist) {
		return fmt.Sprintf("no saved Audition (%s); membership is approval: vesta audition run --role %s --candidate %s",
			path, role, candidate)
	}
	var a audition.Body
	if err == nil {
		err = json.Unmarshal(b, &a)
	}
	switch {
	case err != nil:
		return fmt.Sprintf("its saved Audition %s cannot be read: %v", path, err)
	case a.Stale:
		return fmt.Sprintf("its saved Audition %s is stale; run it again and vesta audition save %s %s", path, role, candidate)
	case !usable(a.Reference):
		return fmt.Sprintf("its saved Audition %s is stale: its reference %s is no longer a model the Role uses or may use", path, a.Reference)
	}
	return ""
}
