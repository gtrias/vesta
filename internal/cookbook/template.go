package cookbook

import (
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
)

// placeholder is Python string.Template's pattern: "$$", "$name", "${name}", or a "$" that starts none of them.
var placeholder = regexp.MustCompile(`(?i)\$(?:(\$)|([_a-z][_a-z0-9]*)|\{([_a-z][_a-z0-9]*)\}|())`)

// wholeSetting matches an argument that is one ${setting} and nothing else; lab.py splits its value into words.
var wholeSetting = regexp.MustCompile(`^\$\{\w+\}$`)

// substitute replaces the placeholders in t as Python's string.Template(t).substitute(values) does: "$$" is "$", an
// unknown name or a "$" that starts no name is an error.
func substitute(t string, values map[string]string) (string, error) {
	var sb strings.Builder
	last := 0
	for _, m := range placeholder.FindAllStringSubmatchIndex(t, -1) {
		sb.WriteString(t[last:m[0]])
		last = m[1]
		var name string
		switch {
		case m[2] >= 0:
			sb.WriteByte('$')
			continue
		case m[4] >= 0:
			name = t[m[4]:m[5]]
		case m[6] >= 0:
			name = t[m[6]:m[7]]
		default:
			return "", fmt.Errorf("%q: invalid placeholder at byte %d", t, m[0])
		}
		v, ok := values[name]
		if !ok {
			return "", fmt.Errorf("%q: no setting %q", t, name)
		}
		sb.WriteString(v)
	}
	sb.WriteString(t[last:])
	return sb.String(), nil
}

// substituteEach substitutes every value of m. A nil map stays nil.
func substituteEach(m map[string]string, values map[string]string) (map[string]string, error) {
	if m == nil {
		return nil, nil
	}
	out := make(map[string]string, len(m))
	for k, t := range m {
		s, err := substitute(t, values)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", k, err)
		}
		out[k] = s
	}
	return out, nil
}

// expandArgs substitutes each element of args. An element that is one whole ${setting} is then split into words as
// shlex.split does, so it may become several arguments or none.
func expandArgs(args []string, values map[string]string) ([]string, error) {
	out := make([]string, 0, len(args))
	for _, a := range args {
		s, err := substitute(a, values)
		if err != nil {
			return nil, err
		}
		if !wholeSetting.MatchString(a) {
			out = append(out, s)
			continue
		}
		words, err := shellSplit(s)
		if err != nil {
			return nil, fmt.Errorf("%s = %q: %w", a, s, err)
		}
		out = append(out, words...)
	}
	return out, nil
}

// shellSplit splits s into words as Python's shlex.split(s) does: blanks separate words; single quotes keep
// everything literally; double quotes keep everything but a backslash before " or \; a backslash outside quotes keeps
// the next character. An unclosed quote or a trailing backslash is an error.
func shellSplit(s string) ([]string, error) {
	var words []string
	var cur strings.Builder
	inWord := false
	rs := []rune(s)
	for i := 0; i < len(rs); i++ {
		switch c := rs[i]; c {
		case ' ', '\t', '\r', '\n':
			if inWord {
				words = append(words, cur.String())
				cur.Reset()
				inWord = false
			}
		case '\\':
			if i+1 == len(rs) {
				return nil, errors.New("no escaped character")
			}
			i++
			cur.WriteRune(rs[i])
			inWord = true
		case '\'':
			j := i + 1
			for j < len(rs) && rs[j] != '\'' {
				j++
			}
			if j == len(rs) {
				return nil, errors.New("no closing quotation")
			}
			cur.WriteString(string(rs[i+1 : j]))
			i = j
			inWord = true
		case '"':
			i++
			for ; i < len(rs) && rs[i] != '"'; i++ {
				if rs[i] == '\\' && i+1 < len(rs) && (rs[i+1] == '"' || rs[i+1] == '\\') {
					i++
				}
				cur.WriteRune(rs[i])
			}
			if i == len(rs) {
				return nil, errors.New("no closing quotation")
			}
			inWord = true
		default:
			cur.WriteRune(c)
			inWord = true
		}
	}
	if inWord {
		words = append(words, cur.String())
	}
	return words, nil
}

// settingText is the text lab.py substitutes for a setting: Python's str(v), with booleans lowered to
// "true"/"false".
func settingText(v any) (string, error) {
	switch x := v.(type) {
	case nil:
		return "None", nil
	case bool:
		return strconv.FormatBool(x), nil
	case string:
		return x, nil
	case json.Number:
		return x.String(), nil
	}
	return "", fmt.Errorf("value %v (%T) is not a string, number, boolean or null", v, v)
}

// settingInt is Python's int(v) for a setting: a number (a fraction is truncated) or a string holding a whole number.
func settingInt(v any) (int, error) {
	switch x := v.(type) {
	case json.Number:
		if n, err := strconv.Atoi(x.String()); err == nil {
			return n, nil
		}
		f, err := x.Float64()
		if err != nil {
			return 0, err
		}
		return int(f), nil
	case string:
		return strconv.Atoi(strings.TrimSpace(x))
	case bool:
		if x {
			return 1, nil
		}
		return 0, nil
	}
	return 0, fmt.Errorf("%v (%T) is not a whole number", v, v)
}

// truthy is Python's bool(v) for a setting.
func truthy(v any) bool {
	switch x := v.(type) {
	case nil:
		return false
	case bool:
		return x
	case string:
		return x != ""
	case json.Number:
		f, err := x.Float64()
		return err != nil || f != 0
	}
	return true
}

// templateValues are the values lab.py render substitutes: every setting in s, then name (the weights' directory
// name, "<repo>-<revision[:8]>"), cache_tokens and draft_block.
func templateValues(s map[string]any, weights string) (map[string]string, error) {
	values := make(map[string]string, len(s)+3)
	for k, v := range s {
		t, err := settingText(v)
		if err != nil {
			return nil, fmt.Errorf("setting %s: %w", k, err)
		}
		values[k] = t
	}
	repo, rev, ok := strings.Cut(weights, "@")
	_, name, ok2 := strings.Cut(repo, "/")
	if !ok || !ok2 || len(rev) < 8 {
		return nil, fmt.Errorf("weights %q is not org/repo@<revision>", weights)
	}
	values["name"] = name + "-" + rev[:8]
	cache, err := cacheTokens(s)
	if err != nil {
		return nil, err
	}
	values["cache_tokens"] = strconv.Itoa(cache)
	values["draft_block"] = "{}"
	if s["draft"] == "mtp" {
		values["draft_block"] = "{draft_mode: mtp}"
	}
	return values, nil
}

// cacheTokens is lab.py's cache_tokens: pool when it is set, else every slot's context plus 1024 tokens a slot.
func cacheTokens(s map[string]any) (int, error) {
	if truthy(s["pool"]) {
		n, err := settingInt(s["pool"])
		if err != nil {
			return 0, fmt.Errorf("setting pool: %w", err)
		}
		return n, nil
	}
	ctx, err := settingInt(s["ctx"])
	if err != nil {
		return 0, fmt.Errorf("setting ctx: %w", err)
	}
	seqs, err := settingInt(s["seqs"])
	if err != nil {
		return 0, fmt.Errorf("setting seqs: %w", err)
	}
	return ctx*seqs + 1024*seqs, nil
}
