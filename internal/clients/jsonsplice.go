package clients

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
)

// errNotJSON is returned for input that is not valid JSON even once its comments and trailing commas are ignored.
var errNotJSON = errors.New("not valid JSON or JSONC")

// jsonIndent is one level of indentation in the JSON Vesta writes.
const jsonIndent = "  "

// member is one member of a JSON object: its key, where the key's opening quote is, and where its value starts and
// ends (one past its last byte).
type member struct {
	key              string
	start            int
	valStart, valEnd int
}

// object is a JSON object: the indexes of its braces and its members in order.
type object struct {
	open, close int
	members     []member
}

// find returns the index of member key, or -1.
func (o object) find(key string) int {
	return slices.IndexFunc(o.members, func(m member) bool { return m.key == key })
}

// setMember returns data with member key of the object at path set to value, encoded JSON indented as by
// json.MarshalIndent(v, "", jsonIndent). A present member keeps its place and gets the new value; a new one is
// appended to the object. Objects on path that are absent are created. Every other byte stays as it was.
func setMember(data []byte, path []string, key string, value []byte) ([]byte, error) {
	view, err := strictView(data)
	if err != nil {
		return nil, err
	}
	o, err := rootObject(view)
	if err != nil {
		return nil, err
	}
	for i, k := range path {
		j := o.find(k)
		if j < 0 {
			v := value
			for n := len(path) - 1; n > i; n-- {
				v = wrapObject(path[n], v)
			}
			return insertMember(data, o, k, wrapObject(key, v)), nil
		}
		if o, err = childObject(view, o.members[j], path[:i+1]); err != nil {
			return nil, err
		}
	}
	if j := o.find(key); j >= 0 {
		m := o.members[j]
		return splice(data, m.valStart, m.valEnd, placed(value, lineIndent(data, m.start))), nil
	}
	return insertMember(data, o, key, value), nil
}

// deleteMembers returns data without the members of the object at path whose key drop accepts. A path that is absent
// leaves data as it was. Comments around the deleted member stay.
func deleteMembers(data []byte, path []string, drop func(key string) bool) ([]byte, error) {
	for {
		view, err := strictView(data)
		if err != nil {
			return nil, err
		}
		o, ok, err := objectAt(view, path)
		if err != nil || !ok {
			return data, err
		}
		i := slices.IndexFunc(o.members, func(m member) bool { return drop(m.key) })
		if i < 0 {
			return data, nil
		}
		m := o.members[i]
		last := i == len(o.members)-1
		// afterEnd is the end of the member with its own trailing comma, when it has one.
		afterEnd := m.valEnd
		if c := trailingComma(data, afterEnd, o.close); c >= 0 {
			afterEnd = c + 1
		}
		switch {
		case last && i == 0 && blank(data[o.open+1:m.start]) && blank(data[afterEnd:o.close]):
			// The only member and nothing else inside the braces: leave them empty.
			data = splice(data, o.open+1, o.close, "")
		case last:
			// The last member: the comma after the previous value goes, and so does the member with its own trailing
			// comma. Its line goes whole when nothing else is on it; a comment on it stays, and so do the comments
			// of an object whose only member this is.
			floor := o.open // the byte before the first one the member may take with it
			if i > 0 {
				floor = skipSpace(view, o.members[i-1].valEnd)
			}
			start, end := m.start, afterEnd
			ls := lineStart(data, m.start)
			if blank(data[ls:m.start]) {
				start = ls
				if n := lineBreak(data, end, o.close); n < o.close && blank(data[end:n]) {
					end = n + 1
				}
			} else {
				for start > floor+1 && isSpace(data[start-1]) {
					start--
				}
			}
			data = splice(data, start, end, "")
			if i > 0 {
				data = splice(data, floor, floor+1, "")
			}
		default:
			// Through its comma and the whitespace after it: the next member (or the comment before it) takes its
			// place.
			end := skipSpace(view, m.valEnd) + 1
			for end < len(data) && isSpace(data[end]) {
				end++
			}
			data = splice(data, m.start, end, "")
		}
	}
}

// objectAt returns the object at path; ok is false when a key on path is absent.
func objectAt(data []byte, path []string) (object, bool, error) {
	o, err := rootObject(data)
	if err != nil {
		return object{}, false, err
	}
	for i, k := range path {
		j := o.find(k)
		if j < 0 {
			return object{}, false, nil
		}
		if o, err = childObject(data, o.members[j], path[:i+1]); err != nil {
			return object{}, false, err
		}
	}
	return o, true, nil
}

// childObject scans m's value, which must be an object; at names it in the error.
func childObject(data []byte, m member, at []string) (object, error) {
	if data[m.valStart] != '{' {
		return object{}, fmt.Errorf("%s is not an object", strings.Join(at, "."))
	}
	return scanObject(data, m.valStart), nil
}

// rootObject scans the top-level value, which must be an object.
func rootObject(data []byte) (object, error) {
	i := skipSpace(data, 0)
	if data[i] != '{' {
		return object{}, errors.New("the top level is not an object")
	}
	return scanObject(data, i), nil
}

// insertMember appends key: value to o. An empty object gets the member on its own line, one level in from the
// object's line; otherwise the member follows the last one at that member's indent, after the comma and the comments
// that end the last member's line. A last member that has a trailing comma keeps that style.
func insertMember(data []byte, o object, key string, value []byte) []byte {
	q, _ := json.Marshal(key) // a string always encodes
	if len(o.members) == 0 {
		outer := lineIndent(data, o.close)
		ind := outer + jsonIndent
		end := o.close
		for end > o.open+1 && isSpace(data[end-1]) {
			end--
		}
		return splice(data, end, o.close, "\n"+ind+string(q)+": "+placed(value, ind)+"\n"+outer)
	}
	last := o.members[len(o.members)-1]
	ind := lineIndent(data, last.start)
	member := "\n" + ind + string(q) + ": " + placed(value, ind)
	// A trailing comma was blanked in view: look for it in data.
	if comma := trailingComma(data, last.valEnd, o.close); comma >= 0 {
		at := lineEnd(data, comma+1, o.close)
		return splice(data, at, at, member+",")
	}
	at := lineEnd(data, last.valEnd, o.close)
	return splice(splice(data, at, at, member), last.valEnd, last.valEnd, ",")
}

// trailingComma returns the index of the comma between from and to (outside comments), or -1.
func trailingComma(data []byte, from, to int) int {
	for i := from; i < to; i++ {
		switch {
		case data[i] == ',':
			return i
		case bytes.HasPrefix(data[i:to], []byte("//")):
			i = lineBreak(data, i, to)
		case bytes.HasPrefix(data[i:to], []byte("/*")):
			i = commentEnd(data, i, to) - 1
		}
	}
	return -1
}

// lineBreak returns the index of the first newline in data[from:to], or to.
func lineBreak(data []byte, from, to int) int {
	if n := bytes.IndexByte(data[from:to], '\n'); n >= 0 {
		return from + n
	}
	return to
}

// commentEnd returns one past the "*/" that ends the block comment opening at i, or to.
func commentEnd(data []byte, i, to int) int {
	if n := bytes.Index(data[i+2:to], []byte("*/")); n >= 0 {
		return i + 2 + n + 2
	}
	return to
}

// lineEnd returns the index at which the line holding data[from] ends, before its newline, when only spaces and
// comments follow from on that line; otherwise it returns from. It never goes past limit.
func lineEnd(data []byte, from, limit int) int {
	i := from
	for i < limit {
		switch {
		case data[i] == ' ' || data[i] == '\t' || data[i] == '\r':
			i++
		case data[i] == '\n':
			return i
		case bytes.HasPrefix(data[i:limit], []byte("//")):
			return lineBreak(data, i, limit)
		case bytes.HasPrefix(data[i:limit], []byte("/*")):
			end := commentEnd(data, i, limit)
			if bytes.IndexByte(data[i:end], '\n') >= 0 {
				return from
			}
			i = end
		default:
			return from
		}
	}
	return from
}

// wrapObject encodes {key: value} with value one level in.
func wrapObject(key string, value []byte) []byte {
	q, _ := json.Marshal(key)
	return []byte("{\n" + jsonIndent + string(q) + ": " + placed(value, jsonIndent) + "\n}")
}

// placed indents every line of value after the first by ind, so value sits at a member whose line starts with ind.
func placed(value []byte, ind string) string {
	return strings.ReplaceAll(string(value), "\n", "\n"+ind)
}

// lineStart returns the index of the first byte of the line holding data[i].
func lineStart(data []byte, i int) int {
	for i > 0 && data[i-1] != '\n' {
		i--
	}
	return i
}

// blank reports whether b holds only JSON whitespace.
func blank(b []byte) bool {
	for _, c := range b {
		if !isSpace(c) {
			return false
		}
	}
	return true
}

// lineIndent returns the spaces and tabs that start the line holding data[i], up to i.
func lineIndent(data []byte, i int) string {
	start := lineStart(data, i)
	end := start
	for end < i && (data[end] == ' ' || data[end] == '\t') {
		end++
	}
	return string(data[start:end])
}

// splice returns data with data[a:b] replaced by s.
func splice(data []byte, a, b int, s string) []byte {
	out := make([]byte, 0, len(data)-(b-a)+len(s))
	out = append(out, data[:a]...)
	out = append(out, s...)
	return append(out, data[b:]...)
}

// strictView returns data with every comment and trailing comma overwritten by spaces (a newline inside a block
// comment stays), so each byte keeps its offset and encoding/json reads it. It fails with errNotJSON when that is
// not valid JSON. The scanner below walks views only, so it reports no syntax errors; the edits are made in data.
func strictView(data []byte) ([]byte, error) {
	view := slices.Clone(data)
	wipe := func(a, b int) {
		for i := a; i < b; i++ {
			if view[i] != '\n' {
				view[i] = ' '
			}
		}
	}
	for i := 0; i < len(view); i++ {
		switch {
		case view[i] == '"':
			i = stringEnd(view, i) - 1
		case bytes.HasPrefix(view[i:], []byte("//")):
			end := lineBreak(view, i, len(view))
			wipe(i, end)
			i = end
		case bytes.HasPrefix(view[i:], []byte("/*")):
			if !bytes.Contains(view[i+2:], []byte("*/")) {
				return nil, errNotJSON
			}
			end := commentEnd(view, i, len(view))
			wipe(i, end)
			i = end - 1
		}
	}
	for i := 0; i < len(view); i++ {
		switch view[i] {
		case '"':
			i = stringEnd(view, i) - 1
		case ',':
			if j := skipSpace(view, i+1); j < len(view) && (view[j] == '}' || view[j] == ']') {
				view[i] = ' '
			}
		}
	}
	if !json.Valid(view) {
		return nil, errNotJSON
	}
	return view, nil
}

// isSpace reports whether c is JSON whitespace.
func isSpace(c byte) bool { return c == ' ' || c == '\t' || c == '\n' || c == '\r' }

// skipSpace returns the index of the first byte at or after i that is not JSON whitespace.
func skipSpace(data []byte, i int) int {
	for i < len(data) && isSpace(data[i]) {
		i++
	}
	return i
}

// stringEnd returns one past the closing quote of the string whose opening quote is at i.
func stringEnd(data []byte, i int) int {
	for j := i + 1; j < len(data); j++ {
		switch data[j] {
		case '\\':
			j++
		case '"':
			return j + 1
		}
	}
	return len(data)
}

// valueEnd returns one past the last byte of the value that starts at i.
func valueEnd(data []byte, i int) int {
	switch data[i] {
	case '"':
		return stringEnd(data, i)
	case '{', '[':
		depth := 0
		for j := i; j < len(data); j++ {
			switch data[j] {
			case '"':
				j = stringEnd(data, j) - 1
			case '{', '[':
				depth++
			case '}', ']':
				depth--
				if depth == 0 {
					return j + 1
				}
			}
		}
		return len(data)
	}
	j := i
	for j < len(data) && !strings.ContainsRune(",}] \t\r\n", rune(data[j])) {
		j++
	}
	return j
}

// scanObject reads the object whose '{' is at i.
func scanObject(data []byte, i int) object {
	o := object{open: i}
	j := skipSpace(data, i+1)
	for data[j] != '}' {
		ke := stringEnd(data, j)
		var key string
		_ = json.Unmarshal(data[j:ke], &key) // valid JSON: the key is a valid string
		vs := skipSpace(data, skipSpace(data, ke)+1)
		ve := valueEnd(data, vs)
		o.members = append(o.members, member{key: key, start: j, valStart: vs, valEnd: ve})
		j = skipSpace(data, ve)
		if data[j] == ',' {
			j = skipSpace(data, j+1)
		}
	}
	o.close = j
	return o
}
