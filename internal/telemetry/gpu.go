package telemetry

import (
	"context"
	"encoding/csv"
	"errors"
	"fmt"
	"os"
	"runtime"
	"strconv"
	"strings"
)

// gpuFieldNames are the nvidia-smi query fields, in CSV column order. The bus id names a card across restarts,
// where the index can shift when a card is missing.
var gpuFieldNames = []string{"index", "pci.bus_id", "memory.used", "memory.total", "utilization.gpu", "power.draw", "temperature.gpu"}

// gpuQueryArg is the --query-gpu flag for gpuFieldNames.
var gpuQueryArg = "--query-gpu=" + strings.Join(gpuFieldNames, ",")

// Reading is one GPU from one read of a GPUSource, with memory in bytes.
type Reading struct {
	Index     int
	BusID     string // PCI bus id, e.g. 0000:01:00.0
	VRAMUsed  uint64
	VRAMTotal uint64
	UtilPct   float64
	PowerW    float64
	TempC     float64
}

// parseGPUCSV reads the output of `nvidia-smi <gpuQueryArg> --format=csv,noheader,nounits`. Memory is in MiB.
func parseGPUCSV(out string) ([]Reading, error) {
	r := csv.NewReader(strings.NewReader(out))
	r.FieldsPerRecord = len(gpuFieldNames)
	r.TrimLeadingSpace = true
	records, err := r.ReadAll()
	if err != nil {
		return nil, fmt.Errorf("nvidia-smi output: %w", err)
	}
	if len(records) == 0 {
		return nil, errors.New("nvidia-smi reported no GPUs")
	}
	gpus := make([]Reading, 0, len(records))
	for _, rec := range records {
		idx, err := parseNum(rec[0])
		if err != nil {
			return nil, fmt.Errorf("nvidia-smi %s %q: %w", gpuFieldNames[0], rec[0], err)
		}
		var v [5]float64 // one per numeric field after index and bus id
		for i, field := range rec[2:] {
			x, err := parseNum(field)
			if err != nil {
				return nil, fmt.Errorf("nvidia-smi %s %q: %w", gpuFieldNames[i+2], field, err)
			}
			v[i] = x
		}
		gpus = append(gpus, Reading{
			Index:     int(idx),
			BusID:     strings.TrimSpace(rec[1]),
			VRAMUsed:  mib(v[0]),
			VRAMTotal: mib(v[1]),
			UtilPct:   v[2],
			PowerW:    v[3],
			TempC:     v[4],
		})
	}
	return gpus, nil
}

// parseNum reads one nvidia-smi field. A value the driver cannot report comes as a bracketed word such as "[N/A]" or
// "[Not Supported]"; it reads as 0.
func parseNum(s string) (float64, error) {
	s = strings.TrimSpace(s)
	if strings.HasPrefix(s, "[") {
		return 0, nil
	}
	return strconv.ParseFloat(s, 64)
}

// mib converts a MiB count from nvidia-smi to bytes.
func mib(v float64) uint64 {
	return uint64(v) * (1 << 20)
}

// GPUSource reads the Host's GPUs. A Linux Host's is the nvidia-smi stream, a Mac's the metal source. A source with a
// cheaper way to read while a Deployment is active implements SetActive(bool).
type GPUSource interface {
	Read(ctx context.Context) ([]Reading, error)
	Close() error
}

// activeSetter is the optional part of a GPUSource that follows whether a Deployment is active.
type activeSetter interface{ SetActive(bool) }

// readProcMeminfo returns the text of /proc/meminfo.
func readProcMeminfo() (string, error) {
	b, err := os.ReadFile("/proc/meminfo")
	return string(b), err
}

// HostRAM returns this machine's RAM in use and its total, in bytes: from /proc/meminfo, and on darwin from sysctl and
// vm_stat.
func HostRAM() (used, total uint64, err error) {
	if runtime.GOOS == "darwin" {
		return darwinRAM(context.Background(), runTool)
	}
	s, err := readProcMeminfo()
	if err != nil {
		return 0, 0, err
	}
	return parseMeminfo(s)
}

// parseMeminfo reads MemTotal and MemAvailable (values in kB) from /proc/meminfo text. used is total minus available.
func parseMeminfo(s string) (used, total uint64, err error) {
	var avail uint64
	var haveTotal, haveAvail bool
	for _, line := range strings.Split(s, "\n") {
		name, rest, ok := strings.Cut(line, ":")
		if !ok || (name != "MemTotal" && name != "MemAvailable") {
			continue
		}
		fields := strings.Fields(rest)
		if len(fields) != 2 || fields[1] != "kB" {
			return 0, 0, fmt.Errorf("meminfo %s: unexpected %q", name, rest)
		}
		kb, err := strconv.ParseUint(fields[0], 10, 64)
		if err != nil {
			return 0, 0, fmt.Errorf("meminfo %s: %w", name, err)
		}
		if name == "MemTotal" {
			total, haveTotal = kb*1024, true
		} else {
			avail, haveAvail = kb*1024, true
		}
	}
	if !haveTotal || !haveAvail {
		return 0, 0, errors.New("meminfo: MemTotal or MemAvailable missing")
	}
	if avail > total {
		return 0, 0, errors.New("meminfo: MemAvailable above MemTotal")
	}
	return total - avail, total, nil
}
