//go:build uidev

package main

import (
	"context"
	"io"
	"path/filepath"
	"strconv"
	"time"

	"github.com/vestahq/vesta/internal/clients"
	"github.com/vestahq/vesta/internal/config"
	"github.com/vestahq/vesta/internal/control"
	"github.com/vestahq/vesta/internal/cookbook"
	"github.com/vestahq/vesta/internal/fit"
	"github.com/vestahq/vesta/internal/preflight"
	"github.com/vestahq/vesta/internal/starter"
	"github.com/vestahq/vesta/internal/telemetry"
)

// firstRun reports whether a fixture is a Host's first run: no history, and the Get started card on Telemetry.
func firstRun(fixture string) bool { return fixture == fixtureEmpty || fixture == fixtureNoGPU }

// starterModel is the one recipe of the empty fixture: a Nix launch this Host never installed, the model the Get
// started card suggests. Installing it runs fakeNix; starting it runs the fake engine, whose requests the live loop
// records.
var starterModel = fakeModel{alias: "starter", model: "starter-4b", stem: "starter-4b.fake.32k", off: 3, ready: "2s", vram: 4 * gib, ctx: 32768}

var starterMeta = map[string]any{"name": "Starter 4B", "good_for": "A small first model",
	"aa": map[string]any{"index": 18.3, "name": "Starter 4B", "at": "2026-10-05"}}

func (m fakeModel) startPin() string {
	return "/nix/store/00000000000000000000000000000000-fake-engine"
}

// writeStarter adds the starter recipe and its launch to the files of the empty fixture's Cookbook.
func writeStarter(files map[string]any, exe string, portBase int) {
	m := starterModel
	port := portBase + m.off
	files[filepath.Join("launches", m.launchID()+".json")] = map[string]any{
		"id": m.launchID(), "kind": "host", "engine": "fake", "port": port, "ctx": m.ctx,
		"command": []string{exe, "engine", "--name", m.model, "--port", strconv.Itoa(port), "--ready-after", m.ready},
		"install": "nix:" + m.startPin(),
		"nix":     map[string]any{"package": "fake-engine"},
	}
	files[filepath.Join("recipes", cardID, m.stem+".json")] = map[string]any{
		"model": m.model, "weights": fakeWeights, "engine": m.launchID() + "@dev", "set": map[string]any{}, "card": cardID,
		"proof": []map[string]any{{"at": "2026-11-20", "tps": 74.0, "prefill": 880.0}},
	}
}

// fakeNix is the Nix of the dev server: it "builds" the pinned package in a few seconds and answers with its path.
type fakeNix struct{}

func (fakeNix) Available(context.Context) error { return nil }

func (fakeNix) Build(ctx context.Context, flake, pkg, outLink string, log io.Writer) (string, error) {
	io.WriteString(log, "building "+flake+"#"+pkg+"\n")
	select {
	case <-time.After(3 * time.Second):
	case <-ctx.Done():
		return "", ctx.Err()
	}
	return starterModel.startPin(), nil
}

func (fakeNix) Eval(context.Context, string, string) (string, error) {
	return starterModel.startPin(), nil
}

// fakeNixMachine is the machine of the dev server: fit.Real, with the starter's engine in the Nix store.
type fakeNixMachine struct{ fit.Machine }

func (m fakeNixMachine) HasStorePath(path string) bool {
	return path == starterModel.startPin() || m.Machine.HasStorePath(path)
}

// startFake is control.StartFunc for the dev server: the findings and the suggestion of a first run, made up, with
// what changes by itself (whether the starter is installed, which Clients exist) read from the fixture's own state.
func startFake(h config.Host, cat *cookbook.Live, m fit.Machine, st *telemetry.Store, keys *clients.Keys, fixture string) control.StartFunc {
	return func(context.Context) (control.StartReply, error) {
		var reply control.StartReply
		switch fixture {
		case fixtureNoGPU:
			reply.Doctor = control.StartDoctor{Passed: 6, Blocking: []preflight.Finding{{Level: preflight.Error, Check: "gpu",
				Message: "no GPU can be read here (nvidia-smi is not installed), so vesta up and vesta fit cannot judge the card's memory",
				Fix:     "install the NVIDIA driver (nvidia-smi must work), or name the card of this machine in host.json"}}}
			reply.Suggest = control.StartSuggest{Why: "this Host has no card"}
		default:
			reply.Doctor = control.StartDoctor{OK: true, Passed: 9, ToFix: []preflight.Finding{{Level: preflight.Warn, Check: "PATH",
				Message: "~/.local/bin is not on PATH, so typing `vesta` in a shell does not find it",
				Fix:     "add it to PATH in your shell's profile"}}}
			installed := false
			if r, err := cat.Current().Resolve(starterModel.recipeID(), h.Cards); err == nil {
				if v, err := fit.Of(h, m, cat.Current(), st, r); err == nil {
					installed = v.Installed() == nil
				}
			}
			pick := starter.Pick{Candidate: starter.Candidate{Recipe: starterModel.recipeID(), Model: starterModel.model, Card: cardID,
				Download: 3 * gib, Installable: true}, TPS: 74, Installed: installed}
			if installed {
				pick.Download = 0
				reply.Alias = starterModel.alias
				reply.Curl = `curl http://127.0.0.1:7700/v1/chat/completions -H "Authorization: Bearer $(cat ~/.config/vesta/keys/other.key)" -H "Content-Type: application/json" -d '{"model":"starter","messages":[{"role":"user","content":"Say hello in five words."}]}'`
			}
			reply.Suggest = control.StartSuggest{Card: cardID, Pick: &pick}
		}
		have := map[string]bool{}
		for _, c := range keys.List() {
			have[c.Harness] = true
		}
		for _, t := range []struct {
			name  string
			found bool
		}{{"omp", true}, {"claude-code", true}, {"opencode", false}, {"pi", false}, {"codex", false}, {"hermes", false}, {"other", true}} {
			reply.Tools = append(reply.Tools, control.StartTool{Harness: t.name, Found: t.found, Connected: have[t.name], Command: "vesta connect " + t.name})
		}
		return reply, nil
	}
}
