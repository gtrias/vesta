// Package nvml recognises the way nvidia-smi says the driver cannot be used at all: NVML does not start, so no card
// answers, though none fell off the bus. The usual cause is a driver package update: the kernel module that is loaded
// and the userspace libraries on disk are two versions, and only a reboot (or reloading the module) puts them back
// together. The sampler and `vesta host check` both read nvidia-smi's message through Classify.
package nvml

import (
	"os"
	"regexp"
	"strings"
)

// ProcVersion is the file the loaded kernel module describes itself in. A variable so the dev server can point it at a
// fixture.
var ProcVersion = "/proc/driver/nvidia/version"

// Fix is what to do about any Problem.
const Fix = "reboot, or reload the nvidia module"

// markers are the lowercased fragments of nvidia-smi's output that say NVML cannot start, with the words that name
// the problem in a Reason.
var markers = []struct{ text, what string }{
	{"driver/library version mismatch", "the driver and its libraries are two versions"},
	{"failed to initialize nvml", "NVML does not start"},
	{"couldn't communicate with the nvidia driver", "nvidia-smi cannot reach the driver"},
}

// Problem is what nvidia-smi's failure says. Module is the version of the loaded kernel module and Libs the version of
// the userspace NVML library; either is "" when unknown.
type Problem struct {
	What   string
	Module string
	Libs   string
}

// Detail is the problem with the versions it knows: "the driver and its libraries are two versions (kernel module
// 620.70, libraries 620.85)".
func (p Problem) Detail() string {
	s := p.What
	switch {
	case p.Module != "" && p.Libs != "":
		s += " (kernel module " + p.Module + ", libraries " + p.Libs + ")"
	case p.Module != "":
		s += " (kernel module " + p.Module + ")"
	case p.Libs != "":
		s += " (libraries " + p.Libs + ")"
	}
	return s
}

// Reason is Detail with the fix: "...(kernel module 620.70, libraries 620.85): reboot, or reload the nvidia module".
func (p Problem) Reason() string { return p.Detail() + ": " + Fix }

// Mismatch reports whether the module and the libraries are known and differ.
func (p Problem) Mismatch() bool { return p.Module != "" && p.Libs != "" && p.Module != p.Libs }

var (
	libsVersion   = regexp.MustCompile(`(?i)nvml library version:\s*(\S+)`)
	moduleVersion = regexp.MustCompile(`Kernel Module(?:\s+for\s+\S+)?\s+(\d\S*)`)
)

// Classify reads the text nvidia-smi printed (stdout, stderr, or the error built from them) and reports the Problem it
// names, or false when the text says something else. procVersion is the content of ProcVersion, "" when unread; it
// gives the loaded module's version, and the libraries' come from the NVML library version line nvidia-smi prints
// under a mismatch.
func Classify(text, procVersion string) (Problem, bool) {
	lower := strings.ToLower(text)
	for _, m := range markers {
		if !strings.Contains(lower, m.text) {
			continue
		}
		p := Problem{What: m.what, Module: ModuleVersion(procVersion)}
		if sub := libsVersion.FindStringSubmatch(text); sub != nil {
			p.Libs = sub[1]
		}
		return p, true
	}
	return Problem{}, false
}

// ModuleVersion is the loaded kernel module's version in the content of ProcVersion ("NVRM version: NVIDIA UNIX x86_64
// Kernel Module  620.70  Tue ...", or "NVIDIA UNIX Open Kernel Module for x86_64  615.71.09  Release Build" for the
// open module), or "".
func ModuleVersion(procVersion string) string {
	if sub := moduleVersion.FindStringSubmatch(procVersion); sub != nil {
		return sub[1]
	}
	return ""
}

// ReadProcVersion reads ProcVersion, or returns "" when the module is not loaded.
func ReadProcVersion() string {
	b, err := os.ReadFile(ProcVersion)
	if err != nil {
		return ""
	}
	return string(b)
}
