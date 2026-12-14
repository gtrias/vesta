package clients

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/vestahq/vesta/internal/fleet"
)

// claudeCode writes one file, <configDir>/claude-code.settings.json, for `claude --settings <path>`.
// It never touches ~/.claude/settings.json. Vesta owns the file: Sync rewrites it whole, so Check calls a key it does
// not write drift.
type claudeCode struct{ configDir string }

// ClaudeCode is the Claude Code harness; configDir is config.ConfigDir().
func ClaudeCode(configDir string) Harness { return claudeCode{configDir: configDir} }

func (claudeCode) Name() string { return "claude-code" }

func (c claudeCode) path() string { return filepath.Join(c.configDir, "claude-code.settings.json") }

type claudeSettings struct {
	Env         map[string]string `json:"env"`
	ModelPicker claudePicker      `json:"modelPicker"`
}

// claudePicker is the settings key modelPicker: the rows of Claude Code's /model picker. ReplaceBuiltInOptions shows
// only these rows (plus Default and the session's own model); Claude Code reads the key from --settings since 2.1.242.
// https://code.claude.com/docs/en/settings-reference#modelpicker
type claudePicker struct {
	Options               []claudePickerRow `json:"options"`
	ReplaceBuiltInOptions bool              `json:"replaceBuiltInOptions"`
}

// claudePickerRow is one row: model is taken verbatim, as --model takes it; label and description are shown.
type claudePickerRow struct {
	Model       string `json:"model"`
	Label       string `json:"label"`
	Description string `json:"description"`
}

// claudeRoles are the model aliases Claude Code resolves: opus, sonnet and haiku, the names of RoleHarnesses["claude-code"].
var claudeRoles = []string{"opus", "sonnet", "haiku"}

// claudeRoleModel is the model a Claude Code alias asks for: the Pool the Cookbook's roles.json gives the alias's
// Role (opus -> plan, sonnet -> default, haiku -> task) when the endpoint serves that Pool as a model, else the
// Primary. A Pool of Plan members only has no Fleet member, so the endpoint does not serve it.
func claudeRoleModel(s Section, role string) ModelEntry {
	if pool, ok := s.ClaudeCodeRoles[role]; ok {
		for _, m := range s.Models {
			if m.Pool && m.ID == pool {
				return m
			}
		}
	}
	return s.Primary()
}

// claudeFor builds the settings. All variables are in Claude Code's environment-variable reference,
// https://code.claude.com/docs/en/env-vars (names below), and the model aliases are explained in
// https://code.claude.com/docs/en/model-config.
func claudeFor(s Section) (claudeSettings, error) {
	if len(s.Models) == 0 {
		return claudeSettings{}, fmt.Errorf("section %s has no models", s.Host)
	}
	token, err := fleet.ReadKey(s.KeyPath)
	if err != nil {
		return claudeSettings{}, err
	}
	primary := s.Primary()
	env := map[string]string{
		"ANTHROPIC_BASE_URL":   strings.TrimSuffix(s.BaseURL, "/v1"),
		"ANTHROPIC_AUTH_TOKEN": token,
		"ANTHROPIC_MODEL":      primary.ID,
		// Send the effort parameter to models Claude Code does not recognize, as every Vesta alias is.
		"CLAUDE_CODE_ALWAYS_ENABLE_EFFORT": "1",
	}
	// The model the opus, sonnet and haiku aliases resolve to, so /model sonnet and an agent with model: sonnet do
	// not ask for a claude-* id the endpoint answers 404.
	window := primary.ContextWindow
	for _, role := range claudeRoles {
		m := claudeRoleModel(s, role)
		env["ANTHROPIC_DEFAULT_"+strings.ToUpper(role)+"_MODEL"] = m.ID
		window = minWindow(window, m.ContextWindow)
	}
	// CLAUDE_CODE_MAX_CONTEXT_TOKENS is one number for every model. The docs have a per-model auto-compact window
	// (modelSettings.<model>.autoCompactWindow) but name its keys only for Claude models, and it cannot go below
	// 100000, so the window is the smallest of the models Claude Code picks by itself (the default and the three
	// aliases), which none of them overflows. A model chosen by hand from /model with a smaller window is not covered.
	if window > 0 {
		env["CLAUDE_CODE_MAX_CONTEXT_TOKENS"] = strconv.Itoa(window)
	}
	// /model lists every alias and Pool the endpoint serves. CLAUDE_CODE_ENABLE_GATEWAY_MODEL_DISCOVERY would not:
	// gateway discovery keeps only /v1/models ids that contain "claude" or "anthropic" (and a modelPicker with
	// replaceBuiltInOptions hides what it finds), and no alias does. https://code.claude.com/docs/en/llm-gateway-protocol#model-discovery
	rows := make([]claudePickerRow, len(s.Models))
	for i, m := range s.Models {
		rows[i] = claudePickerRow{Model: m.ID, Label: m.ID, Description: m.Name}
	}
	return claudeSettings{Env: env, ModelPicker: claudePicker{Options: rows, ReplaceBuiltInOptions: true}}, nil
}

// minWindow is the smaller of two context windows, ignoring one that is unknown (0).
func minWindow(a, b int) int {
	if a == 0 || (b != 0 && b < a) {
		return b
	}
	return a
}

// Sync writes the settings file (0600). json.MarshalIndent sorts map keys, so the output is stable. A file that
// differs is backed up first (see writeConfig).
func (c claudeCode) Sync(s Section) (bool, error) {
	cfg, err := claudeFor(s)
	if err != nil {
		return false, err
	}
	data, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return false, err
	}
	data = append(data, '\n')
	old, exists, perm, err := readConfig(c.path())
	if err != nil {
		return false, err
	}
	if exists && bytes.Equal(old, data) {
		if perm == 0o600 {
			return false, nil
		}
		return true, os.Chmod(c.path(), 0o600)
	}
	return writeConfig(c.path(), old, exists, data, 0o600)
}

// Check compares the settings file with the section, checks its mode, and probes the endpoint.
func (c claudeCode) Check(s Section) ([]Finding, error) {
	want, err := claudeFor(s)
	if err != nil {
		return nil, err
	}
	data, err := os.ReadFile(c.path())
	if errors.Is(err, os.ErrNotExist) {
		return []Finding{
			{Level: LevelError, Harness: "claude-code", Message: "settings file missing; run vesta clients sync"},
			reachFinding("claude-code", s),
		}, nil
	}
	if err != nil {
		return nil, err
	}
	var out []Finding
	// Compared as generic JSON, like Sync (which rewrites the whole file): a key added by hand is drift.
	var valid any
	if err := json.Unmarshal(data, &valid); err != nil {
		return nil, fmt.Errorf("%s: %w", c.path(), err)
	}
	if sameJSON(data, want) {
		out = append(out, Finding{Level: LevelOK, Harness: "claude-code", Message: "settings match the host config"})
	} else {
		out = append(out, Finding{Level: LevelError, Harness: "claude-code", Message: "the settings file differs from the host config; run vesta clients sync"})
	}
	info, err := os.Stat(c.path())
	if err != nil {
		return nil, err
	}
	if info.Mode().Perm() != 0o600 {
		out = append(out, Finding{Level: LevelWarn, Harness: "claude-code", Message: fmt.Sprintf("settings file mode %o, want 600", info.Mode().Perm())})
	}
	out = append(out, reachFinding("claude-code", s))
	return out, nil
}
