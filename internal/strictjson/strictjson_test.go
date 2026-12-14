package strictjson

import "testing"

func TestDecodeRefusesUnknownFieldsAndTrailingData(t *testing.T) {
	type v struct {
		Registry string `json:"registry"`
	}
	var got v
	if err := Decode([]byte(`{"registry":"r"}`), &got); err != nil || got.Registry != "r" {
		t.Fatalf("valid: %v, %+v", err, got)
	}
	for _, in := range []string{`{"registy":"r"}`, `{"registry":"r"} {}`, `{"registry":"r"} x`} {
		if err := Decode([]byte(in), &got); err == nil {
			t.Errorf("Decode(%s) accepted it", in)
		}
	}
}
