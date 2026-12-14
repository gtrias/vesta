package cookbook

import (
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strings"
)

// deniedFlags are the flags no Draft value may add to a native engine's command: where it listens and which files
// and origins it serves. A name ending in "*" is a prefix.
var deniedFlags = []string{"--host", "--port", "--image-*", "--cors-origin", "--allowed-host*", "--api-key*", "--listen", "--bind"}

// checkSettings reports what is wrong with the values r sets on profile p, one message per problem. Every value must
// have the type of the setting's default (number, boolean or string). On a native engine profile a value that is
// substituted as a whole argument is split into words, so it may only add flags that are not in deniedFlags and that
// the profile's fixed command does not already carry, nor abbreviations of them (argparse accepts unambiguous
// prefixes): a value cannot move the engine's listen address or override a flag the profile pins. Container profiles keep every word.
func (p Profile) checkSettings(set map[string]any) []string {
	var msgs []string
	for _, k := range slices.Sorted(maps.Keys(set)) {
		d, ok := p.Defaults[k]
		if !ok {
			continue // reported as an unknown setting
		}
		if _, err := settingText(set[k]); err != nil {
			continue // Render reports a value that is no scalar
		}
		if want, got := jsonType(d), jsonType(set[k]); want != got {
			msgs = append(msgs, fmt.Sprintf("setting %s: a %s is expected (its default is %v), not a %s", k, want, d, got))
		}
	}
	if p.Kind != "host" {
		return msgs
	}
	fixed := map[string]bool{}
	for i, a := range p.Command {
		if !wholeSetting.MatchString(a) {
			if name, ok := flagName(a); ok {
				fixed[name] = true
			}
		} else if i == 0 {
			if k := a[2 : len(a)-1]; set[k] != nil {
				msgs = append(msgs, fmt.Sprintf("setting %s: it names the program the profile runs", k))
			}
		}
	}
	reported := map[string]bool{}
	for _, a := range p.Command {
		if !wholeSetting.MatchString(a) {
			continue
		}
		k := a[2 : len(a)-1]
		v, ok := set[k]
		if !ok {
			continue
		}
		text, err := settingText(v)
		if err != nil {
			continue // Render reports it
		}
		words, err := shellSplit(text)
		if err != nil {
			continue // Render reports it
		}
		for _, w := range words {
			name, ok := flagName(w)
			if !ok || reported[k+" "+name] {
				continue
			}
			reported[k+" "+name] = true
			switch denied, abbr := deniedBy(name); {
			case denied && abbr == "":
				msgs = append(msgs, fmt.Sprintf("setting %s: flag %s is not allowed in a Draft", k, name))
			case denied:
				msgs = append(msgs, fmt.Sprintf("setting %s: flag %s abbreviates %s, which is not allowed in a Draft", k, name, abbr))
			case fixed[name]:
				msgs = append(msgs, fmt.Sprintf("setting %s: flag %s is already set by the engine profile %s", k, name, p.ID))
			default:
				if f := fixedAbbreviated(name, fixed); f != "" {
					msgs = append(msgs, fmt.Sprintf("setting %s: flag %s abbreviates %s, which the engine profile %s already sets",
						k, name, f, p.ID))
				}
			}
		}
	}
	return msgs
}

// flagName returns the flag name of an argument that starts with "-" followed by a letter or another "-" ("--kv=fp8"
// is "--kv"); a number such as -1 and a lone "-" are not flags.
func flagName(a string) (string, bool) {
	if len(a) < 2 || a[0] != '-' || a[1] != '-' && !(a[1] >= 'a' && a[1] <= 'z' || a[1] >= 'A' && a[1] <= 'Z') {
		return "", false
	}
	name, _, _ := strings.Cut(a, "=")
	return name, true
}

// minAbbrev is the shortest long flag (dashes included) treated as an abbreviation: argparse accepts any unambiguous
// prefix of a long flag unless the engine sets allow_abbrev=False.
const minAbbrev = 4

// abbreviates reports whether flag is a long flag of at least minAbbrev characters that is a proper prefix of full.
func abbreviates(flag, full string) bool {
	return len(flag) >= minAbbrev && len(flag) < len(full) && strings.HasPrefix(full, flag)
}

// deniedBy reports whether flag is on the deny list. abbr is the denied name flag abbreviates ("" when flag is the
// denied flag itself or matches a "*" pattern).
func deniedBy(flag string) (denied bool, abbr string) {
	for _, d := range deniedFlags {
		if p, ok := strings.CutSuffix(d, "*"); ok {
			if strings.HasPrefix(flag, p) {
				return true, ""
			}
			if abbreviates(flag, p) {
				return true, d
			}
			continue
		}
		if flag == d {
			return true, ""
		}
		if abbreviates(flag, d) {
			return true, d
		}
	}
	return false, ""
}

// fixedAbbreviated returns the flag of the profile's fixed command that flag abbreviates, or "".
func fixedAbbreviated(flag string, fixed map[string]bool) string {
	for _, f := range slices.Sorted(maps.Keys(fixed)) {
		if abbreviates(flag, f) {
			return f
		}
	}
	return ""
}

// jsonType names the JSON type of a setting value.
func jsonType(v any) string {
	switch v.(type) {
	case nil:
		return "null"
	case bool:
		return "boolean"
	case string:
		return "string"
	case json.Number, float64, int, int64:
		return "number"
	}
	return fmt.Sprintf("%T", v)
}
