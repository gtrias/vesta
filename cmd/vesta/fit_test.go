package main

import (
	"bytes"
	"errors"
	"testing"

	"github.com/vestahq/vesta/internal/fit"
)

func TestPrintFitMeasuredLine(t *testing.T) {
	var out bytes.Buffer
	gib := float64(1 << 30) // a variable, so the fractional products below convert at run time
	printFit(&out, "coder-3d", fit.Answer{
		Card:   "rtx-5090-32gb",
		Fits:   "yes",
		VRAM:   uint64(30.1 * gib),
		RAM:    uint64(2.3 * gib),
		Disk:   uint64(25.9 * gib),
		Source: "measured",
		Detail: "3 runs, last 2026-12-02, median load 41s",
	})
	want := "coder-3d  fits: yes  vram 30.1 GiB  ram 2.3 GiB  disk 25.9 GiB  card rtx-5090-32gb\n" +
		"  measured: 3 runs, last 2026-12-02, median load 41s\n"
	if out.String() != want {
		t.Fatalf("printFit =\n%q\nwant\n%q", out.String(), want)
	}
}

func TestPrintFitUnknownShowsQuestionMarks(t *testing.T) {
	var out bytes.Buffer
	printFit(&out, "coder-3d", fit.Answer{
		Card:   "rtx-5090-32gb",
		Fits:   "unknown",
		Source: "estimate",
		Detail: "weights not on this Host",
	})
	want := "coder-3d  fits: unknown  vram ?  ram ?  disk ?  card rtx-5090-32gb\n" +
		"  estimate: weights not on this Host\n"
	if out.String() != want {
		t.Fatalf("printFit =\n%q\nwant\n%q", out.String(), want)
	}
}

func TestRunFitRequiresOneModel(t *testing.T) {
	for _, args := range [][]string{nil, {"a", "b"}} {
		if err := runFit(args, &bytes.Buffer{}); !errors.Is(err, errUsage) {
			t.Fatalf("runFit(%v) = %v, want errUsage", args, err)
		}
	}
}
