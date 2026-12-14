package telemetry

import (
	"context"
	"errors"
	"testing"
)

// Hand-written fixtures; the borrowed-MacBook session replaces them with recorded ones.
const ioregFixture = `+-o AGXAcceleratorG14X  <class AGXAcceleratorG14X, id 0x1000005a2>
    {
      "IOClass" = "AGXAcceleratorG14X"
      "PerformanceStatistics" = {"Alloc system memory"=3221225472,"In use system memory"=2147483648,"Device Utilization %"=37,"Renderer Utilization %"=30}
    }
`

const vmStatFixture = `Mach Virtual Memory Statistics: (page size of 16384 bytes)
Pages free:                               1000.
Pages active:                            50000.
Pages inactive:                           3000.
Pages speculative:                         500.
Pages purgeable:                           500.
`

func TestParseIOReg(t *testing.T) {
	st, err := parseIOReg(ioregFixture)
	if err != nil {
		t.Fatal(err)
	}
	if st.inUse != 2<<30 || st.alloc != 3<<30 || st.utilPct != 37 {
		t.Fatalf("got %+v", st)
	}
	for _, bad := range []string{"", `"PerformanceStatistics" = {"Device Utilization %"=1}`} {
		if _, err := parseIOReg(bad); err == nil {
			t.Errorf("parseIOReg(%q) succeeded", bad)
		}
	}
}

func TestParseMacmon(t *testing.T) {
	s, err := parseMacmon(`{"gpu_active_ratio":0.5,"gpu_power":4.25,"temp":{"gpu_temp_avg":51.5}}`)
	if err != nil || s != (macmonSample{50, 4.25, 51.5}) {
		t.Fatalf("got %+v, %v", s, err)
	}
	s, err = parseMacmon(`{"gpu_usage":[1200,0.25]}`)
	if err != nil || s.utilPct != 25 || s.powerW != 0 {
		t.Fatalf("got %+v, %v", s, err)
	}
	if _, err := parseMacmon("not json"); err == nil {
		t.Fatal("want an error")
	}
}

func TestParseDarwinRAM(t *testing.T) {
	used, total, err := parseDarwinRAM("17179869184\n", vmStatFixture)
	if err != nil {
		t.Fatal(err)
	}
	if want := uint64(17179869184 - 5000*16384); used != want || total != 17179869184 {
		t.Fatalf("used %d total %d, want used %d", used, total, want)
	}
	if _, _, err := parseDarwinRAM("17179869184", "Pages free: 1."); err == nil {
		t.Error("vm_stat without a page size succeeded")
	}
}

func TestMetalSourceReadsWithoutMacmon(t *testing.T) {
	m := &metalSource{
		run: func(_ context.Context, name string, _ ...string) (string, error) {
			if name == "ioreg" {
				return ioregFixture, nil
			}
			return "", errors.New("not installed")
		},
		macmon: newMacmonStream(),
		limit:  func() uint64 { return 10 << 30 },
	}
	got, err := m.Read(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	want := Reading{VRAMUsed: 2 << 30, VRAMTotal: 10 << 30, UtilPct: 37}
	if len(got) != 1 || got[0] != want {
		t.Fatalf("got %+v, want %+v", got, want)
	}
}

func TestMetalSourceMacmonOverridesUtil(t *testing.T) {
	m := &metalSource{
		run: func(_ context.Context, name string, _ ...string) (string, error) {
			if name == "ioreg" {
				return ioregFixture, nil
			}
			return `{"gpu_active_ratio":0.9,"gpu_power":12,"temp":{"gpu_temp_avg":60}}` + "\n", nil
		},
		macmon: newMacmonStream(),
		limit:  func() uint64 { return 0 },
	}
	got, _ := m.Read(context.Background())
	if got[0].UtilPct != 90 || got[0].PowerW != 12 || got[0].TempC != 60 {
		t.Fatalf("got %+v", got[0])
	}
}

// The Sampler runs on every OS against a fake GPUSource: no lost-card tracking, and its RAM read.
func TestSamplerWithFakeSource(t *testing.T) {
	st := openTestStore(t)
	s := NewSampler(st, "mac", nil, func() string { return "" })
	s.src, s.trackLost = fakeSource{{VRAMUsed: 1 << 30, VRAMTotal: 8 << 30, UtilPct: 5}}, false
	s.hostRAM = func() (uint64, uint64, error) { return 4 << 30, 16 << 30, nil }
	if tried, err := s.tick(context.Background()); !tried || err != nil {
		t.Fatalf("tick = %v, %v", tried, err)
	}
	var vramTotal, ramTotal, gpu uint64
	if err := st.db.QueryRow(`SELECT vram_total, ram_total, gpu FROM samples`).Scan(&vramTotal, &ramTotal, &gpu); err != nil {
		t.Fatal(err)
	}
	if vramTotal != 8<<30 || ramTotal != 16<<30 || gpu != 0 {
		t.Fatalf("sample: vram_total %d ram_total %d gpu %d", vramTotal, ramTotal, gpu)
	}
}

type fakeSource []Reading

func (f fakeSource) Read(context.Context) ([]Reading, error) { return f, nil }
func (f fakeSource) Close() error                            { return nil }
