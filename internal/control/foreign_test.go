package control

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/vestahq/vesta/internal/config"
	"github.com/vestahq/vesta/internal/telemetry"
	"github.com/vestahq/vesta/internal/units"
)

func foreignDeps(t *testing.T) Deps {
	t.Helper()
	st, err := telemetry.Open(t.TempDir() + "/telemetry.db")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	return Deps{Host: config.Host{Name: "gpu-a"}, Store: st}
}

func addOther(t *testing.T, d Deps, at time.Time, other uint64) {
	t.Helper()
	if err := d.Store.AddSample(telemetry.Sample{At: at, Host: "gpu-a", Deployment: "m", VRAMUsed: 10*units.GiB + other,
		VRAMTotal: 32 * units.GiB, DeploymentVRAM: 10 * units.GiB}); err != nil {
		t.Fatal(err)
	}
}

var fakeHolders = &Foreign{Holders: func(context.Context) ([]telemetry.Holder, error) {
	return []telemetry.Holder{{PID: 1, Name: "gnome-shell", Bytes: 16 * units.GiB}, {PID: 2, Name: "a", Bytes: 1}, {PID: 3, Name: "b", Bytes: 1},
		{PID: 4, Name: "c", Bytes: 1}}, nil
}}

// Memory other processes hold that grew by 2 GiB over a day is a warning, with the top holders named.
func TestForeignWarnsWhenOtherProcessesKeepGrowing(t *testing.T) {
	d := foreignDeps(t)
	now := time.Now()
	addOther(t, d, now.Add(-24*time.Hour), 1*units.GiB)
	addOther(t, d, now.Add(-time.Second), 3*units.GiB+units.GiB/2)
	v := fakeHolders.View(context.Background(), d)
	if v == nil {
		t.Fatal("no warning for 2.5 GiB of growth")
	}
	if v.Grew != 5*units.GiB/2 || v.Held != 7*units.GiB/2 || len(v.Holders) != 3 || v.Holders[0].Name != "gnome-shell" {
		t.Fatalf("view %+v; want held 3.5 GiB, grew 2.5 GiB, the 3 largest holders", v)
	}
	if s := v.Summary(); !strings.Contains(s, "gnome-shell 16.0 GiB") || !strings.Contains(s, "2.5 GiB more than 24h ago") {
		t.Fatalf("summary %q", s)
	}
}

func TestForeignIsQuietWhenTheGrowthIsSmall(t *testing.T) {
	d := foreignDeps(t)
	now := time.Now()
	addOther(t, d, now.Add(-24*time.Hour), 1*units.GiB)
	addOther(t, d, now.Add(-time.Second), 2*units.GiB)
	if v := fakeHolders.View(context.Background(), d); v != nil {
		t.Fatalf("warning %+v for 1 GiB of growth", v)
	}
}

// A refused start of a recipe that ran here is a warning with no growth: it "used to fit"; one that never ran is not.
func TestForeignWarnsWhenARecipeThatRanIsRefusedForTheCard(t *testing.T) {
	d := foreignDeps(t)
	now := time.Now()
	addOther(t, d, now.Add(-time.Second), 6*units.GiB)
	fail := func(recipe string) {
		if err := d.Store.AddEvent(telemetry.Event{At: now.Add(-time.Minute), Host: "gpu-a", Recipe: recipe, Kind: telemetry.KindFailed, Cause: "card"}); err != nil {
			t.Fatal(err)
		}
	}
	fail("card/new")
	if v := fakeHolders.View(context.Background(), d); v != nil {
		t.Fatalf("warning %+v for a recipe that never ran", v)
	}
	if err := d.Store.AddEvent(telemetry.Event{At: now.Add(-48 * time.Hour), Host: "gpu-a", Recipe: "card/old", Kind: telemetry.KindReady}); err != nil {
		t.Fatal(err)
	}
	fail("card/old")
	v := fakeHolders.View(context.Background(), d)
	if v == nil || len(v.Blocked) != 1 || v.Blocked[0] != "card/old" {
		t.Fatalf("view %+v, want card/old blocked", v)
	}
}
