package clients

import (
	"encoding/json"
	"errors"
	"fmt"
	"iter"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
)

// isStale reports whether a provider name is an older Vesta provider that Sync removes: a vesta-* provider, or one
// written under the old name (isOldProvider).
func isStale(name string) bool { return strings.HasPrefix(name, stalePrefix) || isOldProvider(name) }

// providerFindings is what every Harness's Check says about the vesta provider in file: an error when it is missing
// (present is false) or differs from the host config (same is false), an ok when it matches, then a warning for each
// leftover vesta-* provider among names.
func providerFindings(harness, file string, present, same bool, names iter.Seq[string]) []Finding {
	var out []Finding
	switch {
	case !present:
		out = append(out, Finding{Level: LevelError, Harness: harness, Message: providerKey + " missing from " + file + "; run vesta clients sync"})
	case !same:
		out = append(out, Finding{Level: LevelError, Harness: harness, Message: providerKey + " differs from the host config; run vesta clients sync"})
	default:
		out = append(out, Finding{Level: LevelOK, Harness: harness, Message: providerKey + " matches the host config"})
	}
	for _, p := range slices.Sorted(names) {
		if isStale(p) {
			out = append(out, Finding{Level: LevelWarn, Harness: harness, Message: "leftover provider " + p + " in " + file + "; run vesta clients sync"})
		}
	}
	return out
}

// syncJSONProvider sets <providers>.vesta in the JSON file at path to block and removes every other vesta-*
// provider there, keeping every other byte. skeleton is the content it starts from when the file is absent. See
// writeConfig for backups and modes.
func syncJSONProvider(path, providers, skeleton string, block any) (bool, error) {
	data, exists, perm, err := readConfig(path)
	if err != nil {
		return false, err
	}
	from := data
	if !exists {
		from = []byte(skeleton)
	}
	raw, err := json.MarshalIndent(block, "", jsonIndent)
	if err != nil {
		return false, err
	}
	out, err := deleteMembers(from, []string{providers}, isStale)
	if err == nil {
		out, err = setMember(out, []string{providers}, providerKey, raw)
	}
	if err != nil {
		return false, fmt.Errorf("%s: %w", path, err)
	}
	return writeConfig(path, data, exists, out, perm)
}

// checkJSONProvider reports on <providers>.vesta in the JSON file at path: missing, different from want, or
// matching; and warns about each leftover vesta-* provider. It also returns the file's top level for the caller's
// own checks. An absent file has no providers.
func checkJSONProvider(harness, path, providers string, want any) ([]Finding, map[string]json.RawMessage, error) {
	file := filepath.Base(path)
	data, err := os.ReadFile(path)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, nil, err
	}
	top := map[string]json.RawMessage{}
	if len(data) > 0 {
		view, err := strictView(data) // the file may hold comments and trailing commas (OpenCode's JSONC)
		if err == nil {
			err = json.Unmarshal(view, &top)
		}
		if err != nil {
			return nil, nil, fmt.Errorf("%s: %w", path, err)
		}
	}
	var provs map[string]json.RawMessage
	if raw, ok := top[providers]; ok {
		if err := json.Unmarshal(raw, &provs); err != nil {
			return nil, nil, fmt.Errorf("%s: %s: %w", path, providers, err)
		}
	}
	got, ok := provs[providerKey]
	out := providerFindings(harness, file, ok, ok && sameJSON(got, want), maps.Keys(provs))
	return out, top, nil
}

// sameJSON reports whether raw holds what want encodes to. Both sides are compared as generic JSON, so a field added
// or changed by hand shows as a difference.
func sameJSON(raw json.RawMessage, want any) bool {
	enc, err := json.Marshal(want)
	if err != nil {
		return false
	}
	var w, got any
	if json.Unmarshal(enc, &w) != nil || json.Unmarshal(raw, &got) != nil {
		return false
	}
	return reflect.DeepEqual(w, got)
}

// modelRefFinding warns when ref, a "provider/model" default-model setting named by setting, names a leftover
// vesta-* provider or a model the vesta provider does not serve. Other providers are not checked.
func modelRefFinding(harness, setting, ref string, s Section) (Finding, bool) {
	prov, model, ok := strings.Cut(ref, "/")
	switch {
	case !ok:
		return Finding{}, false
	case isStale(prov):
		return Finding{Level: LevelWarn, Harness: harness,
			Message: fmt.Sprintf("%s uses %s, a leftover provider; use %s/%s", setting, ref, providerKey, model)}, true
	case prov == providerKey && !s.Served[model]:
		return Finding{Level: LevelWarn, Harness: harness,
			Message: fmt.Sprintf("%s uses %s, which %s does not serve", setting, ref, providerKey)}, true
	}
	return Finding{}, false
}
