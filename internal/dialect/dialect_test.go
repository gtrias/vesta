package dialect

import (
	"reflect"
	"testing"
)

func TestNormalize(t *testing.T) {
	cases := []struct {
		name    string
		in      any
		want    string
		wantErr bool
	}{
		{name: "canonical", in: "high", want: "high"},
		{name: "case and space", in: " HIGH ", want: "high"},
		{name: "off", in: "off", want: "none"},
		{name: "disabled", in: "disabled", want: "none"},
		{name: "no_think", in: "no_think", want: "none"},
		{name: "string false", in: "false", want: "none"},
		{name: "bool false", in: false, want: "none"},
		{name: "max", in: "max", want: "xhigh"},
		{name: "maximum", in: "maximum", want: "xhigh"},
		{name: "unknown word", in: "turbo", wantErr: true},
		{name: "bool true", in: true, wantErr: true},
		{name: "number", in: 3, wantErr: true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got, err := normalize(c.in)
			if (err != nil) != c.wantErr {
				t.Fatalf("normalize(%v) err = %v, wantErr %v", c.in, err, c.wantErr)
			}
			if got != c.want {
				t.Fatalf("normalize(%v) = %q, want %q", c.in, got, c.want)
			}
		})
	}
}

func TestNearest(t *testing.T) {
	cases := []struct {
		name   string
		levels []string
		want   string
		wantOK string
	}{
		{name: "exact", levels: []string{"none", "low", "high"}, want: "low", wantOK: "low"},
		{name: "minimal goes to none", levels: []string{"none", "low", "medium", "high", "xhigh"}, want: "minimal", wantOK: "none"},
		{name: "xhigh stays", levels: []string{"none", "low", "medium", "high", "xhigh"}, want: "xhigh", wantOK: "xhigh"},
		{name: "tie goes to lower", levels: []string{"low", "high"}, want: "medium", wantOK: "low"},
		{name: "non canonical want", levels: []string{"low"}, want: "max", wantOK: ""},
		{name: "empty want", levels: []string{"low"}, want: "", wantOK: ""},
		{name: "no canonical level", levels: []string{"bogus"}, want: "low", wantOK: ""},
		{name: "no levels", levels: nil, want: "low", wantOK: ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := Nearest(c.levels, c.want); got != c.wantOK {
				t.Fatalf("Nearest(%v, %q) = %q, want %q", c.levels, c.want, got, c.wantOK)
			}
		})
	}
}

func TestGet(t *testing.T) {
	for _, name := range []string{"basalt", "llamacpp-inkling"} {
		d, err := Get(name)
		if err != nil {
			t.Fatalf("Get(%q): %v", name, err)
		}
		if d.Name() != name {
			t.Fatalf("Get(%q).Name() = %q", name, d.Name())
		}
	}
	if _, err := Get("nope"); err == nil {
		t.Fatal("Get(nope) returned no error")
	}
}

// A JSON false is an explicit "none" wherever a dialect reads an effort.
func TestFalseEffortIsNone(t *testing.T) {
	forms := map[string]func(map[string]any){
		"top level":        func(b map[string]any) { b["reasoning_effort"] = false },
		"reasoning.effort": func(b map[string]any) { b["reasoning"] = map[string]any{"effort": false} },
	}
	for _, d := range []Dialect{basalt{}, llamacppInkling} {
		for form, set := range forms {
			t.Run(d.Name()+" "+form, func(t *testing.T) {
				body := map[string]any{"model": "x"}
				set(body)
				before := clone(body)
				out, got, err := sentOf(body, d.Chat)
				if err != nil || got != "none" || out == nil {
					t.Fatalf("Chat = %q, %v; want none, nil", got, err)
				}
				if !reflect.DeepEqual(body, before) {
					t.Fatalf("Chat mutated the body: %v", body)
				}
			})
		}
	}
}
