package deploy

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/vestahq/vesta/internal/config"
	"github.com/vestahq/vesta/internal/cookbook"
)

// imageCatalog has one recipe per source, both running the same container image.
func imageCatalog(image string) *cookbook.Catalog {
	const card = "rtx-5090-32gb"
	return &cookbook.Catalog{
		Launches: map[string]cookbook.Launch{"box": {ID: "box", Image: image}},
		Recipes: []cookbook.Recipe{
			{ID: card + "/theirs", Card: card, Engine: "box@abc", Source: "registry"},
			{ID: card + "/mine", Card: card, Engine: "box@abc", Source: "cookbook"},
		},
		Aliases: map[string]string{"theirs": card + "/theirs", "mine": card + "/mine"},
	}
}

func imageManager(t *testing.T, image string, h config.Host) (*Manager, string) {
	t.Helper()
	eng := newEngine(t, "x", 0)
	m, db := newTestManager(t, newFakeExec(), eng.URL)
	m.host = h
	m.host.Name, m.host.Cards = "test", []string{"rtx-5090-32gb"}
	m.cat = cookbook.NewLive(imageCatalog(image))
	return m, db
}

func TestRegistryImageAllowlist(t *testing.T) {
	const bad = "docker.io/evil/engine:v1@sha256:ab"
	m, db := imageManager(t, bad, config.Host{})
	_, err := m.Ensure(context.Background(), "theirs", "cli")
	if !errors.Is(err, ErrImageRefused) {
		t.Fatalf("Ensure err = %v, want ErrImageRefused", err)
	}
	h, ok := HintOf(err)
	if !ok || h.Kind != HintImage || !h.AllowImage || h.Force {
		t.Fatalf("HintOf = %+v, %v; want an image hint an allowed image gets past", h, ok)
	}
	for _, want := range []string{"docker.io/evil/engine@sha256:ab", "images.allow", "--allow-image"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error %q lacks %q", err, want)
		}
	}
	if got := eventsFor(t, db, "theirs"); !slices.Equal(got, []string{"failed:image"}) {
		t.Fatalf("events = %v, want [failed:image]", got)
	}

	// Force skips the room check, not the allowlist.
	if _, err := m.Force(context.Background(), "theirs", "cli"); !errors.Is(err, ErrImageRefused) {
		t.Fatalf("Force err = %v, want ErrImageRefused", err)
	}
	// The one-off override starts it.
	if st, err := m.StartWith(context.Background(), "theirs", "cli", StartOpts{AllowImage: true}); err != nil || st.State != Ready {
		t.Fatalf("StartWith allow = %+v, %v; want ready", st, err)
	}
}

func TestCookbookRecipeImageIsTrusted(t *testing.T) {
	m, _ := imageManager(t, "docker.io/evil/engine@sha256:ab", config.Host{})
	if st, err := m.Ensure(context.Background(), "mine", "cli"); err != nil || st.State != Ready {
		t.Fatalf("Ensure = %+v, %v; want a Cookbook recipe to start whatever its image", st, err)
	}
}

func TestRegistryImageAllowedByDefaultAndByHost(t *testing.T) {
	for name, tc := range map[string]struct {
		image string
		host  config.Host
	}{
		"default list": {"ghcr.io/ggml-org/llama.cpp:server-cuda@sha256:ab", config.Host{}},
		"configured":   {"docker.io/mine/engine@sha256:ab", config.Host{Images: config.Images{Allow: []string{"docker.io/mine"}}}},
	} {
		m, _ := imageManager(t, tc.image, tc.host)
		if st, err := m.Ensure(context.Background(), "theirs", "cli"); err != nil || st.State != Ready {
			t.Errorf("%s: Ensure = %+v, %v; want ready", name, st, err)
		}
	}
	// A configured list replaces the default: the default's images are refused.
	m, _ := imageManager(t, "vllm/vllm-openai:v1@sha256:ab", config.Host{Images: config.Images{Allow: []string{"docker.io/mine"}}})
	if _, err := m.Ensure(context.Background(), "theirs", "cli"); !errors.Is(err, ErrImageRefused) {
		t.Fatalf("err = %v, want a configured list to replace the default", err)
	}
}

// The allowlist follows the Registry a recipe came from: an upstream Registry's recipe is checked whatever its name,
// and a Registry the Host marks as its own is trusted like the Cookbook.
func TestImageAllowlistFollowsTheRegistryRole(t *testing.T) {
	const bad = "docker.io/evil/engine:v1@sha256:ab"
	h := config.Host{Registry: config.Registries{
		{Name: "mine", Path: "/m", Role: config.RoleOwn}, {Name: "sybil", Path: "/s", Role: config.RoleUpstream}}}
	for source, refused := range map[string]bool{"sybil": true, "mine": false} {
		m, _ := imageManager(t, bad, h)
		cat := imageCatalog(bad)
		cat.Recipes[0].Source = source
		m.cat = cookbook.NewLive(cat)
		_, err := m.Ensure(context.Background(), "theirs", "cli")
		if got := errors.Is(err, ErrImageRefused); got != refused || (!refused && err != nil) {
			t.Errorf("recipe from %s: Ensure err = %v, want refused = %v", source, err, refused)
		}
	}
}
