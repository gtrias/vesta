package discover

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/vestahq/vesta/internal/cookbook"
	"github.com/vestahq/vesta/internal/telemetry"
)

const (
	big   = "rtx-5090-32gb"
	small = "rtx-3090-24gb"
	other = "rtx-4090-24gb" // in the Registry, on no Host of the Fleet
)

func launch(id string, ctx int, cards int) cookbook.Launch {
	raw := map[string]any{"id": id}
	if cards > 1 {
		raw["cards"] = json.Number(itoa(cards))
	}
	return cookbook.Launch{ID: id, Engine: "vllm", Ctx: ctx, Raw: raw}
}

func itoa(n int) string { b, _ := json.Marshal(n); return string(b) }

func proof(at string, tps float64) cookbook.Proof {
	return cookbook.Proof{At: at, TPS: tps, Prefill: tps * 10}
}

// fleetCatalog: "smart" (index 40) runs slowly on the 3090 only; "fast" (index 10) has a measured local recipe, a
// faster lab recipe that needs 2 cards, and a Draft; "unrated" has no index and is proven on many cards; "away" runs
// on no card of the Fleet.
func fleetCatalog() *cookbook.Catalog {
	recipe := func(card, stem, model, launchID string, proofs ...cookbook.Proof) cookbook.Recipe {
		return cookbook.Recipe{ID: card + "/" + stem, Model: model, Engine: launchID + "@abc", Card: card, Proof: proofs,
			Source: "registry"}
	}
	draft := recipe(big, "fast.vllm.64k.d", "fast", "l-fast")
	draft.Draft, draft.Source = true, "cookbook"
	reported := recipe(small, "unrated.vllm.32k", "unrated", "l-unrated", cookbook.Proof{At: "2026-11-01", TPS: 90, Reported: true})
	return &cookbook.Catalog{
		Cards: map[string]cookbook.Card{big: {ID: big, VRAMGB: 32}, small: {ID: small, VRAMGB: 24}, other: {ID: other, VRAMGB: 24}},
		Launches: map[string]cookbook.Launch{
			"l-smart": launch("l-smart", 131072, 1), "l-fast": launch("l-fast", 65536, 1), "l-fast2": launch("l-fast2", 65536, 2),
			"l-unrated": launch("l-unrated", 32768, 1), "l-away": launch("l-away", 8192, 1),
		},
		Recipes: []cookbook.Recipe{
			recipe(small, "smart.vllm.128k", "smart", "l-smart", proof("2026-10-01", 20), proof("2026-11-01", 25)),
			recipe(big, "fast.vllm.64k", "fast", "l-fast", proof("2026-09-01", 150)),
			recipe(big, "fast.vllm.64k.2x", "fast", "l-fast2", proof("2026-09-02", 400)),
			draft,
			reported,
			recipe(other, "unrated.vllm.32k", "unrated", "l-unrated", proof("2026-11-20", 80)),
			recipe(big, "unrated.vllm.32k", "unrated", "l-unrated", proof("2026-11-10", 70)),
			recipe(other, "away.vllm.8k", "away", "l-away", proof("2026-11-30", 50)),
		},
		Aliases: map[string]string{"f": big + "/fast.vllm.64k"},
		Models: map[string]map[string]any{
			"smart": {"name": "Smart 70B", "family": "s", "reasoning": true, "good_for": "Hard problems",
				"aa": map[string]any{"index": 40.0, "name": "Smart (High)", "at": "2026-10-05"}, "hf": "org/smart"},
			"fast": {"name": "Fast 9B", "aa": map[string]any{"index": 10.0, "name": "Fast", "at": "2026-10-05"}},
		},
	}
}

func fleetInputs() Inputs {
	return Inputs{
		Catalog: fleetCatalog(),
		Hosts: []Host{
			{Name: "alpaca", Cards: []string{big}, Local: true, Status: "ok"},
			{Name: "vicuna", Cards: []string{small}, UI: "http://vicuna:7700/ui/", Status: "ok"},
		},
		Speeds: map[string]map[string]telemetry.Speed{
			"alpaca": {big + "/fast.vllm.64k": {Runs: 12, DecodeTPS: 210, PrefillTPS: 3000, TTFTMS: 90,
				Last: time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC), PeakVRAM: 30 << 30}},
		},
		States:    map[string]string{big + "/fast.vllm.64k": "ready"},
		Downloads: map[string]int{"org/smart": 1234},
	}
}

func ids(ms []Model) []string {
	out := make([]string, len(ms))
	for i, m := range ms {
		out[i] = m.ID
	}
	return out
}

func TestSortPresets(t *testing.T) {
	in := fleetInputs()
	for sort, want := range map[string][]string{
		"smartest": {"smart", "fast", "unrated"}, // the unrated one last
		"fastest":  {"fast", "unrated", "smart"}, // 210 measured, 90 reported, 25 lab
		"used":     {"unrated", "smart", "fast"}, // 3 cards; then 1 card and 2 proofs each, the newer proof first
	} {
		if got := ids(Models(in, sort)); !slices.Equal(got, want) {
			t.Errorf("%s: %v, want %v", sort, got, want)
		}
	}
}

func TestModelFacts(t *testing.T) {
	ms := Models(fleetInputs(), "smartest")
	smart := ms[0]
	if smart.Name != "Smart 70B" || !smart.Reasoning || smart.GoodFor != "Hard problems" || smart.Intelligence == nil ||
		smart.Intelligence.Index != 40 || smart.Adoption.Downloads30d != 1234 {
		t.Fatalf("smart = %+v", smart)
	}
	if smart.Best == nil || smart.Best.Source != "lab" || smart.Best.DecodeTPS != 25 || smart.Best.Host != "vicuna" {
		t.Fatalf("smart best = %+v (the newest proof counts)", smart.Best)
	}
	unrated := ms[2]
	if unrated.Intelligence != nil || unrated.Name != "unrated" || unrated.Adoption.Cards != 3 ||
		unrated.Adoption.Proofs != 3 || unrated.Adoption.Latest != "2026-11-20" {
		t.Fatalf("unrated = %+v", unrated)
	}
	if !slices.Equal(unrated.Hosts, []string{"alpaca", "vicuna"}) {
		t.Fatalf("hosts = %v", unrated.Hosts)
	}
}

func TestRecipesOfAModel(t *testing.T) {
	var fast Model
	for _, m := range Models(fleetInputs(), "smartest") {
		if m.ID == "fast" {
			fast = m
		}
	}
	got := make([]string, len(fast.Recipes))
	for i, r := range fast.Recipes {
		got[i] = r.Name
	}
	// Runnable before not runnable, then by speed: measured 210, the Draft without a speed, then the 2-card one.
	if want := []string{"fast.vllm.64k", "fast.vllm.64k.d", "fast.vllm.64k.2x"}; !slices.Equal(got, want) {
		t.Fatalf("order %v, want %v", got, want)
	}
	m := fast.Recipes[0]
	if m.Speed == nil || m.Speed.Source != "measured" || m.Speed.DecodeTPS != 210 || m.Speed.Runs != 12 ||
		m.Speed.At != "2026-12-01" || m.VRAM.PeakGiB != 30 || m.VRAM.CardGiB != 32 || m.State != "ready" ||
		m.Alias != "f" || m.Status != "proven" || !m.Runnable || !m.Local || m.Host != "alpaca" || m.Ctx != 65536 {
		t.Fatalf("measured recipe = %+v (speed %+v)", m, m.Speed)
	}
	if d := fast.Recipes[1]; d.Status != "draft" || d.Speed != nil || d.Source != "cookbook" {
		t.Fatalf("draft = %+v", d)
	}
	two := fast.Recipes[2]
	if two.Needs != 2 || two.Runnable || two.Speed == nil || two.Speed.DecodeTPS != 400 {
		t.Fatalf("2-card recipe = %+v", two)
	}
	if fast.Best == nil || fast.Best.DecodeTPS != 210 || fast.Best.Recipe != big+"/fast.vllm.64k" {
		t.Fatalf("best = %+v: a recipe the Host cannot run must not count", fast.Best)
	}
	if two.Launch == nil || two.Launch.ID != "l-fast2" {
		t.Fatalf("a frozen recipe carries its launch: %+v", two.Launch)
	}
}

func TestReportedIsNotProven(t *testing.T) {
	for _, m := range Models(fleetInputs(), "smartest") {
		for _, r := range m.Recipes {
			if r.ID == small+"/unrated.vllm.32k" && (r.Status != "reported" || r.Speed.Source != "lab" || r.Local) {
				t.Fatalf("reported recipe = %+v", r)
			}
		}
	}
}

func TestOnlyFleetCards(t *testing.T) {
	for _, m := range Models(fleetInputs(), "smartest") {
		if m.ID == "away" {
			t.Fatal("a model with no recipe on the Fleet's cards is listed")
		}
		for _, r := range m.Recipes {
			if r.Card == other {
				t.Fatalf("recipe on a card of no Host: %s", r.ID)
			}
		}
	}
}

func recipeByID(ms []Model, host, id string) Recipe {
	for _, m := range ms {
		for _, r := range m.Recipes {
			if r.Host == host && r.ID == id {
				return r
			}
		}
	}
	return Recipe{}
}

// A Host that judges its room takes the recipes it cannot start (RAM, disk, not installed), and the ones it does not
// have, out of the runnable ones; models nobody can run sort last. The Host's verdict stands even for a recipe it
// measured: it lets those past RAM and disk itself (fit.Rooms), not past a missing install.
func TestRoom(t *testing.T) {
	in := fleetInputs()
	in.Room = map[string]map[string]string{
		"alpaca": {
			big + "/fast.vllm.64k":    "not installed on alpaca: run vesta install fast.vllm.64k", // measured there
			big + "/fast.vllm.64k.2x": "",
			big + "/fast.vllm.64k.d":  "",
			big + "/unrated.vllm.32k": "needs 64 GiB RAM; alpaca has 31 GiB",
		},
		"vicuna": {small + "/smart.vllm.128k": "needs 128 GiB RAM; vicuna has 94 GiB"}, // no unrated.vllm.32k
	}
	ms := Models(in, "smartest")
	if got := ids(ms); !slices.Equal(got, []string{"fast", "smart", "unrated"}) {
		t.Fatalf("smartest = %v: the models nobody can run go last", got)
	}
	if r := recipeByID(ms, "alpaca", big+"/fast.vllm.64k"); r.Runnable || !strings.HasPrefix(r.Short, "not installed") {
		t.Fatalf("measured but not installed = %+v: the Host's verdict stands", r)
	}
	if r := recipeByID(ms, "alpaca", big+"/unrated.vllm.32k"); r.Runnable || r.Short != "needs 64 GiB RAM; alpaca has 31 GiB" {
		t.Fatalf("short of RAM = %+v", r)
	}
	if r := recipeByID(ms, "vicuna", small+"/unrated.vllm.32k"); r.Runnable || r.Short != "vicuna does not have this recipe" {
		t.Fatalf("not on the peer = %+v", r)
	}
	if ms[1].Best != nil {
		t.Fatalf("smart best = %+v: a recipe without room must not count", ms[1].Best)
	}
	// Without room from a Host (an older vesta), nothing changes.
	if r := recipeByID(Models(fleetInputs(), "smartest"), "vicuna", small+"/smart.vllm.128k"); !r.Runnable || r.Short != "" {
		t.Fatalf("no room sent = %+v", r)
	}
}

// A model's quant is the best its runnable recipes run, unless one of them has an unknown quant (it may run the full
// model). A quantized recipe of unknown bits (EXL3) does not hide it.
func TestModelQuant(t *testing.T) {
	gguf := func(id, file string) cookbook.Launch {
		l := launch(id, 131072, 1)
		l.Weights = []cookbook.Weights{{Repo: "org/m-GGUF", At: "/models", Files: []string{file}}}
		return l
	}
	cat := &cookbook.Catalog{
		Cards: map[string]cookbook.Card{small: {ID: small, VRAMGB: 24}},
		Launches: map[string]cookbook.Launch{
			"q2": gguf("q2", "m-Q2_0.gguf"), "iq3": gguf("iq3", "m-IQ3_S.gguf"), "q4": gguf("q4", "m-Q4_K_M.gguf"),
			"plain": launch("plain", 131072, 1),
			"exl3": func() cookbook.Launch {
				l := launch("exl3", 131072, 1)
				l.Weights = []cookbook.Weights{{Repo: "turboderp/m-exl3", At: "/models/m"}}
				return l
			}(),
		},
		Recipes: []cookbook.Recipe{
			{ID: small + "/m.q2", Model: "m", Engine: "q2@a", Card: small, Source: "registry"},
			{ID: small + "/m.iq3", Model: "m", Engine: "iq3@a", Card: small, Source: "registry"},
			{ID: small + "/m.q4", Model: "m", Engine: "q4@a", Card: small, Source: "registry"},
			{ID: small + "/n.q2", Model: "n", Engine: "q2@a", Card: small, Source: "registry"},
			{ID: small + "/n.plain", Model: "n", Engine: "plain@a", Card: small, Source: "registry"},
			{ID: small + "/o.q2", Model: "o", Engine: "q2@a", Card: small, Source: "registry"},
			{ID: small + "/o.exl3", Model: "o", Engine: "exl3@a", Card: small, Source: "registry"},
		},
	}
	in := Inputs{Catalog: cat, Hosts: []Host{{Name: "vicuna", Cards: []string{small}, Local: true, Status: "ok"}},
		Room: map[string]map[string]string{"vicuna": {small + "/m.q2": "", small + "/m.iq3": "",
			small + "/m.q4": "needs 75 GiB RAM; vicuna has 64 GiB", small + "/n.q2": "", small + "/n.plain": "",
			small + "/o.q2": "", small + "/o.exl3": ""}}}
	ms := Models(in, "smartest")
	quant := map[string]*Quant{}
	for _, m := range ms {
		quant[m.ID] = m.Quant
	}
	if q := quant["m"]; q == nil || q.Label != "IQ3_S" || q.Bits != 3 {
		t.Fatalf("m quant = %+v: the best runnable is IQ3_S (Q4_K_M lacks RAM)", q)
	}
	if quant["n"] != nil {
		t.Fatalf("n quant = %+v: one runnable recipe's quant is unknown", quant["n"])
	}
	if q := quant["o"]; q == nil || q.Label != "Q2_0" {
		t.Fatalf("o quant = %+v: EXL3 of unknown bits leaves Q2_0 the known best", q)
	}
	if r := recipeByID(ms, "vicuna", small+"/m.q4"); r.Quant == nil || r.Quant.Label != "Q4_K_M" {
		t.Fatalf("recipe quant = %+v", r.Quant)
	}
}

// A recipe lists every alias that names it, and says whether its Host has it installed only when the Host said.
func TestRecipeAliasesAndInstalled(t *testing.T) {
	cat := fleetCatalog()
	id := big + "/fast.vllm.64k"
	cat.Aliases = map[string]string{"zippy": id, "fast": id, "other": big + "/unrated.vllm.32k"}
	in := Inputs{Catalog: cat, Hosts: []Host{{Name: "m", Cards: []string{big}, Local: true, Status: "ok"}},
		Installed: map[string]map[string]bool{"m": {id: true, big + "/unrated.vllm.32k": false}}}
	got := map[string]Recipe{}
	for _, m := range Models(in, "smartest") {
		for _, r := range m.Recipes {
			got[r.ID] = r
		}
	}
	r := got[id]
	if r.Alias != "fast" || !slices.Equal(r.Aliases, []string{"fast", "zippy"}) {
		t.Fatalf("alias %q aliases %v, want fast and [fast zippy]", r.Alias, r.Aliases)
	}
	if r.Installed == nil || !*r.Installed {
		t.Fatalf("installed = %v, want true", r.Installed)
	}
	if u := got[big+"/unrated.vllm.32k"]; u.Installed == nil || *u.Installed {
		t.Fatalf("installed = %v, want false", u.Installed)
	}
	if d := got[big+"/fast.vllm.64k.2x"]; d.Installed != nil {
		t.Fatalf("a recipe the Host said nothing of has installed = %v, want nil", *d.Installed)
	}
}
