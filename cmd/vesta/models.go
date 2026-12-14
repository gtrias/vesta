package main

import (
	"bytes"
	"cmp"
	"flag"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"text/tabwriter"
	"unicode/utf8"

	"github.com/vestahq/vesta/internal/control"
	"github.com/vestahq/vesta/internal/discover"
)

func init() {
	commands["models"] = command{usage: "models [--here] [PATTERN]", json: true, run: runModels, flags: func(string) *flag.FlagSet {
		fs := newFlagSet("models")
		fs.Bool("here", false, "list only the recipes of this Host")
		return fs
	}}
}

// maxSuggestions is how many names a "did you mean" hint offers.
const maxSuggestions = 3

// modelRow is one recipe of the Fleet as `vesta models` lists it, and its --json form. Installed is "yes", "no" or
// "unknown" (its Host did not say); Running is the Deployment's state while it is starting or ready on this Host,
// else "".
type modelRow struct {
	Aliases   []string `json:"aliases"`
	Recipe    string   `json:"recipe"`
	Card      string   `json:"card"`
	Host      string   `json:"host"`
	Installed string   `json:"installed"`
	Running   string   `json:"running"`
	Note      string   `json:"note,omitempty"`
}

// runModels lists the recipes of the Fleet, the names `vesta up` and `vesta fit` take being the ALIASES and RECIPE
// columns. --here keeps this Host's, PATTERN keeps the rows whose alias, recipe, card or Host contains it. It takes no
// --host: every Host's daemon answers with the whole Fleet, so `vesta models vicuna` already lists one Host's rows.
func runModels(args []string, out io.Writer) error {
	here, pattern := false, ""
	for _, a := range args {
		switch {
		case a == "--here" || a == "-here":
			here = true
		case pattern == "" && !strings.HasPrefix(a, "-"):
			pattern = a
		default:
			return usageErr("models", "")
		}
	}
	var reply control.ModelsReply
	if err := call(http.MethodGet, "/models", nil, &reply); err != nil {
		return err
	}
	rows := modelRows(reply, here, pattern)
	if pattern != "" && len(rows) == 0 {
		where := ""
		if here {
			where = " on this Host"
		}
		return fmt.Errorf("no recipe matches %q%s", pattern, where)
	}
	if jsonOut {
		if rows == nil {
			rows = []modelRow{}
		}
		return printJSON(out, rows)
	}
	return printModels(out, rows)
}

// modelRows flattens reply into one row per recipe on a card of a Host: Host order of the reply (this Host first),
// then the aliased recipes, then by recipe name. here keeps the local Host's, pattern the rows containing it.
func modelRows(reply control.ModelsReply, here bool, pattern string) []modelRow {
	hostStatus := map[string]string{}
	order := map[string]int{}
	for i, h := range reply.Hosts {
		hostStatus[h.Name] = h.Status
		order[h.Name] = i
	}
	var rows []modelRow
	for _, m := range reply.Models {
		for _, r := range m.Recipes {
			if here && !r.Local {
				continue
			}
			row := modelRow{Aliases: aliasesOf(r), Recipe: r.Name, Card: r.Card, Host: r.Host}
			row.Installed, row.Note = installedOf(hostStatus[r.Host], r)
			if r.State == "starting" || r.State == "ready" {
				row.Running = r.State
			}
			if pattern != "" && !strings.Contains(strings.Join(row.Aliases, "\x00")+"\x00"+row.Recipe+"\x00"+row.Card+"\x00"+row.Host, pattern) {
				continue
			}
			rows = append(rows, row)
		}
	}
	slices.SortStableFunc(rows, func(a, b modelRow) int {
		if c := order[a.Host] - order[b.Host]; c != 0 {
			return c
		}
		if (len(a.Aliases) == 0) != (len(b.Aliases) == 0) {
			if len(a.Aliases) > 0 {
				return -1
			}
			return 1
		}
		return strings.Compare(strings.Join(a.Aliases, ",")+"\x00"+a.Recipe, strings.Join(b.Aliases, ",")+"\x00"+b.Recipe)
	})
	return rows
}

// aliasesOf is every alias of r; a daemon that sends only `alias` has one.
func aliasesOf(r discover.Recipe) []string {
	if len(r.Aliases) == 0 && r.Alias != "" {
		return []string{r.Alias}
	}
	return append([]string{}, r.Aliases...) // never nil: --json prints [] for none
}

// installedOf says whether recipe r is installed on its Host, from the install state its Host sent: "unknown" when
// the Host did not answer, the launch does not render, or the Host sent no state (an older vesta). note is the Host's
// room verdict as it words it, with the commands it tells the user to run aimed at that Host when it is not this one.
func installedOf(hostStatus string, r discover.Recipe) (installed, note string) {
	note = r.Short
	if !r.Local {
		note = strings.Replace(note, "run vesta install ", "run vesta install --host "+r.Host+" ", 1)
	}
	switch {
	case hostStatus != "ok":
		return "unknown", "host " + hostStatus
	case r.Error != "":
		return "unknown", "launch does not render"
	case r.Installed == nil:
		return "unknown", note
	case *r.Installed:
		return "yes", note
	}
	return "no", note
}

// printModels writes the table, a row per recipe. A note goes on its own line under its row, indented to the RECIPE
// column, since no row has room for it within maxCols; the usual "not installed" note, which INSTALLED = no already
// says, is left out and explained once under the table.
func printModels(out io.Writer, rows []modelRow) error {
	var table bytes.Buffer
	tw := tabwriter.NewWriter(&table, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, "ALIASES\tRECIPE\tCARD\tHOST\tINSTALLED\tRUNNING")
	for _, r := range rows {
		installed := r.Installed
		if installed == "unknown" {
			installed = "?"
		}
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%s\n", cmp.Or(strings.Join(r.Aliases, ","), "-"), r.Recipe, r.Card, r.Host,
			installed, cmp.Or(r.Running, "-"))
	}
	if err := tw.Flush(); err != nil {
		return err
	}
	lines := strings.Split(strings.TrimRight(table.String(), "\n"), "\n")
	indent := strings.Repeat(" ", strings.Index(lines[0], "RECIPE"))
	explained := false
	for i, line := range lines {
		fmt.Fprintln(out, strings.TrimRight(line, " "))
		if i == 0 || rows[i-1].Note == "" {
			continue
		}
		if r := rows[i-1]; r.Installed == "no" && strings.HasPrefix(r.Note, "not installed on ") {
			explained = true
			continue
		}
		printWrapped(out, indent, indent+"  ", rows[i-1].Note)
	}
	if explained {
		fmt.Fprintln(out, "\nINSTALLED no: fetch it with vesta install RECIPE (vesta install --host HOST RECIPE on another Host)")
	}
	return nil
}

// notOnThisHost matches the daemon's error for a name that is a recipe, but on a card this Host does not have: it
// captures the name as the user typed it and the card.
var notOnThisHost = regexp.MustCompile(`^no recipe: "(.+)" runs on card (\S+), not on .+$`)

// withHint adds to the daemon's error for a name it does not know: "did you mean ..." for a name close to one it
// knows, and for a recipe on a card this Host lacks, the Hosts of the Fleet that have it. Any other error, and an
// unknown name when the daemon cannot say what it knows, come back as they are; the daemon's text stays as it is.
func withHint(err error, name string) error {
	if err == nil {
		return err
	}
	if m := notOnThisHost.FindStringSubmatch(err.Error()); m != nil && m[1] == name {
		var reply control.ModelsReply
		if call(http.MethodGet, "/models", nil, &reply) != nil {
			return err
		}
		hosts := hostsWith(reply, name, m[2])
		if len(hosts) == 0 {
			return err
		}
		return fmt.Errorf("%w; it runs on %s: add --host %s", err, strings.Join(hosts, ", "), hosts[0])
	}
	if err.Error() != fmt.Sprintf("no recipe %q", name) {
		return err
	}
	var reply control.ModelsReply
	if call(http.MethodGet, "/models", nil, &reply) != nil {
		return err
	}
	s := suggest(name, knownNames(reply))
	if len(s) == 0 {
		return err
	}
	return fmt.Errorf("%w; did you mean %s?", err, strings.Join(s, ", "))
}

// hostsWith lists, in the order of reply, the other Hosts that have a recipe on card that name (an alias, a recipe name
// or a recipe ID) stands for.
func hostsWith(reply control.ModelsReply, name, card string) []string {
	var hosts []string
	for _, m := range reply.Models {
		for _, r := range m.Recipes {
			if r.Local || r.Card != card || r.Host == "" || slices.Contains(hosts, r.Host) {
				continue
			}
			if r.Name == name || r.ID == name || slices.Contains(aliasesOf(r), name) {
				hosts = append(hosts, r.Host)
			}
		}
	}
	return hosts
}

// knownNames lists what this Host's `vesta up` takes: the alias and the short name of each recipe on this Host's
// cards. The aliases come first so that they win a tie.
func knownNames(reply control.ModelsReply) []string {
	var aliases, shorts []string
	for _, m := range reply.Models {
		for _, r := range m.Recipes {
			if !r.Local {
				continue
			}
			aliases = append(aliases, aliasesOf(r)...)
			shorts = append(shorts, r.Name)
		}
	}
	slices.Sort(aliases)
	slices.Sort(shorts)
	return slices.Compact(append(aliases, shorts...))
}

// suggest returns at most maxSuggestions of names closest to name, best first. A name is close when it starts with
// the typed one or the typed one starts with it, then when it contains it, then when it is within a few edits (a
// third of the typed length, at least 2). Of equal names the earlier in names wins.
func suggest(name string, names []string) []string {
	type scored struct {
		name        string
		class, dist int
		pos         int
	}
	limit := max(2, utf8.RuneCountInString(name)/3)
	var found []scored
	for i, n := range names {
		if n == name {
			continue
		}
		d := editDistance(name, n)
		switch {
		case strings.HasPrefix(n, name) || strings.HasPrefix(name, n):
			found = append(found, scored{n, 0, d, i})
		case strings.Contains(n, name):
			found = append(found, scored{n, 1, d, i})
		case d <= limit:
			found = append(found, scored{n, 2, d, i})
		}
	}
	slices.SortStableFunc(found, func(a, b scored) int {
		if a.class != b.class {
			return a.class - b.class
		}
		if a.dist != b.dist {
			return a.dist - b.dist
		}
		return a.pos - b.pos
	})
	if len(found) > maxSuggestions {
		found = found[:maxSuggestions]
	}
	var out []string
	for _, f := range found {
		out = append(out, f.name)
	}
	return out
}

// editDistance is the Levenshtein distance of a and b in runes.
func editDistance(a, b string) int {
	ra, rb := []rune(a), []rune(b)
	prev := make([]int, len(rb)+1)
	for j := range prev {
		prev[j] = j
	}
	for i := 1; i <= len(ra); i++ {
		cur := make([]int, len(rb)+1)
		cur[0] = i
		for j := 1; j <= len(rb); j++ {
			cost := 1
			if ra[i-1] == rb[j-1] {
				cost = 0
			}
			cur[j] = min(prev[j]+1, cur[j-1]+1, prev[j-1]+cost)
		}
		prev = cur
	}
	return prev[len(rb)]
}
