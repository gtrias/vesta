// Package pages writes the public hardware pages of getvesta.app: one static page per GPU (/gpu/CARD/) and per model
// (/models/MODEL/), with what the Registry's lab measured for each recipe and a label that says where each figure comes
// from. Only recipes with a proof are published; the proof's machine, log and request data never are (spec:
// docs/superpowers/specs/2026-12-15-hardware-pages-design.md).
package pages

import (
	"fmt"
	"html"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"github.com/vestahq/vesta/internal/cookbook"
)

// Evidence says where a recipe's figures come from.
type Evidence string

const (
	Tested   Evidence = "Tested on this card"
	Reported Evidence = "Reported by its author"
	Earlier  Evidence = "Earlier check"
	None     Evidence = "—"
)

// Row is one published recipe.
type Row struct {
	Recipe   cookbook.Recipe
	Card     cookbook.Card
	Engine   string
	Format   string
	Ctx      int
	Evidence Evidence
	Decode   float64 // tok/s, 0 when not measured
	Prefill  float64
	Command  string
	Date     string
}

// Rows returns the publishable recipes of the cards in gpus, in a stable order. A recipe is publishable when it is not a
// draft and has a proof that is not withdrawn; a proof with no date is the Registry's earlier check and carries no
// figures.
func Rows(c *cookbook.Catalog, gpus []string) []Row {
	want := map[string]bool{}
	for _, g := range gpus {
		want[g] = true
	}
	var rows []Row
	for _, r := range c.Recipes {
		if r.Draft || !want[r.Card] {
			continue
		}
		p, ev, ok := best(r.Proof)
		if !ok {
			continue
		}
		row := Row{Recipe: r, Card: c.Cards[r.Card], Evidence: ev, Format: format(r.Weights)}
		if ev != Earlier {
			row.Decode, row.Prefill, row.Date = p.TPS, p.Prefill, p.At
		}
		row.Ctx = ctxOf(r)
		if l, err := c.Launch(r); err == nil {
			row.Engine = l.Engine
			if row.Ctx == 0 {
				row.Ctx = l.Ctx
			}
		}
		row.Command = "vesta up " + r.ID
		if row.Engine == "" {
			row.Engine = strings.SplitN(r.Engine, "@", 2)[0]
		}
		rows = append(rows, row)
	}
	sort.Slice(rows, func(i, j int) bool {
		a, b := rows[i], rows[j]
		if a.Recipe.Model != b.Recipe.Model {
			return a.Recipe.Model < b.Recipe.Model
		}
		return a.Recipe.ID < b.Recipe.ID
	})
	return rows
}

// best picks the proof that gives the recipe its label: a lab run on the card over a reported one over an earlier check.
func best(ps []cookbook.Proof) (cookbook.Proof, Evidence, bool) {
	var out cookbook.Proof
	rank, found := 0, false
	for _, p := range ps {
		if p.Withdrawn {
			continue
		}
		r := 1
		switch {
		case p.Reported:
			r = 2
		case p.At != "":
			r = 3
		}
		if r > rank || (r == rank && p.At > out.At) {
			out, rank, found = p, r, true
		}
	}
	if !found {
		return out, None, false
	}
	switch rank {
	case 3:
		return out, Tested, true
	case 2:
		return out, Reported, true
	}
	return out, Earlier, true
}

var ctxRE = regexp.MustCompile(`\.(\d+)([km])$`)

// ctxOf reads the context from the recipe's settings, else from the id's suffix ("…256k").
func ctxOf(r cookbook.Recipe) int {
	if v, ok := r.Set["ctx"]; ok {
		if n, err := strconv.Atoi(fmt.Sprint(v)); err == nil {
			return n
		}
	}
	if m := ctxRE.FindStringSubmatch(r.ID); m != nil {
		n, _ := strconv.Atoi(m[1])
		if m[2] == "m" {
			return n << 20
		}
		return n << 10
	}
	return 0
}

var formats = []string{"nvfp4", "mxfp4", "fp8", "awq", "gptq", "exl3", "gguf", "int4", "int8", "bf16"}

// format names the weights' quantization from the repo name, "" when it does not say.
func format(w string) string {
	l := strings.ToLower(w)
	for _, f := range formats {
		if strings.Contains(l, f) {
			return strings.ToUpper(f)
		}
	}
	return ""
}

func ctxText(n int) string {
	switch {
	case n == 0:
		return "—"
	case n%(1<<20) == 0:
		return fmt.Sprintf("%dM", n>>20)
	}
	return fmt.Sprintf("%dk", n>>10)
}

func num(v float64) string {
	if v <= 0 {
		return "—"
	}
	if v >= 100 {
		return strconv.FormatFloat(v, 'f', 0, 64)
	}
	return strconv.FormatFloat(v, 'f', 1, 64)
}

// Write writes the index pages and one page per GPU and per model of rows under out.
func Write(c *cookbook.Catalog, rows []Row, out string) error {
	cards := map[string][]Row{}
	models := map[string][]Row{}
	for _, r := range rows {
		cards[r.Recipe.Card] = append(cards[r.Recipe.Card], r)
		models[r.Recipe.Model] = append(models[r.Recipe.Model], r)
	}
	put := func(rel, title, body string) error {
		p := filepath.Join(out, rel, "index.html")
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			return err
		}
		return os.WriteFile(p, []byte(page(title, rel, body)), 0o644)
	}
	var list strings.Builder
	for _, id := range keys(cards) {
		rs := cards[id]
		name := rs[0].Card.Name
		if err := put("gpu/"+id, name+" · Vesta", gpuBody(rs)); err != nil {
			return err
		}
		fmt.Fprintf(&list, `<li><a href="/gpu/%s/">%s</a> <span>%d GB · %d recipes</span></li>`, esc(id), esc(name), rs[0].Card.VRAMGB, len(rs))
	}
	if err := put("gpu", "GPUs · Vesta", "<h1>GPUs</h1><p class=lead>Each card with the models and engines Vesta's lab has run on it.</p><ul class=idx>"+list.String()+"</ul>"); err != nil {
		return err
	}
	list.Reset()
	for _, id := range keys(models) {
		name, about := id, ""
		if m, ok := c.Models[id]; ok {
			if s, ok := m["name"].(string); ok {
				name = s
			}
			about, _ = m["about"].(string)
		}
		if err := put("models/"+id, name+" · Vesta", modelBody(name, about, models[id])); err != nil {
			return err
		}
		fmt.Fprintf(&list, `<li><a href="/models/%s/">%s</a> <span>%d recipes</span></li>`, esc(id), esc(name), len(models[id]))
	}
	return put("models", "Models · Vesta", "<h1>Models</h1><p class=lead>Each model with the cards and engines it has been run on.</p><ul class=idx>"+list.String()+"</ul>")
}

func keys(m map[string][]Row) []string {
	var ks []string
	for k := range m {
		ks = append(ks, k)
	}
	sort.Strings(ks)
	return ks
}

func esc(s string) string { return html.EscapeString(s) }

func gpuBody(rs []Row) string {
	c := rs[0].Card
	var b strings.Builder
	fmt.Fprintf(&b, "<p class=crumb><a href=\"/gpu/\">GPUs</a></p><h1>%s</h1><p class=lead>%d GB of memory. Every figure carries the label of where it comes from.</p>", esc(c.Name), c.VRAMGB)
	b.WriteString(table(rs, func(r Row) string {
		name := r.Recipe.Model
		return `<a href="/models/` + esc(r.Recipe.Model) + `/">` + esc(name) + `</a>`
	}, "Model"))
	b.WriteString(legend)
	return b.String()
}

func modelBody(name, about string, rs []Row) string {
	var b strings.Builder
	fmt.Fprintf(&b, "<p class=crumb><a href=\"/models/\">Models</a></p><h1>%s</h1>", esc(name))
	if about != "" {
		fmt.Fprintf(&b, "<p class=lead>%s</p>", esc(about))
	}
	b.WriteString(table(rs, func(r Row) string {
		return `<a href="/gpu/` + esc(r.Recipe.Card) + `/">` + esc(r.Card.Name) + `</a>`
	}, "GPU"))
	b.WriteString(legend)
	return b.String()
}

const legend = `<p class=note>“Tested on this card”: run by the Registry's lab on this GPU, all its gates passed. “Reported by its author”: published by the recipe's author, not run by the lab. “Earlier check”: passed before figures were recorded. “—”: not measured. Decode and prefill are tokens per second.</p>`

func table(rs []Row, first func(Row) string, head string) string {
	var b strings.Builder
	fmt.Fprintf(&b, "<div class=scroll><table><thead><tr><th>%s</th><th>Engine</th><th>Format</th><th>Decode</th><th>Prefill</th><th>Context</th><th>Evidence</th></tr></thead><tbody>", head)
	for _, r := range rs {
		fmt.Fprintf(&b, "<tr><td>%s</td><td>%s</td><td>%s</td><td class=n>%s</td><td class=n>%s</td><td class=n>%s</td><td><span class=\"ev %s\">%s</span></td></tr>",
			first(r), esc(r.Engine), esc(orDash(r.Format)), num(r.Decode), num(r.Prefill), ctxText(r.Ctx), evClass(r.Evidence), esc(string(r.Evidence)))
		if r.Command != "" {
			fmt.Fprintf(&b, "<tr class=cmd><td colspan=7><details><summary>Command</summary><pre>%s</pre></details></td></tr>", esc(r.Command))
		}
	}
	b.WriteString("</tbody></table></div>")
	return b.String()
}

func evClass(e Evidence) string {
	switch e {
	case Tested:
		return "t"
	case Reported:
		return "r"
	}
	return "e"
}

func orDash(s string) string {
	if s == "" {
		return "—"
	}
	return s
}

func page(title, rel, body string) string {
	return `<!doctype html><html lang="en"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width, initial-scale=1">
<title>` + esc(title) + `</title><link rel="canonical" href="https://getvesta.app/` + esc(rel) + `/">
<link rel="icon" href="/assets/brand/favicon.svg" type="image/svg+xml">
<link href="https://fonts.googleapis.com/css2?family=Zilla+Slab:wght@500;600;700&family=Big+Shoulders+Display:wght@700;800&family=DM+Sans:wght@400;500;600;700&display=swap" rel="stylesheet">
<style>` + css + `</style></head><body>
<header class=nav><div class=wrap><a class=brand href="/">Vesta</a><nav><a href="/gpu/">GPUs</a><a href="/models/">Models</a><a href="/docs/">Docs</a></nav></div></header>
<main class=wrap>` + body + `</main></body></html>
`
}

const css = `:root{--ink:#071d46;--orange:#fd5b08;--ivory:#f6f0df;--line:#c8c0aa;--white:#fffdf6;--display:'Zilla Slab',Georgia,serif;--label:'Big Shoulders Display','Arial Narrow',sans-serif;--body:'DM Sans',system-ui,sans-serif;--mono:ui-monospace,Menlo,Consolas,monospace}
*{box-sizing:border-box}body{margin:0;background:var(--ivory);color:var(--ink);font-family:var(--body)}a{color:inherit;text-underline-offset:4px}
.wrap{width:min(100% - 48px,1200px);margin:auto}.nav{background:var(--orange)}.nav .wrap{display:flex;justify-content:space-between;align-items:center;padding:16px 0}
.brand{font:700 24px var(--display);text-decoration:none}.nav nav{display:flex;gap:24px;font-weight:600}
h1{font:700 clamp(36px,5vw,64px)/1.1 var(--display);margin:24px 0 12px}.lead{font-size:19px;line-height:1.5;max-width:70ch}.crumb{font:800 14px var(--label);letter-spacing:.06em;text-transform:uppercase;margin:32px 0 0}
.idx{list-style:none;padding:0}.idx li{padding:14px 0;border-bottom:1px solid var(--line);font:600 22px var(--display)}.idx span{font:400 15px var(--body);margin-left:12px}
.scroll{overflow-x:auto;margin:24px 0}table{border-collapse:collapse;width:100%;background:var(--white);border:1px solid var(--line)}
th,td{padding:10px 14px;text-align:left;border-bottom:1px solid var(--line);font-size:15px}th{font:800 13px var(--label);letter-spacing:.06em;text-transform:uppercase}td.n{font-variant-numeric:tabular-nums;text-align:right}
.ev{font-weight:600;font-size:13px;padding:2px 8px;border-radius:4px;border:1px solid var(--ink);white-space:nowrap}.ev.t{background:var(--ink);color:var(--ivory)}.ev.r{border-color:var(--orange)}.ev.e{border-style:dashed}
tr.cmd td{background:var(--ivory)}summary{cursor:pointer;font-weight:600}pre{margin:8px 0 0;padding:12px;background:#04142f;color:var(--ivory);font:13px/1.6 var(--mono);overflow-x:auto;white-space:pre-wrap;word-break:break-all;border-radius:6px}
.note{font-size:14px;line-height:1.5;max-width:80ch;margin:0 0 48px}`
