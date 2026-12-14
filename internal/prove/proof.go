package prove

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
)

// keptProofs is how many earlier proofs a recipe keeps after a new one, as lab.py keeps them.
const keptProofs = 2

// withProof returns the recipe file with proof first in its proof list, followed by the newest keptProofs of the
// proofs it had. Every other member keeps its value and its place; the file is written compact with a trailing
// newline, as lab.py and Vesta write recipes.
func withProof(file []byte, proof json.RawMessage) ([]byte, error) {
	keys, vals, err := members(file)
	if err != nil {
		return nil, err
	}
	var old []json.RawMessage
	if raw, ok := vals["proof"]; ok {
		if err := json.Unmarshal(raw, &old); err != nil {
			return nil, fmt.Errorf("proof: %w", err)
		}
	} else {
		keys = append(keys, "proof")
	}
	list := append([]json.RawMessage{proof}, old[:min(keptProofs, len(old))]...)
	var buf bytes.Buffer
	buf.WriteByte('[')
	for i, p := range list {
		if i > 0 {
			buf.WriteByte(',')
		}
		if err := json.Compact(&buf, p); err != nil {
			return nil, fmt.Errorf("proof: %w", err)
		}
	}
	buf.WriteByte(']')
	vals["proof"] = buf.Bytes()
	out, err := encodeMembers(keys, vals)
	if err != nil {
		return nil, err
	}
	return append(out, '\n'), nil
}

// withMember returns the JSON object obj, compact, with key set to value as its last member.
func withMember(obj json.RawMessage, key string, value any) (json.RawMessage, error) {
	keys, vals, err := members(obj)
	if err != nil {
		return nil, err
	}
	if _, ok := vals[key]; !ok {
		keys = append(keys, key)
	}
	if vals[key], err = json.Marshal(value); err != nil {
		return nil, err
	}
	return encodeMembers(keys, vals)
}

// members reads a JSON object's members in their order.
func members(data []byte) ([]string, map[string]json.RawMessage, error) {
	dec := json.NewDecoder(bytes.NewReader(data))
	if tok, err := dec.Token(); err != nil || tok != json.Delim('{') {
		return nil, nil, errors.New("not a JSON object")
	}
	var keys []string
	vals := map[string]json.RawMessage{}
	for dec.More() {
		tok, err := dec.Token()
		if err != nil {
			return nil, nil, err
		}
		key := tok.(string)
		var v json.RawMessage
		if err := dec.Decode(&v); err != nil {
			return nil, nil, err
		}
		if _, dup := vals[key]; !dup {
			keys = append(keys, key)
		}
		vals[key] = v
	}
	if _, err := dec.Token(); err != nil {
		return nil, nil, err
	}
	return keys, vals, nil
}

// encodeMembers writes the members as one compact JSON object, in keys' order.
func encodeMembers(keys []string, vals map[string]json.RawMessage) ([]byte, error) {
	var buf bytes.Buffer
	buf.WriteByte('{')
	for i, k := range keys {
		if i > 0 {
			buf.WriteByte(',')
		}
		name, err := json.Marshal(k)
		if err != nil {
			return nil, err
		}
		buf.Write(name)
		buf.WriteByte(':')
		if err := json.Compact(&buf, vals[k]); err != nil {
			return nil, fmt.Errorf("%s: %w", k, err)
		}
	}
	buf.WriteByte('}')
	return buf.Bytes(), nil
}
