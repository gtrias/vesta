package roles

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"gopkg.in/yaml.v3"

	"github.com/vestahq/vesta/internal/clients"
)

// Homes are where the Harnesses whose Roles Vesta reads keep their config.
// They are clients.Homes (omp's and Codex's resolve once, there) and Claude Code's.
type Homes struct {
	clients.Homes
	Claude string // Claude Code's: $CLAUDE_CONFIG_DIR, else ~/.claude
}

// ResolveHomes returns this user's Harness directories.
func ResolveHomes() (Homes, error) {
	hs, err := clients.ResolveHomes()
	if err != nil {
		return Homes{}, err
	}
	claude := os.Getenv("CLAUDE_CONFIG_DIR")
	if claude == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return Homes{}, err
		}
		claude = filepath.Join(home, ".claude")
	}
	return Homes{Homes: hs, Claude: claude}, nil
}

// Current reads the model each Role uses now, Harness -> Role -> model, from files it only reads: omp's modelRoles in
// config.yml (without the ":selector"), Claude Code's ANTHROPIC_DEFAULT_{OPUS,SONNET,HAIKU}_MODEL in settings.json's
// env, and Codex's top-level model in config.toml. A Harness with no config file has no entry; one whose file cannot
// be read or parsed gives an error naming it and no entry.
func Current(h Homes) (map[string]map[string]string, []error) {
	out := map[string]map[string]string{}
	var errs []error
	for name, read := range map[string]func() (map[string]string, error){
		"omp":         func() (map[string]string, error) { return ompRoles(filepath.Join(h.Omp, "config.yml")) },
		"claude-code": func() (map[string]string, error) { return claudeRoles(filepath.Join(h.Claude, "settings.json")) },
		"codex":       func() (map[string]string, error) { return codexRoles(filepath.Join(h.Codex, "config.toml")) },
	} {
		roles, err := read()
		switch {
		case errors.Is(err, fs.ErrNotExist):
		case err != nil:
			errs = append(errs, fmt.Errorf("%s: %w", name, err))
		default:
			out[name] = roles
		}
	}
	return out, errs
}

func ompRoles(path string) (map[string]string, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var cfg struct {
		ModelRoles map[string]any `yaml:"modelRoles"`
	}
	if err := yaml.Unmarshal(b, &cfg); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	out := map[string]string{}
	for role, v := range cfg.ModelRoles {
		if ref, ok := v.(string); ok {
			out[role] = ompModel(ref)
		}
	}
	return out, nil
}

func claudeRoles(path string) (map[string]string, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var s struct {
		Env map[string]string `json:"env"`
	}
	if err := json.Unmarshal(b, &s); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	out := map[string]string{}
	for _, role := range []string{"opus", "sonnet", "haiku"} {
		if m := s.Env["ANTHROPIC_DEFAULT_"+strings.ToUpper(role)+"_MODEL"]; m != "" {
			out[role] = m
		}
	}
	return out, nil
}

// codexModel matches a top-level model = "..." line of config.toml.
var codexModel = regexp.MustCompile(`^\s*model\s*=\s*"([^"]*)"`)

// codexRoles reads the model key before config.toml's first table, its top level.
func codexRoles(path string) (map[string]string, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	out := map[string]string{}
	sc := bufio.NewScanner(bytes.NewReader(b))
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if strings.HasPrefix(line, "[") {
			break
		}
		if m := codexModel.FindStringSubmatch(line); m != nil {
			out["model"] = m[1]
		}
	}
	return out, sc.Err()
}
