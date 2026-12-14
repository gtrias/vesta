package audition

import (
	"crypto/sha1"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"maps"
	"math"
	"slices"
	"strings"

	"github.com/vestahq/vesta/internal/telemetry"
)

// Picks a judge makes, as the side they saw, and what a pick means.
const (
	PickA   = "A"
	PickB   = "B"
	PickTie = "tie"

	VerdictCandidate = "candidate"
	VerdictReference = "reference"
	VerdictTie       = "tie"
)

// CandidateIsA reports which side the candidate's answer takes in the blind pair of a Sample: A when sha1("id:model")
// is even as an integer. The rule is fixed: Verdicts keep their meaning only while it is.
func CandidateIsA(sample, model string) bool {
	sum := sha1.Sum([]byte(sample + ":" + model))
	return sum[len(sum)-1]&1 == 0
}

// Judge says what a pick on the blind pair of sample and model meant: the candidate won, the reference won, or a tie.
func Judge(sample, model, pick string) (string, error) {
	switch pick {
	case PickTie:
		return VerdictTie, nil
	case PickA, PickB:
		if (pick == PickA) == CandidateIsA(sample, model) {
			return VerdictCandidate, nil
		}
		return VerdictReference, nil
	}
	return "", fmt.Errorf("pick %q: want A, B or tie", pick)
}

// pairOrder sorts pairs into the order the judge sees them: by sha1("order:id:model"), a fixed shuffle that does not
// move when pairs are added.
func pairOrder(keys []telemetry.VerdictKey) {
	hash := func(k telemetry.VerdictKey) string {
		sum := sha1.Sum([]byte("order:" + k.Sample + ":" + k.Model))
		return hex.EncodeToString(sum[:])
	}
	slices.SortFunc(keys, func(a, b telemetry.VerdictKey) int { return strings.Compare(hash(a), hash(b)) })
}

// Tally counts a candidate's Verdicts against the reference.
type Tally struct {
	N    int `json:"n"` // judged
	Win  int `json:"win"`
	Tie  int `json:"tie"`
	Loss int `json:"loss"`
}

func (t *Tally) add(verdict string) {
	t.N++
	switch verdict {
	case VerdictCandidate:
		t.Win++
	case VerdictTie:
		t.Tie++
	default:
		t.Loss++
	}
}

// Both is a number for the candidate and the same for the reference.
type Both struct {
	Candidate float64 `json:"candidate"`
	Reference float64 `json:"reference"`
}

// Body is what the Cookbook keeps of an Audition: a candidate's tallies against a Role's reference, over the pairs
// judged. Seconds are rounded to a tenth and dollars to a hundredth of a cent, so the file does not change with the
// order the sums are made in.
type Body struct {
	Role      string `json:"role"`
	Candidate string `json:"candidate"` // provider/model
	Reference string `json:"reference"` // the model whose steps were sampled
	Tally
	Groups  map[string]Tally `json:"groups"`
	MedianS Both             `json:"median_s"` // median seconds a step took
	// CostUSD is the API-equivalent $ over the judged steps, comparable between the two sides. The reference's is what
	// omp recorded in the session. The candidate's is what the reference's tokens of each step would cost at the
	// candidate's own learned prices (see Prices): the reference's input, cache-read and cache-write tokens, so the
	// context is read from cache as the reference read it, plus the candidate's own output tokens at its output price.
	// A candidate with no learned cache-write price but an input price is a Provider that records no cache writes and
	// bills those tokens as input, so the reference's cache-write tokens are priced at its input price.
	// A Local model (provider vesta, or vesta-<host> for a peer's, served by the Fleet) costs no quota: its $ is 0
	// whatever omp recorded, as candidate and as reference, and its steps are never unpriced.
	// Replaying a step costs the candidate more than that, since it writes the whole context to its cache, and omp's
	// recorded cost of the replay says so. When the candidate has no learned price for a category a step needs, or a
	// step carries no usage, that step's candidate cost is omp's real one and Unpriced counts it.
	CostUSD  Both `json:"cost_usd"`
	Unpriced int  `json:"unpriced"` // judged steps whose candidate cost is omp's real one, not the comparable one
	Stale    bool `json:"stale"`    // the reference is no longer what the Role uses or may use
}

// Worst is the group with the lowest share of ties and wins among the groups with at least WorstMin judged pairs;
// ok is false when no group has that many. Ties go to the group with more pairs, then to the first by name.
func (b Body) Worst() (group string, t Tally, ok bool) {
	share := func(t Tally) float64 { return float64(t.Win+t.Tie) / float64(t.N) }
	for _, g := range slices.Sorted(maps.Keys(b.Groups)) {
		c := b.Groups[g]
		if c.N < WorstMin {
			continue
		}
		if !ok || share(c) < share(t) || share(c) == share(t) && c.N > t.N {
			group, t, ok = g, c, true
		}
	}
	return group, t, ok
}

// WorstMin is the fewest judged pairs a group needs to be named by Worst.
const WorstMin = 3

// SaveMinPct is the share of judged pairs, in whole percent, the candidate must tie or win for the Audition to be worth
// saving. The approvals so far fall on both sides: Sonnet as the base member of default (82 %) was approved, GPT (53 %,
// with a worst group at 0/0/6) was not. 70 % sits between them, nearer the approved one.
const SaveMinPct = 70

// WorthSaving is whether the candidate tied or won at least SaveMinPct of the judged pairs. False with none judged.
func (b Body) WorthSaving() bool { return b.N > 0 && 100*(b.Win+b.Tie) >= SaveMinPct*b.N }

// Summary is an Audition as the Roles view shows it: its Body, whether the Cookbook holds exactly that, and how many
// answered pairs have no Verdict yet.
type Summary struct {
	Body
	Saved bool `json:"saved"`
	Left  int  `json:"left"`
}

// File is the Cookbook's file for the Audition: the Body as indented JSON.
func (b Body) File() ([]byte, error) {
	out, err := json.MarshalIndent(b, "", "  ")
	return append(out, '\n'), err
}

// Path is where the Audition lives in the Cookbook: vesta/auditions/<role>/<slug(candidate)>.json.
func (b Body) Path() string { return "vesta/auditions/" + b.Role + "/" + Slug(b.Candidate) + ".json" }

// Summarize computes the Audition of every (Role, candidate) with an answer, sorted by Role then candidate, from the
// Samples (their Index suffices), the answers and the last Verdict of each pair. A Verdict on a pair with no Sample
// or answer is not counted. prices are the learned prices that make the candidate's cost comparable. fresh says
// whether a Role may still use its reference model; nil counts none as stale.
func Summarize(samples []Sample, answers map[telemetry.VerdictKey]Answer, verdicts map[telemetry.VerdictKey]telemetry.Verdict,
	prices Prices, fresh func(role, reference string) bool) []Summary {
	byID := make(map[string]Sample, len(samples))
	for _, s := range samples {
		byID[s.ID] = s
	}
	type auditKey struct{ role, candidate string }
	pairs := map[auditKey][]telemetry.VerdictKey{}
	for k := range answers {
		if s, ok := byID[k.Sample]; ok {
			ak := auditKey{s.Role, k.Model}
			pairs[ak] = append(pairs[ak], k)
		}
	}
	var out []Summary
	for ak, keys := range pairs {
		slices.SortFunc(keys, func(a, b telemetry.VerdictKey) int { return strings.Compare(a.Sample, b.Sample) })
		refs := map[string]int{}
		for _, k := range keys {
			refs[byID[k.Sample].Reference.Model]++
		}
		b := Body{Role: ak.role, Candidate: ak.candidate, Groups: map[string]Tally{}}
		for m, n := range refs {
			if n > refs[b.Reference] || n == refs[b.Reference] && m < b.Reference {
				b.Reference = m
			}
		}
		var dur, refDur []float64
		left := 0
		for _, k := range keys {
			v, ok := verdicts[k]
			if !ok {
				left++
				continue
			}
			s, a := byID[k.Sample], answers[k]
			b.add(v.Verdict)
			g := b.Groups[s.Group]
			g.add(v.Verdict)
			b.Groups[s.Group] = g
			dur = append(dur, float64(a.DurationMS)/1000)
			refDur = append(refDur, float64(s.Reference.DurationMS)/1000)
			cost, priced := comparableCost(prices, a, s.Reference)
			if !priced {
				b.Unpriced++
			}
			b.CostUSD.Candidate += cost
			if !IsLocal(s.Reference.Model) {
				b.CostUSD.Reference += s.Reference.CostUSD
			}
		}
		b.MedianS = Both{round(median(dur), 1), round(median(refDur), 1)}
		b.CostUSD = Both{round(b.CostUSD.Candidate, 4), round(b.CostUSD.Reference, 4)}
		b.Stale = fresh != nil && !fresh(b.Role, b.Reference)
		out = append(out, Summary{Body: b, Left: left})
	}
	slices.SortFunc(out, func(a, b Summary) int {
		if c := strings.Compare(a.Role, b.Role); c != 0 {
			return c
		}
		return strings.Compare(a.Candidate, b.Candidate)
	})
	return out
}

// IsLocal reports whether a provider/model is served by the Fleet and so costs no quota: its provider is vesta, or
// vesta-<host> for a peer's. omp's sessions from before the rename name the same models llamos and llamos-<host>, and
// Samples keep being read from them, so those count as local too.
func IsLocal(model string) bool {
	provider, _, _ := strings.Cut(model, "/")
	for _, name := range []string{"vesta", "llamos"} {
		if provider == name || strings.HasPrefix(provider, name+"-") {
			return true
		}
	}
	return false
}

// comparableCost is what the candidate's answer costs on the reference's footing: ref's input, cache-read and
// cache-write tokens at the candidate's prices (cache writes at its input price when it has no cache-write price: it
// bills them as input), plus the candidate's output tokens at its output price. It is
// omp's real cost of the answer, and priced false, when a category the step needs has no price for the candidate or
// either side has no usage.
func comparableCost(prices Prices, a Answer, ref Answer) (cost float64, priced bool) {
	if IsLocal(a.Model) {
		return 0, true
	}
	if a.Usage.Output <= 0 || ref.Usage.Input+ref.Usage.CacheRead+ref.Usage.CacheWrite <= 0 {
		return a.CostUSD, false
	}
	for _, c := range categories {
		n := ref.Usage.tokens(c)
		if c == CatOutput {
			n = a.Usage.Output
		}
		if n <= 0 {
			continue
		}
		p, ok := prices.Price(a.Model, c)
		if !ok && c == CatCacheWrite {
			p, ok = prices.Price(a.Model, CatInput)
		}
		if !ok {
			return a.CostUSD, false
		}
		cost += float64(n) * p / 1e6
	}
	return cost, true
}

// median is the middle of xs, or the mean of the two in the middle; 0 for none.
func median(xs []float64) float64 {
	if len(xs) == 0 {
		return 0
	}
	s := slices.Sorted(slices.Values(xs))
	if n := len(s); n%2 == 0 {
		return (s[n/2-1] + s[n/2]) / 2
	}
	return s[len(s)/2]
}

func round(x float64, places int) float64 {
	p := math.Pow(10, float64(places))
	return math.Round(x*p) / p
}

// Next is the pair the judge sees next: the Sample without its transcript and without the reference's text, and the
// two answers in blind order. Candidate names the model, not its side.
type Next struct {
	Sample    Sample `json:"sample"`
	A         string `json:"a"`
	B         string `json:"b"`
	Candidate string `json:"candidate"`
	Done      int    `json:"done"`  // pairs judged, among those the filter keeps
	Total     int    `json:"total"` // pairs answered, among those the filter keeps
}

// Next returns the next answered pair without a Verdict in the judge's fixed order, among the pairs of role and
// candidate ("" keeps every one); nil when none is left.
func (s *Store) Next(verdicts map[telemetry.VerdictKey]telemetry.Verdict, role, candidate string) (*Next, error) {
	samples, err := s.Index()
	if err != nil {
		return nil, err
	}
	answers, err := s.Answers()
	if err != nil {
		return nil, err
	}
	byID := make(map[string]Sample, len(samples))
	for _, x := range samples {
		byID[x.ID] = x
	}
	var left []telemetry.VerdictKey
	done, total := 0, 0
	for k := range answers {
		x, ok := byID[k.Sample]
		if !ok || role != "" && x.Role != role || candidate != "" && k.Model != candidate {
			continue
		}
		total++
		if _, judged := verdicts[k]; judged {
			done++
		} else {
			left = append(left, k)
		}
	}
	if len(left) == 0 {
		return nil, nil
	}
	pairOrder(left)
	k := left[0]
	x, ok, err := s.Sample(k.Sample)
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, fmt.Errorf("sample %s has an answer but no file", k.Sample)
	}
	a, b := answers[k].Text, x.Reference.Text
	if !CandidateIsA(k.Sample, k.Model) {
		a, b = b, a
	}
	x.Transcript, x.Reference.Text = "", ""
	return &Next{Sample: x, A: a, B: b, Candidate: k.Model, Done: done, Total: total}, nil
}
