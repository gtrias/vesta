package nvml

import "testing"

const procVersion = "NVRM version: NVIDIA UNIX x86_64 Kernel Module  620.70  Tue Dec  2 18:44:03 UTC 2026\nGCC version:  gcc version 15.2.1\n"

const mismatch = "nvidia-smi: exit status 18: Failed to initialize NVML: Driver/library version mismatch\nNVML library version: 620.85"

func TestClassifyNamesBothVersionsOfAMismatch(t *testing.T) {
	p, ok := Classify(mismatch, procVersion)
	if !ok || p.Module != "620.70" || p.Libs != "620.85" || !p.Mismatch() {
		t.Fatalf("Classify = %+v, %v; want module 620.70, libraries 620.85", p, ok)
	}
	want := "the driver and its libraries are two versions (kernel module 620.70, libraries 620.85): reboot, or reload the nvidia module"
	if got := p.Reason(); got != want {
		t.Fatalf("Reason = %q, want %q", got, want)
	}
}

func TestModuleVersionOfTheOpenModule(t *testing.T) {
	open := "NVRM version: NVIDIA UNIX Open Kernel Module for x86_64  615.71.09  Release Build  (root@)  \nGCC version:  gcc version 16.2.1\n"
	if got := ModuleVersion(open); got != "615.71.09" {
		t.Fatalf("ModuleVersion = %q, want 615.71.09", got)
	}
	if got := ModuleVersion(""); got != "" {
		t.Fatalf("ModuleVersion of nothing = %q", got)
	}
}

func TestClassifyKnowsWhatItDoesNotKnow(t *testing.T) {
	p, ok := Classify("Failed to initialize NVML: Driver/library version mismatch", "")
	if !ok || p.Module != "" || p.Libs != "" || p.Mismatch() {
		t.Fatalf("Classify without versions = %+v, %v", p, ok)
	}
	if p.Detail() != "the driver and its libraries are two versions" {
		t.Fatalf("Detail = %q", p.Detail())
	}
}

func TestClassifyOtherCauses(t *testing.T) {
	for text, what := range map[string]string{
		"NVIDIA-SMI has failed because it couldn't communicate with the NVIDIA driver. Make sure that the latest NVIDIA driver is installed and running.": "nvidia-smi cannot reach the driver",
		"Failed to initialize NVML: Unknown Error": "NVML does not start",
	} {
		if p, ok := Classify(text, procVersion); !ok || p.What != what {
			t.Errorf("Classify(%q) = %+v, %v; want %q", text, p, ok, what)
		}
	}
	for _, text := range []string{"", "Unable to determine the device handle for GPU 0000:01:00.0: Unknown Error", "No devices were found", "signal: killed"} {
		if _, ok := Classify(text, procVersion); ok {
			t.Errorf("Classify(%q) claimed a problem that is not NVML's", text)
		}
	}
}
