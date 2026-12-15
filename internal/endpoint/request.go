package endpoint

import (
	"bytes"
	"encoding/json"
	"maps"
	"slices"

	"github.com/vestahq/vesta/internal/dialect"
)

// reqBody is a request body the proxy reads once. Most requests need only their model name, and most reach the
// engine as they came with that name replaced, so the body is decoded only for what reads inside it: a Pool's needs
// (all of it) and a Dialect (the few members it reads).
//
// A body that is one valid JSON object with no top-level key twice is scanned: its members and where they sit in raw
// are known without decoding, and what the proxy changes (the model, the members of a Dialect's Edit) is spliced into
// raw, so every other byte reaches the engine as the client sent it. Anything else (invalid JSON, a repeated key, not
// an object) is decoded at once and always re-encoded.
type reqBody struct {
	raw      []byte
	model    string         // the "model" member as a string; "" when absent or not a string
	obj      map[string]any // the decoded body; nil until object() on a scanned body
	part     map[string]any // the members a Dialect reads, decoded; nil until reads() on a scanned body
	scanned  bool
	boundary string      // a multipart/form-data body (parseMultipart): its boundary; "" for JSON
	members  []topMember // scanned: the top-level members in order
	open     int         // scanned: where the object's "{" is
}

// topMember is one top-level member of a scanned body: raw[key:val] is its key, the colon and the space around it, and
// raw[val:end] its value.
type topMember struct {
	name     string
	key, val int
	end      int
}

// parseRequest reads raw as a JSON object. The error says it is not one.
func parseRequest(raw []byte) (*reqBody, error) {
	if json.Valid(raw) {
		if open, ms, ok := scanMembers(raw); ok {
			b := &reqBody{raw: raw, scanned: true, members: ms, open: open}
			if i := b.find("model"); i >= 0 {
				_ = json.Unmarshal(raw[ms[i].val:ms[i].end], &b.model) // not a string: left ""
			}
			return b, nil
		}
	}
	obj, err := decodeObject(raw)
	if err != nil {
		return nil, err
	}
	model, _ := obj["model"].(string)
	return &reqBody{raw: raw, model: model, obj: obj}, nil
}

// find returns the index of the scanned member named name, or -1.
func (b *reqBody) find(name string) int {
	for i := range b.members {
		if b.members[i].name == name {
			return i
		}
	}
	return -1
}

// object returns the decoded body. The caller must not change it.
func (b *reqBody) object() map[string]any {
	if b.obj == nil {
		b.obj, _ = decodeObject(b.raw) // raw is a valid JSON object: parseRequest scanned it
	}
	return b.obj
}

// reads returns the body with at least the members named in names decoded: the whole body when it is decoded already,
// else only those. A Dialect reads from it, so a request's messages and tools are not decoded for it. The caller
// must not change it.
func (b *reqBody) reads(names []string) map[string]any {
	if b.obj != nil {
		return b.obj
	}
	if b.part == nil {
		b.part = make(map[string]any, len(names))
		for _, name := range names {
			if i := b.find(name); i >= 0 {
				var v any
				dec := json.NewDecoder(bytes.NewReader(b.raw[b.members[i].val:b.members[i].end]))
				dec.UseNumber()
				_ = dec.Decode(&v) // raw is valid JSON
				b.part[name] = v
			}
		}
	}
	return b.part
}

// rewrite returns the body to send: the model set to name and the Dialect's changes e. The body must have a model (the
// proxy refuses one without before it gets here). A scanned body keeps its bytes: they are returned as they are when
// nothing changes, else only the values of the members that change are replaced, the members e deletes are cut out
// and the members e adds go at the end in key order. A body that was not scanned is decoded, changed and encoded.
func (b *reqBody) rewrite(name string, e dialect.Edit) ([]byte, error) {
	if b.boundary != "" {
		return b.rewriteMultipart(name)
	}
	if !b.scanned {
		m := e.Apply(b.obj)
		m["model"] = name
		return json.Marshal(m)
	}
	if name == b.model && e.IsZero() {
		return b.raw, nil
	}
	set := make(map[string][]byte, len(e.Set)+1)
	for k, v := range e.Set {
		enc, err := encodeValue(v)
		if err != nil {
			return nil, err
		}
		set[k] = enc
	}
	if name != b.model {
		enc, err := encodeValue(name)
		if err != nil {
			return nil, err
		}
		set["model"] = enc
	}

	size := len(b.raw)
	for _, enc := range set {
		size += len(enc) + 8
	}
	out := make([]byte, 0, size)
	prefix, trailer := b.raw[:b.open+1], b.raw[b.open+1:]
	if len(b.members) > 0 {
		prefix, trailer = b.raw[:b.members[0].key], b.raw[b.members[len(b.members)-1].end:]
	}
	out = append(out, prefix...)
	wrote := 0 // members written
	for i, m := range b.members {
		if slices.Contains(e.Delete, m.name) {
			continue
		}
		if wrote > 0 {
			out = append(out, b.raw[b.members[i-1].end:m.key]...) // the separator that came before this member
		}
		if enc, ok := set[m.name]; ok {
			out = append(out, b.raw[m.key:m.val]...)
			out = append(out, enc...)
			delete(set, m.name)
		} else {
			out = append(out, b.raw[m.key:m.end]...)
		}
		wrote++
	}
	for _, k := range slices.Sorted(maps.Keys(set)) {
		key, err := encodeValue(k)
		if err != nil {
			return nil, err
		}
		if wrote > 0 {
			out = append(out, ',')
		}
		out = append(out, key...)
		out = append(out, ':')
		out = append(out, set[k]...)
		wrote++
	}
	return append(out, trailer...), nil
}

// encodeValue encodes v as JSON the way json.Marshal does, but leaves <, > and & as they are.
func encodeValue(v any) ([]byte, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return nil, err
	}
	return bytes.TrimSuffix(buf.Bytes(), []byte("\n")), nil
}

// scanMembers walks the top-level members of raw, which must be valid JSON. ok is false when raw is not an object or
// repeats a key, which a splice could not tell apart.
func scanMembers(raw []byte) (open int, ms []topMember, ok bool) {
	open = skipSpace(raw, 0)
	if open >= len(raw) || raw[open] != '{' {
		return 0, nil, false
	}
	i := skipSpace(raw, open+1)
	// seen holds the names once there are enough members for a linear look-back to cost more than a map: a body may
	// carry any number of top-level keys, and comparing each with all before it is quadratic.
	var seen map[string]struct{}
	for raw[i] != '}' {
		m := topMember{key: i}
		keyEnd := skipString(raw, i)
		m.name = keyName(raw[i:keyEnd])
		i = skipSpace(raw, keyEnd) + 1 // the colon
		i = skipSpace(raw, i)
		m.val, m.end = i, skipValue(raw, i)
		if seen == nil && len(ms) == 16 {
			seen = make(map[string]struct{}, 32)
			for _, prev := range ms {
				seen[prev.name] = struct{}{}
			}
		}
		if seen != nil {
			if _, dup := seen[m.name]; dup {
				return 0, nil, false
			}
			seen[m.name] = struct{}{}
		} else {
			for _, prev := range ms {
				if prev.name == m.name {
					return 0, nil, false
				}
			}
		}
		ms = append(ms, m)
		i = skipSpace(raw, m.end)
		if raw[i] == ',' {
			i = skipSpace(raw, i+1)
		}
	}
	return open, ms, true
}

// keyName returns the name a JSON string key with its quotes spells, escapes included.
func keyName(key []byte) string {
	inner := key[1 : len(key)-1]
	if bytes.IndexByte(inner, '\\') < 0 {
		return string(inner)
	}
	var s string
	_ = json.Unmarshal(key, &s) // the key is valid JSON
	return s
}

func skipSpace(raw []byte, i int) int {
	for i < len(raw) && (raw[i] == ' ' || raw[i] == '\n' || raw[i] == '\t' || raw[i] == '\r') {
		i++
	}
	return i
}

// skipString returns the index after the string that starts at raw[i] (its opening quote).
func skipString(raw []byte, i int) int {
	i++
	for {
		j := bytes.IndexByte(raw[i:], '"')
		i += j + 1
		// The quote closes the string unless an odd run of backslashes escapes it.
		k := i - 2
		for k >= 0 && raw[k] == '\\' {
			k--
		}
		if (i-2-k)%2 == 0 {
			return i
		}
	}
}

// skipValue returns the index after the JSON value that starts at raw[i].
func skipValue(raw []byte, i int) int {
	switch raw[i] {
	case '"':
		return skipString(raw, i)
	case '{', '[':
		depth := 0
		for ; i < len(raw); i++ {
			switch raw[i] {
			case '"':
				i = skipString(raw, i) - 1
			case '{', '[':
				depth++
			case '}', ']':
				depth--
				if depth == 0 {
					return i + 1
				}
			}
		}
	}
	for i < len(raw) && raw[i] != ',' && raw[i] != '}' && raw[i] != ']' && raw[i] != ' ' && raw[i] != '\n' && raw[i] != '\t' && raw[i] != '\r' {
		i++
	}
	return i
}
