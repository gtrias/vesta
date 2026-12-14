package cookbook

import (
	"encoding/json"
	"testing"
)

func TestPyEncodeMatchesPythonDumps(t *testing.T) {
	v := map[string]any{
		"b": []any{json.Number("1"), "é\"\n", nil, true, json.Number("1.5")},
		"a": map[string]any{"z": "x<&>"},
	}
	got, err := pyEncode(v)
	if err != nil {
		t.Fatal(err)
	}
	want := `{"a": {"z": "x<&>"}, "b": [1, "\u00e9\"\n", null, true, 1.5]}`
	if got != want {
		t.Fatalf("got  %s\nwant %s", got, want)
	}
}

func TestPyEncodeAstralAsSurrogatePair(t *testing.T) {
	got, err := pyEncode(map[string]any{"s": "😀"})
	if err != nil {
		t.Fatal(err)
	}
	if want := `{"s": "\ud83d\ude00"}`; got != want {
		t.Fatalf("got %s, want %s", got, want)
	}
}

func TestPyEncodeEscapesControlAndDEL(t *testing.T) {
	got, err := pyEncode("\x01\x7f")
	if err != nil {
		t.Fatal(err)
	}
	if want := `"\u0001\u007f"`; got != want {
		t.Fatalf("got %s, want %s", got, want)
	}
}

func TestPyEncodeRejectsUnknownType(t *testing.T) {
	if _, err := pyEncode(struct{}{}); err == nil {
		t.Fatal("want error for unsupported type")
	}
}
