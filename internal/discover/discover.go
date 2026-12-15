// Package discover ranks the models the Fleet can run: by intelligence (Artificial Analysis index from models.json),
// by speed (measured by Vesta first, then the newest lab proof), or by adoption in the Registry. It lists each
// model's recipes on the Fleet's cards with where every number comes from.
package discover

import (
	"cmp"
	"encoding/json"
	"slices"
	"time"

	"github.com/vestahq/vesta/internal/cookbook"
	"github.com/vestahq/vesta/internal/telemetry"
)

// Host is one Host of the Fleet as the Models view sees it.
type Host struct {
	Name   string   `json:"name"`
	Cards  []string `json:"cards"` // a card id repeated means several cards of that kind
	Local  bool     `json:"local"`
	UI     string   `json:"ui,omitempty"` // the Host's web UI; "" for this Host
	Status string   `json:"status"`       // "ok", or "unreachable" when its measured speeds could not be read
}

// Inputs is everything Models reads.
type Inputs struct {
	Catalog   *cookbook.Catalog
	Hosts     []Host                                // this Host first
	Speeds    map[string]map[string]telemetry.Speed // host -> recipe id -> measured speed
	States    map[string]string                     // recipe id -> deploy.State, this Host only
	Downloads map[string]int                        // models.json "hf" repo -> Hugging Face downloads, last 30 days
	// Room is each Host's room verdicts (host -> recipe id -> "" or why it cannot start it: RAM, disk, not installed;
	// see fit.Rooms). A Host without an entry did not send them; a recipe missing from a Host's entry is not in that
	// Host's catalog.
	Room map[string]map[string]string
	// Installed is each Host's install verdicts (host -> recipe id -> installed), from the same check as Room. A Host
	// without an entry, or without that recipe in it, did not say (an older vesta); Recipe.Installed is nil then.
	Installed map[string]map[string]bool
}

// Intelligence is a model's Artificial Analysis index.
type Intelligence struct {
	Index float64 `json:"index"`
	Name  string  `json:"name"` // the variant Artificial Analysis rated
	At    string  `json:"at"`
}

// Adoption is how much the Registry has proven a model: on how many cards, with how many proofs, and when last.
type Adoption struct {
	Cards        int    `json:"cards"`
	Proofs       int    `json:"proofs"`
	Latest       string `json:"latest,omitempty"`
	Downloads30d int    `json:"downloads_30d,omitempty"`
}

// Speed is one recipe's speed and where it comes from: "measured" by Vesta on its Host, or a "lab" proof.
type Speed struct {
	DecodeTPS  float64 `json:"decode_tps"`
	PrefillTPS float64 `json:"prefill_tps,omitempty"`
	TTFTMS     int64   `json:"ttft_ms,omitempty"`
	Source     string  `json:"source"`
	Runs       int     `json:"runs"` // answers measured, or proofs with a speed
	At         string  `json:"at,omitempty"`
}

// Best is a model's fastest recipe that its Host can run.
type Best struct {
	DecodeTPS  float64 `json:"decode_tps"`
	PrefillTPS float64 `json:"prefill_tps,omitempty"`
	Source     string  `json:"source"`
	Recipe     string  `json:"recipe"`
	Host       string  `json:"host"`
}

// VRAM is the card's memory and, when measured, the recipe's peak.
type VRAM struct {
	CardGiB int     `json:"card_gib"`
	PeakGiB float64 `json:"peak_gib,omitempty"`
}

// Recipe is one recipe of a model on one Host.
type Recipe struct {
	ID       string   `json:"id"`
	Name     string   `json:"name"`
	Host     string   `json:"host"`
	Card     string   `json:"card"`
	Local    bool     `json:"local"`
	Engine   string   `json:"engine"`
	Profile  string   `json:"profile"`
	Template bool     `json:"template"`
	Ctx      int      `json:"ctx"`
	Source   string   `json:"source"`            // "cookbook", or the name of its Registry
	Status   string   `json:"status"`            // "draft", "proven", "reported" (by its author only) or "unproven"
	Alias    string   `json:"alias,omitempty"`   // the first of Aliases
	Aliases  []string `json:"aliases,omitempty"` // every alias that names it, sorted
	// Installed is whether its Host has its weights and engine in place; nil when the Host did not say.
	Installed *bool             `json:"installed,omitempty"`
	State     string            `json:"state,omitempty"` // this Host only
	Speed     *Speed            `json:"speed"`
	VRAM      VRAM              `json:"vram"`
	Needs     int               `json:"needs"` // cards the launch needs
	Runnable  bool              `json:"runnable"`
	Short     string            `json:"short,omitempty"`   // why its Host cannot run it besides cards: RAM, disk, not there
	Quant     *Quant            `json:"quant,omitempty"`   // nil when its weights' names do not say
	Adapter   *cookbook.Adapter `json:"adapter,omitempty"` // its LoRA adapter, when it applies one
	Error     string            `json:"error,omitempty"`   // why its launch does not render
	Launch    *cookbook.Launch  `json:"launch,omitempty"`  // frozen profiles only, for the read-only panel
}

// Model is one model the Fleet can run, with its recipes on the Fleet's cards.
type Model struct {
	ID           string        `json:"id"`
	Name         string        `json:"name"`
	Family       string        `json:"family,omitempty"`
	Released     string        `json:"released,omitempty"`
	Reasoning    bool          `json:"reasoning"`
	Vision       bool          `json:"vision"`
	GoodFor      string        `json:"good_for,omitempty"`
	About        string        `json:"about,omitempty"`
	Intelligence *Intelligence `json:"intelligence"`
	Adoption     Adoption      `json:"adoption"`
	Best         *Best         `json:"best"`
	Runnable     bool          `json:"runnable"`        // a Host of the Fleet can run one of its recipes
	Quant        *Quant        `json:"quant,omitempty"` // the most bits a runnable recipe has, when all are known
	Hosts        []string      `json:"hosts"`
	Recipes      []Recipe      `json:"recipes"`
}

// Models lists the models with a recipe on a card of in.Hosts, sorted by sort: "smartest" (index, unrated last, then
// best speed), "fastest" (best decode speed) or "used" (adoption: cards, proofs, newest proof). Any other sort is
// "smartest". In every sort the models no Host can run come after the others.
func Models(in Inputs, sort string) []Model {
	cat := in.Catalog
	byModel := map[string][]Recipe{}
	for _, h := range in.Hosts {
		for _, r := range cat.Recipes {
			if !slices.Contains(h.Cards, r.Card) {
				continue
			}
			byModel[r.Model] = append(byModel[r.Model], recipeOf(in, cat, h, r))
		}
	}
	adoption := adoptionOf(cat)
	order := map[string]int{}
	for i, h := range in.Hosts {
		order[h.Name] = i
	}
	out := make([]Model, 0, len(byModel))
	for id, rs := range byModel {
		slices.SortFunc(rs, func(a, b Recipe) int {
			return cmp.Or(cmp.Compare(order[a.Host], order[b.Host]), -boolCmp(a.Runnable, b.Runnable),
				-cmp.Compare(decode(a.Speed), decode(b.Speed)), cmp.Compare(a.ID, b.ID))
		})
		m := modelOf(cat, id, in.Downloads)
		m.Adoption.Cards, m.Adoption.Proofs, m.Adoption.Latest = adoption[id].cards, adoption[id].proofs, adoption[id].latest
		m.Recipes = rs
		for _, r := range rs {
			if !slices.Contains(m.Hosts, r.Host) {
				m.Hosts = append(m.Hosts, r.Host)
			}
			if r.Runnable && r.Speed != nil && (m.Best == nil || r.Speed.DecodeTPS > m.Best.DecodeTPS) {
				m.Best = &Best{DecodeTPS: r.Speed.DecodeTPS, PrefillTPS: r.Speed.PrefillTPS, Source: r.Speed.Source,
					Recipe: r.ID, Host: r.Host}
			}
		}
		m.Runnable, m.Quant = fleetQuant(rs)
		out = append(out, m)
	}
	by := byPreset(sort)
	slices.SortFunc(out, func(a, b Model) int { return cmp.Or(-boolCmp(a.Runnable, b.Runnable), by(a, b)) })
	return out
}

// fleetQuant reports whether any recipe is runnable and the quant with the most bits among the runnable ones. A recipe
// of unknown quant may run the full model, so it leaves the answer unknown; a quantized one of unknown bits (EXL3) only
// adds nothing.
func fleetQuant(rs []Recipe) (bool, *Quant) {
	runnable, unknown := false, false
	var best *Quant
	for _, r := range rs {
		if !r.Runnable {
			continue
		}
		runnable = true
		switch {
		case r.Quant == nil:
			unknown = true
		case r.Quant.Bits > 0 && (best == nil || r.Quant.Bits > best.Bits):
			best = r.Quant
		}
	}
	if unknown {
		return runnable, nil
	}
	return runnable, best
}

// byPreset orders models for a sort preset; ties fall back to the model id.
func byPreset(sort string) func(a, b Model) int {
	best := func(m Model) float64 {
		if m.Best == nil {
			return -1
		}
		return m.Best.DecodeTPS
	}
	index := func(m Model) float64 {
		if m.Intelligence == nil {
			return -1
		}
		return m.Intelligence.Index
	}
	switch sort {
	case "fastest":
		return func(a, b Model) int {
			return cmp.Or(-cmp.Compare(best(a), best(b)), -cmp.Compare(index(a), index(b)), cmp.Compare(a.ID, b.ID))
		}
	case "used":
		return func(a, b Model) int {
			return cmp.Or(-cmp.Compare(a.Adoption.Cards, b.Adoption.Cards), -cmp.Compare(a.Adoption.Proofs, b.Adoption.Proofs),
				-cmp.Compare(a.Adoption.Latest, b.Adoption.Latest), cmp.Compare(a.ID, b.ID))
		}
	default:
		return func(a, b Model) int {
			return cmp.Or(-cmp.Compare(index(a), index(b)), -cmp.Compare(best(a), best(b)), cmp.Compare(a.ID, b.ID))
		}
	}
}

// recipeOf is r on h: its launch, status, speed (measured on h first, else the newest lab proof) and whether h runs it.
func recipeOf(in Inputs, cat *cookbook.Catalog, h Host, r cookbook.Recipe) Recipe {
	_, template := cat.Profiles[r.LaunchID()]
	v := Recipe{ID: r.ID, Name: r.Short(), Host: h.Name, Card: r.Card, Local: h.Local, Profile: r.LaunchID(),
		Template: template, Source: r.Source, Status: status(r), Alias: cat.AliasFor(r.ID), Aliases: cat.AliasesFor(r.ID), Adapter: r.Adapter, Needs: 1,
		VRAM: VRAM{CardGiB: cat.Cards[r.Card].VRAMGB}}
	if h.Local {
		v.State = in.States[r.ID]
	}
	l, err := cat.Launch(r)
	if err != nil {
		v.Error = err.Error()
	} else {
		v.Engine, v.Ctx = l.Engine, l.Ctx
		machines := rawInt(l.Raw["machines"])
		v.Needs = rawInt(l.Raw["cards"]) * machines
		v.Runnable = machines == 1 && count(h.Cards, r.Card) >= v.Needs
		v.Quant = quantOf(l)
		if !template {
			v.Launch = &l
		}
	}
	if sp, ok := in.Speeds[h.Name][r.ID]; ok && sp.Runs > 0 {
		v.Speed = &Speed{DecodeTPS: round1(sp.DecodeTPS), PrefillTPS: round1(sp.PrefillTPS), TTFTMS: sp.TTFTMS,
			Source: "measured", Runs: sp.Runs, At: day(sp.Last)}
		if sp.PeakVRAM > 0 {
			v.VRAM.PeakGiB = round1(float64(sp.PeakVRAM) / (1 << 30))
		}
	} else {
		v.Speed = labSpeed(r.Proof)
	}
	// The Host's verdict stands: it already lets a recipe that reached Ready there past its RAM and disk needs, but not
	// past an install it lacks (fit.Rooms).
	if inst, ok := in.Installed[h.Name][r.ID]; ok {
		v.Installed = &inst
	}
	if room := in.Room[h.Name]; room != nil && v.Error == "" {
		why, ok := room[r.ID]
		if !ok {
			why = h.Name + " does not have this recipe"
		}
		v.Short = why
		v.Runnable = v.Runnable && why == ""
	}
	return v
}

// labSpeed is the newest proof with a speed that is not withdrawn, or nil.
func labSpeed(proofs []cookbook.Proof) *Speed {
	var newest *cookbook.Proof
	runs := 0
	for i, p := range proofs {
		if p.Withdrawn || p.TPS <= 0 {
			continue
		}
		runs++
		if newest == nil || p.At > newest.At {
			newest = &proofs[i]
		}
	}
	if newest == nil {
		return nil
	}
	return &Speed{DecodeTPS: newest.TPS, PrefillTPS: newest.Prefill, Source: "lab", Runs: runs, At: newest.At}
}

func status(r cookbook.Recipe) string {
	if r.Draft {
		return "draft"
	}
	reported := false
	for _, p := range r.Proof {
		switch {
		case p.Withdrawn:
		case p.Reported:
			reported = true
		default:
			return "proven"
		}
	}
	if reported {
		return "reported"
	}
	return "unproven"
}

type adoptionCount struct {
	cards  int
	proofs int
	latest string
}

// adoptionOf counts, per model, the cards it has a proof on that is not withdrawn, those proofs, and the newest.
func adoptionOf(cat *cookbook.Catalog) map[string]adoptionCount {
	cards := map[string]map[string]bool{}
	out := map[string]adoptionCount{}
	for _, r := range cat.Recipes {
		a := out[r.Model]
		for _, p := range r.Proof {
			if p.Withdrawn {
				continue
			}
			a.proofs++
			a.latest = max(a.latest, p.At)
			if cards[r.Model] == nil {
				cards[r.Model] = map[string]bool{}
			}
			cards[r.Model][r.Card] = true
		}
		a.cards = len(cards[r.Model])
		out[r.Model] = a
	}
	return out
}

// modelOf reads a model's metadata from models.json; a model it does not list is named by its id.
func modelOf(cat *cookbook.Catalog, id string, downloads map[string]int) Model {
	meta := cat.Models[id]
	str := func(k string) string { s, _ := meta[k].(string); return s }
	flag := func(k string) bool { b, _ := meta[k].(bool); return b }
	m := Model{ID: id, Name: cmp.Or(str("name"), id), Family: str("family"), Released: str("released"),
		Reasoning: flag("reasoning"), Vision: flag("vision"), GoodFor: str("good_for"), About: str("about"),
		Hosts: []string{}}
	if aa, ok := meta["aa"].(map[string]any); ok {
		if idx, ok := number(aa["index"]); ok {
			name, _ := aa["name"].(string)
			at, _ := aa["at"].(string)
			m.Intelligence = &Intelligence{Index: idx, Name: name, At: at}
		}
	}
	if hf := str("hf"); hf != "" {
		m.Adoption.Downloads30d = downloads[hf]
	}
	return m
}

func number(v any) (float64, bool) {
	switch x := v.(type) {
	case float64:
		return x, true
	case json.Number:
		f, err := x.Float64()
		return f, err == nil
	}
	return 0, false
}

// rawInt reads a launch's count field (cards, machines); missing or invalid is 1.
func rawInt(v any) int {
	if f, ok := number(v); ok && f >= 1 {
		return int(f)
	}
	return 1
}

func count(xs []string, x string) int {
	n := 0
	for _, y := range xs {
		if y == x {
			n++
		}
	}
	return n
}

func decode(s *Speed) float64 {
	if s == nil {
		return -1
	}
	return s.DecodeTPS
}

func boolCmp(a, b bool) int {
	switch {
	case a == b:
		return 0
	case a:
		return 1
	default:
		return -1
	}
}

func round1(f float64) float64 { return float64(int64(f*10+0.5)) / 10 }

func day(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.UTC().Format(time.DateOnly)
}

// IndexOf is the Artificial Analysis index models.json gives the model id, and whether it rates it.
func IndexOf(cat *cookbook.Catalog, id string) (float64, bool) {
	m := modelOf(cat, id, nil)
	if m.Intelligence == nil {
		return 0, false
	}
	return m.Intelligence.Index, true
}
