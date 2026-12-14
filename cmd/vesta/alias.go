package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"text/tabwriter"

	"github.com/vestahq/vesta/internal/atomicfile"
	"github.com/vestahq/vesta/internal/config"
	"github.com/vestahq/vesta/internal/cookbook"
)

func init() {
	commands["alias"] = command{usage: "alias add [NAME] RECIPE\nalias rm NAME\nalias ls", json: true, run: runAlias}
}

func runAlias(args []string, out io.Writer) error {
	switch {
	case len(args) >= 2 && len(args) <= 3 && args[0] == "add":
		name, recipe := "", args[len(args)-1]
		if len(args) == 3 {
			if name = args[1]; name == "" {
				return usageWhy("alias", "add", "NAME is empty")
			}
		}
		return aliasAdd(out, name, recipe)
	case len(args) == 2 && args[0] == "rm":
		return aliasRm(out, args[1])
	case len(args) == 1 && args[0] == "ls":
		return aliasLs(out)
	}
	sub := ""
	if len(args) > 0 {
		sub = args[0]
	}
	return usageErr("alias", sub)
}

// aliasNameRE is what an alias may be called: it is a model name in a request URL and in every Harness's config.
var aliasNameRE = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]*$`)

// aliasResult is what `alias add` and `alias rm` did, for --json: the alias, its recipe (empty after rm), whether it is
// now the default, the files written under the Cookbook, and whether they were committed. Note says what a person
// should know that is not a failure.
type aliasResult struct {
	Alias     string   `json:"alias"`
	Recipe    string   `json:"recipe,omitempty"`
	Default   bool     `json:"default"`
	Changed   bool     `json:"changed"`
	Files     []string `json:"files,omitempty"`
	Committed bool     `json:"committed"`
	Note      string   `json:"note,omitempty"`
}

// aliasAdd makes name mean recipe in the Cookbook's vesta/aliases.json. recipe is a recipe id or any name Resolve
// takes on this Host's cards; name defaults to the recipe's model when that is free. The first alias becomes the
// default (vesta/default.json). A recipe that could not be offered (no launch, unknown dialect) is refused before
// anything is written, so the Cookbook keeps passing `vesta cookbook check`.
func aliasAdd(out io.Writer, name, recipe string) error {
	h, cook, cat, err := mergedCatalog()
	if err != nil {
		return err
	}
	if h.Cookbook == "" {
		return errors.New("alias add: host.json names no Cookbook: run vesta cookbook init DIR")
	}
	r, err := aliasRecipe(cat, h, recipe)
	if err != nil {
		return fmt.Errorf("alias add: %w", err)
	}
	if _, err := cat.Offer(r.ID, []string{r.Card}); err != nil {
		return fmt.Errorf("alias add: %w", err)
	}
	if name == "" {
		name = r.Model
		if cur, taken := cook.Aliases[name]; taken && cur != r.ID {
			return fmt.Errorf("alias add: %s already means %s: give this one a name, vesta alias add NAME %s", name, cur, r.ID)
		}
	}
	switch {
	case !aliasNameRE.MatchString(name):
		return fmt.Errorf("alias add: %q is not a usable alias: letters, digits, dots, dashes and underscores, starting with a letter or digit", name)
	}
	if _, isPool := cook.Pools[name]; isPool {
		return fmt.Errorf("alias add: %s is a Pool's name", name)
	}
	if cur, taken := cook.Aliases[name]; taken && cur != r.ID {
		return fmt.Errorf("alias add: %s already means %s: vesta alias rm %s first", name, cur, name)
	}
	res := aliasResult{Alias: name, Recipe: r.ID, Default: cook.Default == name}
	aliases := maps.Clone(cook.Aliases)
	if aliases == nil {
		aliases = map[string]string{}
	}
	var files []fileWrite
	if cook.Aliases[name] != r.ID {
		aliases[name] = r.ID
		files = append(files, fileWrite{"vesta/aliases.json", encodeJSON(aliases)})
	}
	if len(cook.Aliases) == 0 && cook.Default == "" {
		files = append(files, fileWrite{"vesta/default.json", encodeJSON(map[string]string{"alias": name})})
		res.Default = true
	}
	if !slices.Contains(h.Cards, r.Card) {
		res.Note = fmt.Sprintf("%s targets card %s, which this Host does not have; Hosts with it serve it", r.ID, r.Card)
	}
	if err := writeCookbookFiles(h.Cookbook, "Alias "+name+" for "+r.ID, files, &res); err != nil {
		return err
	}
	if jsonOut {
		return printJSON(out, res)
	}
	switch {
	case !res.Changed:
		fmt.Fprintf(out, "%s already means %s\n", name, r.ID)
	default:
		fmt.Fprintf(out, "%s means %s\n", name, r.ID)
		if res.Default && cook.Default == "" {
			fmt.Fprintf(out, "%s is the default alias (vesta/default.json)\n", name)
		}
	}
	printAliasNotes(out, res)
	return nil
}

// aliasRecipe finds the recipe named by arg: its id on any card, else a name that resolves on the Host's cards.
func aliasRecipe(cat *cookbook.Catalog, h config.Host, arg string) (cookbook.Recipe, error) {
	for _, r := range cat.Recipes {
		if r.ID == arg {
			return r, nil
		}
	}
	return cat.Resolve(arg, h.Cards)
}

// aliasRm removes the alias name. When it is the default, default.json is emptied; an alias a Pool lists is refused,
// because the Cookbook would then fail its check.
func aliasRm(out io.Writer, name string) error {
	h, cook, _, err := mergedCatalog()
	if err != nil {
		return err
	}
	recipe, ok := cook.Aliases[name]
	if !ok {
		return fmt.Errorf("alias rm: no alias %q: vesta alias ls lists them", name)
	}
	for _, pool := range slices.Sorted(maps.Keys(cook.Pools)) {
		if slices.Contains(cook.Pools[pool].Aliases(), name) {
			return fmt.Errorf("alias rm: Pool %s lists %s: take it out of vesta/pools.json first", pool, name)
		}
	}
	aliases := maps.Clone(cook.Aliases)
	delete(aliases, name)
	files := []fileWrite{{"vesta/aliases.json", encodeJSON(aliases)}}
	res := aliasResult{Alias: name}
	if cook.Default == name {
		files = append(files, fileWrite{"vesta/default.json", encodeJSON(map[string]string{})})
		res.Note = "it was the default alias; vesta/default.json is now empty"
	}
	if err := writeCookbookFiles(h.Cookbook, "Remove alias "+name, files, &res); err != nil {
		return err
	}
	if jsonOut {
		return printJSON(out, res)
	}
	fmt.Fprintf(out, "removed %s (it meant %s)\n", name, recipe)
	printAliasNotes(out, res)
	return nil
}

// aliasRow is one line of `alias ls`.
type aliasRow struct {
	Alias   string `json:"alias"`
	Recipe  string `json:"recipe"`
	Default bool   `json:"default"`
	Card    string `json:"card,omitempty"`
	Model   string `json:"model,omitempty"`
}

// aliasLs lists the Cookbook's aliases, sorted, with the model and card of the recipe each means; the recipe of an alias
// the catalog does not know has neither.
func aliasLs(out io.Writer) error {
	_, cook, cat, err := mergedCatalog()
	if err != nil {
		return err
	}
	rows := []aliasRow{}
	for _, name := range slices.Sorted(maps.Keys(cook.Aliases)) {
		row := aliasRow{Alias: name, Recipe: cook.Aliases[name], Default: name == cook.Default}
		if i := slices.IndexFunc(cat.Recipes, func(r cookbook.Recipe) bool { return r.ID == row.Recipe }); i >= 0 {
			row.Card, row.Model = cat.Recipes[i].Card, cat.Recipes[i].Model
		}
		rows = append(rows, row)
	}
	if jsonOut {
		return printJSON(out, rows)
	}
	if len(rows) == 0 {
		fmt.Fprintln(out, "no aliases: vesta alias add NAME RECIPE (vesta models lists the recipes)")
		return nil
	}
	tw := tabwriter.NewWriter(out, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, "ALIAS\tRECIPE\tDEFAULT")
	for _, r := range rows {
		def := ""
		if r.Default {
			def = "default"
		}
		fmt.Fprintf(tw, "%s\t%s\t%s\n", r.Alias, r.Recipe, def)
	}
	return tw.Flush()
}

func printAliasNotes(out io.Writer, res aliasResult) {
	if res.Note != "" {
		fmt.Fprintf(out, "note: %s\n", res.Note)
	}
}

// fileWrite is a file under the Cookbook: its slash path and what it holds.
type fileWrite struct {
	rel  string
	data []byte
}

// encodeJSON is v as the Cookbook writes its Vesta files: indented by two, keys sorted, ending in a newline.
func encodeJSON(v any) []byte {
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		panic(err) // a map of strings
	}
	return append(b, '\n')
}

// writeCookbookFiles writes each file of files under dir atomically and, when dir is inside a git work tree, commits
// exactly those paths with msg, so the Hosts that follow the Cookbook pick the change up (vesta serve reloads on a new
// commit). A file that already holds its bytes is not written. res gets the paths written and whether they were
// committed. It never pushes.
func writeCookbookFiles(dir, msg string, files []fileWrite, res *aliasResult) error {
	for _, f := range files {
		p := filepath.Join(dir, filepath.FromSlash(f.rel))
		if have, err := os.ReadFile(p); err == nil && string(have) == string(f.data) {
			continue
		}
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			return err
		}
		if err := atomicfile.Write(p, f.data, 0o644); err != nil {
			return err
		}
		res.Files = append(res.Files, f.rel)
	}
	res.Changed = len(res.Files) > 0
	if !res.Changed {
		return nil
	}
	if out, err := exec.Command("git", "-C", dir, "rev-parse", "--is-inside-work-tree").Output(); err != nil || strings.TrimSpace(string(out)) != "true" {
		res.Note = joinNotes(res.Note, "the Cookbook is not a git repository, so nothing is committed and a running vesta serve reads the change on its next start")
		return nil
	}
	add := append([]string{"-C", dir, "add", "--"}, res.Files...)
	if b, err := exec.Command("git", add...).CombinedOutput(); err != nil {
		return fmt.Errorf("git add: %v: %s", err, strings.TrimSpace(string(b)))
	}
	commit := append([]string{"-C", dir, "commit", "--quiet", "-m", msg, "--"}, res.Files...)
	if b, err := exec.Command("git", commit...).CombinedOutput(); err != nil {
		// The files are in place; only the commit failed. Leave them staged out: a person fixes the identity and commits.
		_ = exec.Command("git", append([]string{"-C", dir, "reset", "--quiet", "--"}, res.Files...)...).Run()
		res.Note = joinNotes(res.Note, "git commit failed ("+strings.TrimSpace(string(b))+"): set user.name and user.email, then commit the files")
		return nil
	}
	res.Committed = true
	return nil
}

// joinNotes is a and b as one note.
func joinNotes(a, b string) string {
	if a == "" {
		return b
	}
	return a + "; " + b
}
