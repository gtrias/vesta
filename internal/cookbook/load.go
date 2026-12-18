package cookbook

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/vestahq/vesta/internal/strictjson"
)

// Load reads a Registry-shaped directory. source marks each recipe: "cookbook", or the name of the Registry dir is.
// A missing path means empty: missing directories and vesta/ files yield empty maps.
// launches/ and engines/ hold the same kinds of file: one with a "defaults" object is a template Profile, any other a
// frozen Launch. engines/ is read last, so it wins an id both directories use, as lab.py's profile_file prefers it.
func Load(dir, source string) (*Catalog, error) {
	c := &Catalog{
		Cards:    map[string]Card{},
		Launches: map[string]Launch{},
		Profiles: map[string]Profile{},
		Aliases:  map[string]string{},
		Dialects: map[string]string{},
		Models:   map[string]map[string]any{},
	}
	err := forEachJSON(filepath.Join(dir, "cards"), func(p string, b []byte) error {
		var card Card
		if err := json.Unmarshal(b, &card); err != nil {
			return fmt.Errorf("%s: %w", p, err)
		}
		c.Cards[card.ID] = card
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("cards: %w", err)
	}
	for _, sub := range []string{"launches", "engines"} {
		err = forEachJSON(filepath.Join(dir, sub), func(p string, b []byte) error {
			if err := c.addLaunchFile(b); err != nil {
				return fmt.Errorf("%s: %w", p, err)
			}
			return nil
		})
		if err != nil {
			return nil, fmt.Errorf("%s: %w", sub, err)
		}
	}
	for _, sub := range []struct {
		dir   string
		draft bool
	}{{"recipes", false}, {"drafts", true}} {
		err := forEachJSON(filepath.Join(dir, sub.dir), func(p string, b []byte) error {
			var r Recipe
			dec := json.NewDecoder(bytes.NewReader(b))
			dec.UseNumber()
			if err := dec.Decode(&r); err != nil {
				return fmt.Errorf("%s: %w", p, err)
			}
			rel, err := filepath.Rel(dir, p)
			if err != nil {
				return err
			}
			r.ID = filepath.Base(filepath.Dir(p)) + "/" + strings.TrimSuffix(filepath.Base(p), ".json")
			r.Draft = sub.draft
			r.Source = source
			r.Path = filepath.ToSlash(rel)
			c.Recipes = append(c.Recipes, r)
			return nil
		})
		if err != nil {
			return nil, fmt.Errorf("%s: %w", sub.dir, err)
		}
	}
	var models struct {
		Models map[string]map[string]any `json:"models"`
	}
	if err := readJSONFile(filepath.Join(dir, "models.json"), &models); err != nil {
		return nil, fmt.Errorf("models.json: %w", err)
	}
	c.Models = models.Models
	if c.Models == nil {
		c.Models = map[string]map[string]any{}
	}
	if err := readVestaFile(dir, "aliases.json", &c.Aliases); err != nil {
		return nil, err
	}
	if err := readVestaFile(dir, "dialects.json", &c.Dialects); err != nil {
		return nil, err
	}
	var def struct {
		Alias string `json:"alias"`
	}
	if err := readVestaFile(dir, "default.json", &def); err != nil {
		return nil, err
	}
	c.Default = def.Alias
	if err := readVestaFile(dir, "groups.json", &c.Groups); err != nil {
		return nil, err
	}
	if err := readVestaFile(dir, "pools.json", &c.Pools); err != nil {
		return nil, err
	}
	if err := readVestaFile(dir, "plans.json", &c.Plans); err != nil {
		return nil, err
	}
	if err := readVestaFile(dir, "pace.json", &c.Pace); err != nil {
		return nil, err
	}
	c.refusePace()
	if err := readVestaFile(dir, "roles.json", &c.Roles); err != nil {
		return nil, err
	}
	return c, nil
}

// addLaunchFile adds one launches/ or engines/ file: a template Profile when it has a "defaults" object, else a frozen
// Launch. It replaces an entry of either kind with the same id.
func (c *Catalog) addLaunchFile(b []byte) error {
	var probe struct {
		Defaults map[string]any `json:"defaults"`
	}
	if err := json.Unmarshal(b, &probe); err != nil {
		return err
	}
	if probe.Defaults != nil {
		p, err := parseProfile(b)
		if err != nil {
			return err
		}
		if p.ID == "" {
			return errors.New("launch id is required")
		}
		delete(c.Launches, p.ID)
		c.Profiles[p.ID] = p
		return nil
	}
	l, err := parseLaunch(b)
	if err != nil {
		return err
	}
	if l.ID == "" {
		return errors.New("launch id is required")
	}
	delete(c.Profiles, l.ID)
	c.Launches[l.ID] = l
	return nil
}

// parseLaunch decodes a launch twice: into the struct, and into Raw with numbers kept as json.Number
// so Pin can reproduce Python's rendering.
func parseLaunch(b []byte) (Launch, error) {
	var l Launch
	if err := json.Unmarshal(b, &l); err != nil {
		return Launch{}, err
	}
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.UseNumber()
	if err := dec.Decode(&l.Raw); err != nil {
		return Launch{}, err
	}
	l.adoptRegistryArchive()
	return l, nil
}

// forEachJSON calls fn for every *.json file under dir, in lexical order. A missing dir is not an error.
func forEachJSON(dir string, fn func(path string, b []byte) error) error {
	err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() || filepath.Ext(p) != ".json" {
			return nil
		}
		b, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		return fn(p, b)
	})
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	return err
}

// readJSONFile decodes p into v, ignoring keys v does not have. A missing file leaves v untouched. Only models.json,
// the Registry's file, is read this way: its entries are open maps and the Registry may add keys Vesta has no use for.
func readJSONFile(p string, v any) error {
	b, err := os.ReadFile(p)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	return json.Unmarshal(b, v)
}

// readVestaFile decodes vesta/name of the Cookbook at dir into v. A missing file leaves v untouched. A key v does
// not have is an error naming the file and the key: Vesta owns these files, so a misspelt key ("harnesess") would
// otherwise be ignored and turn its feature off without a word.
func readVestaFile(dir, name string, v any) error {
	p := filepath.Join(dir, "vesta", name)
	b, err := os.ReadFile(p)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if err := strictjson.Decode(b, v); err != nil {
		return fmt.Errorf("%s: %w", p, err)
	}
	return nil
}
