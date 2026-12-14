package telemetry

import (
	"reflect"
	"runtime"
	"testing"
)

const gpuFixture = "0, 0000:03:00.0, 31618, 32607, 99, 450.86, 66.91\n1, 0000:04:00.0, 1024, 32607, 0, [N/A], 40\n"

const meminfoFixture = `MemTotal:       65804872 kB
MemFree:         1000000 kB
MemAvailable:   40000000 kB
Buffers:          200000 kB
`

func TestParseGPUCSV(t *testing.T) {
	gpus, err := parseGPUCSV(gpuFixture)
	if err != nil {
		t.Fatal(err)
	}
	want := []gpuReading{
		{Index: 0, BusID: "0000:03:00.0", VRAMUsed: 31618 << 20, VRAMTotal: 32607 << 20, UtilPct: 99, PowerW: 450.86, TempC: 66.91},
		// "[N/A]" power reads as 0, meaning unknown.
		{Index: 1, BusID: "0000:04:00.0", VRAMUsed: 1024 << 20, VRAMTotal: 32607 << 20, UtilPct: 0, PowerW: 0, TempC: 40},
	}
	if !reflect.DeepEqual(gpus, want) {
		t.Fatalf("parseGPUCSV = %+v\nwant %+v", gpus, want)
	}
}

func TestParseGPUCSVRejectsBadOutput(t *testing.T) {
	for _, out := range []string{
		"",                                   // no GPUs
		"0, 0000:03:00.0, 1, 2\n",            // too few fields
		"x, 0000:03:00.0, 1, 2, 3, 4, 5\n",   // index not a number
		"0, 0000:03:00.0, abc, 2, 3, 4, 5\n", // memory not a number
	} {
		if _, err := parseGPUCSV(out); err == nil {
			t.Errorf("parseGPUCSV(%q) succeeded, want an error", out)
		}
	}
}

func TestParseMeminfo(t *testing.T) {
	used, total, err := parseMeminfo(meminfoFixture)
	if err != nil {
		t.Fatal(err)
	}
	if total != 65804872*1024 {
		t.Errorf("total = %d, want %d", total, 65804872*1024)
	}
	if used != (65804872-40000000)*1024 {
		t.Errorf("used = %d, want %d", used, (65804872-40000000)*1024)
	}
}

func TestParseMeminfoRequiresTotalAndAvailable(t *testing.T) {
	if _, _, err := parseMeminfo("MemTotal:  100 kB\n"); err == nil {
		t.Fatal("parseMeminfo without MemAvailable succeeded, want an error")
	}
}

func TestReadProcMeminfo(t *testing.T) {
	if runtime.GOOS == "darwin" {
		t.Skip("darwin: there is no /proc/meminfo (macOS Host, slice 3)")
	}
	out, err := readProcMeminfo()
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := parseMeminfo(out); err != nil {
		t.Fatalf("the real /proc/meminfo does not parse: %v", err)
	}
}
