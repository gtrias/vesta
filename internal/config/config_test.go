package config

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func writeHost(t *testing.T, body string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "host.json")
	if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestLoadReadsHost(t *testing.T) {
	p := writeHost(t, `{
  "name": "alpaca",
  "cards": ["rtx-5090-32gb"],
  "cookbook": "/cb",
  "registry": "/reg",
  "store": "/store",
  "adopted": {"org/m@abc": "/adopted"},
  "listen": ["127.0.0.1:7700"],
  "berth": {"bin": "/bin/berth", "socket": ""}
}`)
	h, err := Load(p)
	if err != nil {
		t.Fatal(err)
	}
	if h.Name != "alpaca" || h.Cookbook != "/cb" || h.Adopted["org/m@abc"] != "/adopted" ||
		h.Berth.Bin != "/bin/berth" || len(h.Listen) != 1 || h.Store != "/store" || h.Registry != "/reg" {
		t.Fatalf("unexpected host: %+v", h)
	}
}

func TestLoadRequiresNameCardsCookbookListen(t *testing.T) {
	missing := map[string]string{
		"name":     `{"cards":["c"],"cookbook":"/cb","listen":["x"]}`,
		"cards":    `{"name":"n","cookbook":"/cb","listen":["x"]}`,
		"cookbook": `{"name":"n","cards":["c"],"listen":["x"]}`,
		"listen":   `{"name":"n","cards":["c"],"cookbook":"/cb"}`,
	}
	for field, body := range missing {
		if _, err := Load(writeHost(t, body)); err == nil {
			t.Fatalf("missing %s: want error", field)
		}
	}
	if _, err := Load(writeHost(t, `{"name":"n","cards":["c"],"cookbook":"/cb","listen":["x"]}`)); err != nil {
		t.Fatal(err)
	}
}

func TestXDGOverrides(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", "/x/config")
	t.Setenv("XDG_STATE_HOME", "/x/state")
	t.Setenv("XDG_DATA_HOME", "/x/data")
	if got, want := ConfigDir(), "/x/config/vesta"; got != want {
		t.Fatalf("ConfigDir = %q, want %q", got, want)
	}
	if got, want := StateDir(), "/x/state/vesta"; got != want {
		t.Fatalf("StateDir = %q, want %q", got, want)
	}
	if got, want := DataDir(), "/x/data/vesta"; got != want {
		t.Fatalf("DataDir = %q, want %q", got, want)
	}
	if got, want := DefaultPath(), "/x/config/vesta/host.json"; got != want {
		t.Fatalf("DefaultPath = %q, want %q", got, want)
	}
}

func TestXDGFallbacksUnderHome(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", "")
	t.Setenv("XDG_STATE_HOME", "")
	t.Setenv("XDG_DATA_HOME", "")
	if got, want := ConfigDir(), filepath.Join(home, ".config", "vesta"); got != want {
		t.Fatalf("ConfigDir = %q, want %q", got, want)
	}
	if got, want := StateDir(), filepath.Join(home, ".local", "state", "vesta"); got != want {
		t.Fatalf("StateDir = %q, want %q", got, want)
	}
	if got, want := DataDir(), filepath.Join(home, ".local", "share", "vesta"); got != want {
		t.Fatalf("DataDir = %q, want %q", got, want)
	}
}

func TestLoadDefaultsStoreAndRegistryUnderDataDir(t *testing.T) {
	data := t.TempDir()
	t.Setenv("XDG_DATA_HOME", data)
	p := writeHost(t, `{"name":"n","cards":["c"],"cookbook":"/cb","listen":["x"]}`)
	h, err := Load(p)
	if err != nil {
		t.Fatal(err)
	}
	if want := filepath.Join(data, "vesta", "store"); h.Store != want {
		t.Fatalf("Store = %q, want %q", h.Store, want)
	}
	if want := filepath.Join(data, "vesta", "registry"); h.Registry != want {
		t.Fatalf("Registry = %q, want %q", h.Registry, want)
	}
}

const minimalFields = `"name":"n","cards":["c"],"cookbook":"/cb","listen":["x"]`

func TestLoadDefaultsWithoutTimingsOrPort(t *testing.T) {
	h, err := Load(writeHost(t, `{`+minimalFields+`}`))
	if err != nil {
		t.Fatal(err)
	}
	if h.ReadyTimeout() != 15*time.Minute || h.SwitchWait() != 10*time.Minute || h.BodyTimeout() != time.Minute ||
		h.HostPort() != 18200 {
		t.Fatalf("defaults: %v %v %v %d", h.ReadyTimeout(), h.SwitchWait(), h.BodyTimeout(), h.HostPort())
	}
}

func TestLoadReadsTimingsAndPort(t *testing.T) {
	h, err := Load(writeHost(t, `{`+minimalFields+`,"timings":{"ready_timeout":"45m","body_timeout":"2m30s"},"container_port":18250}`))
	if err != nil {
		t.Fatal(err)
	}
	if h.ReadyTimeout() != 45*time.Minute || h.BodyTimeout() != 150*time.Second || h.HostPort() != 18250 {
		t.Fatalf("got %v %v %d", h.ReadyTimeout(), h.BodyTimeout(), h.HostPort())
	}
	if h.SwitchWait() != DefaultSwitchWait {
		t.Fatalf("switch_wait = %v, want the default: only the set timings move", h.SwitchWait())
	}
}

func TestLoadRejectsBadTimingsAndPort(t *testing.T) {
	for body, want := range map[string]string{
		`"timings":{"ready_timeout":"soon"}`: `"soon" is not a duration`,
		`"timings":{"switch_wait":600}`:      "a duration is a string",
		`"timings":{"ready_timeout":"0s"}`:   "timings.ready_timeout is 0s; it must be longer than 0",
		`"timings":{"body_timeout":"-5s"}`:   "timings.body_timeout is -5s",
		`"container_port":70000`:             "container_port is 70000",
		`"container_port":-1`:                "container_port is -1",
		`"yield":["idol-demo"]`:              `yield has "idol-demo"`,
		`"yield":["-x.service"]`:             `yield has "-x.service"`,
		`"yield":["vesta.service"]`:          `yield has "vesta.service"`,
		`"sources":["hf","ipfs"]`:            `sources has "ipfs"`,
		`"sources":["hf","hf"]`:              `sources lists "hf" twice`,
		`"torrent":{"max_upload":"fast"}`:    `torrent.max_upload is "fast"`,
	} {
		_, err := Load(writeHost(t, `{`+minimalFields+`,`+body+`}`))
		if err == nil || !strings.Contains(err.Error(), want) || !strings.Contains(err.Error(), "host.json") {
			t.Errorf("%s: err = %v, want one naming host.json and %q", body, err, want)
		}
	}
}

func TestLoadMissingFileShowsMinimalExample(t *testing.T) {
	p := filepath.Join(t.TempDir(), "host.json")
	_, err := Load(p)
	if err == nil || !strings.Contains(err.Error(), p+" does not exist") {
		t.Fatalf("err = %v; want it to name the missing file", err)
	}
	// The example must itself load, or it teaches a file vesta refuses.
	var example string
	if _, after, ok := strings.Cut(err.Error(), ":\n"); ok {
		example = after
	}
	if _, err := Load(writeHost(t, example)); err != nil {
		t.Errorf("the example in the error does not load: %v\n%s", err, example)
	}
}

func TestLoadRefusesUnknownKeys(t *testing.T) {
	for body, key := range map[string]string{
		`"registy":"/x"`:                     "registy",
		`"timings":{"redy_timeout":"1m"}`:    "redy_timeout",
		`"berth":{"sock":"/run/berth.sock"}`: "sock",
	} {
		p := writeHost(t, `{`+minimalFields+`,`+body+`}`)
		_, err := Load(p)
		if err == nil || !strings.Contains(err.Error(), p) || !strings.Contains(err.Error(), `"`+key+`"`) {
			t.Errorf("%s: err = %v, want one naming %s and %q", body, err, p, key)
		}
	}
	if _, err := Load(writeHost(t, `{`+minimalFields+`} {}`)); err == nil {
		t.Error("data after the object loads")
	}
}

func TestLoadReadsYield(t *testing.T) {
	h, err := Load(writeHost(t, `{`+minimalFields+`,"yield":["idol-demo.service","gradio@7860.service"]}`))
	if err != nil {
		t.Fatal(err)
	}
	if len(h.Yield) != 2 || h.Yield[0] != "idol-demo.service" || h.Yield[1] != "gradio@7860.service" {
		t.Fatalf("Yield = %v", h.Yield)
	}
}

func TestLoadReadsWeightsSources(t *testing.T) {
	h, err := Load(writeHost(t, `{`+minimalFields+`}`))
	if err != nil || !slices.Equal(h.FetchSources(), []string{"hf"}) || h.Torrent.Aria2() != "aria2c" || h.Torrent.Upload() != "256K" || h.ServeWeights {
		t.Fatalf("defaults: %v, %+v", err, h)
	}
	h, err = Load(writeHost(t, `{`+minimalFields+`,"sources":["peers","hf","torrent"],"torrent":{"aria2c":"/opt/aria2c","max_upload":"1M"},"serve_weights":true}`))
	if err != nil || !slices.Equal(h.FetchSources(), []string{"peers", "hf", "torrent"}) || h.Torrent.Aria2() != "/opt/aria2c" || h.Torrent.Upload() != "1M" || !h.ServeWeights {
		t.Fatalf("set: %v, %+v", err, h)
	}
}

func TestImageAllowed(t *testing.T) {
	allow := []string{"ghcr.io/sybil-solutions", "vllm/vllm-openai", "reg:5000/team/"}
	for image, want := range map[string]bool{
		"ghcr.io/sybil-solutions/x:v1@sha256:ab":   true,
		"vllm/vllm-openai@sha256:ab":               true,
		"vllm/vllm-openai:latest":                  true,
		"reg:5000/team/engine:1":                   true,
		"ghcr.io/sybil-solutions-evil/x@sha256:ab": false,
		"vllm/vllm-openai-fork@sha256:ab":          false,
		"docker.io/evil/x":                         false,
	} {
		if got := ImageAllowed(image, allow); got != want {
			t.Errorf("ImageAllowed(%q) = %v, want %v", image, got, want)
		}
	}
	if ImageAllowed("vllm/vllm-openai", nil) {
		t.Error("an empty list allowed an image")
	}
}

func TestImagesAllowIsValidated(t *testing.T) {
	if err := (Host{Images: Images{Allow: []string{"ghcr.io/x", " "}}}).validate(); err == nil {
		t.Fatal("a blank images.allow entry was accepted")
	}
	if err := (Host{Images: Images{Allow: []string{}}}).validate(); err != nil {
		t.Fatalf("an empty allowlist is a choice: %v", err)
	}
}
