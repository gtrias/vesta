package clients

import (
	"errors"
	"strings"
	"testing"
)

const spliceInput = `{
  "$schema": "https://opencode.ai/config.json",
  "provider": {
    "ninfer": { "npm": "a" },
    "vesta": {
      "old": true
    }
  },
  "model": "ninfer/x"
}
`

func TestSetMemberReplacesInPlace(t *testing.T) {
	got, err := setMember([]byte(spliceInput), []string{"provider"}, "vesta", []byte("{\n  \"new\": 1\n}"))
	if err != nil {
		t.Fatal(err)
	}
	want := strings.Replace(spliceInput, "{\n      \"old\": true\n    }", "{\n      \"new\": 1\n    }", 1)
	if string(got) != want {
		t.Fatalf("got\n%s\nwant\n%s", got, want)
	}
}

func TestSetMemberAppendsToObject(t *testing.T) {
	got, err := setMember([]byte(spliceInput), []string{"provider"}, "extra", []byte(`"v"`))
	if err != nil {
		t.Fatal(err)
	}
	want := strings.Replace(spliceInput, "\"old\": true\n    }", "\"old\": true\n    },\n    \"extra\": \"v\"", 1)
	if string(got) != want {
		t.Fatalf("got\n%s\nwant\n%s", got, want)
	}
}

func TestSetMemberCreatesMissingPath(t *testing.T) {
	got, err := setMember([]byte("{\n  \"$schema\": \"x\"\n}\n"), []string{"provider"}, "vesta", []byte("{\n  \"a\": 1\n}"))
	if err != nil {
		t.Fatal(err)
	}
	want := "{\n  \"$schema\": \"x\",\n  \"provider\": {\n    \"vesta\": {\n      \"a\": 1\n    }\n  }\n}\n"
	if string(got) != want {
		t.Fatalf("got\n%s\nwant\n%s", got, want)
	}
}

func TestSetMemberFillsEmptyRoot(t *testing.T) {
	got, err := setMember([]byte("{}\n"), []string{"providers"}, "vesta", []byte("{\n  \"a\": 1\n}"))
	if err != nil {
		t.Fatal(err)
	}
	want := "{\n  \"providers\": {\n    \"vesta\": {\n      \"a\": 1\n    }\n  }\n}\n"
	if string(got) != want {
		t.Fatalf("got\n%s\nwant\n%s", got, want)
	}
}

func TestSetMemberEscapedKeys(t *testing.T) {
	in := "{\n  \"a\\\"b\": 1,\n  \"c\": \"x}\"\n}"
	got, err := setMember([]byte(in), nil, "a\"b", []byte("2"))
	if err != nil {
		t.Fatal(err)
	}
	if want := "{\n  \"a\\\"b\": 2,\n  \"c\": \"x}\"\n}"; string(got) != want {
		t.Fatalf("got\n%s\nwant\n%s", got, want)
	}
}

func TestDeleteMembers(t *testing.T) {
	in := "{\n  \"p\": {\n    \"vesta-a\": 1,\n    \"keep\": { \"x\": [1, 2] },\n    \"vesta-b\": {\n      \"y\": 2\n    }\n  }\n}\n"
	got, err := deleteMembers([]byte(in), []string{"p"}, func(k string) bool { return strings.HasPrefix(k, "vesta-") })
	if err != nil {
		t.Fatal(err)
	}
	if want := "{\n  \"p\": {\n    \"keep\": { \"x\": [1, 2] }\n  }\n}\n"; string(got) != want {
		t.Fatalf("got\n%s\nwant\n%s", got, want)
	}

	only := "{\n  \"p\": {\n    \"vesta-a\": 1\n  }\n}"
	got, err = deleteMembers([]byte(only), []string{"p"}, func(k string) bool { return k == "vesta-a" })
	if err != nil {
		t.Fatal(err)
	}
	if want := "{\n  \"p\": {}\n}"; string(got) != want {
		t.Fatalf("only member: got\n%s\nwant\n%s", got, want)
	}

	got, err = deleteMembers([]byte(only), []string{"absent"}, func(string) bool { return true })
	if err != nil || string(got) != only {
		t.Fatalf("absent path: %q, %v; want the input unchanged", got, err)
	}
}

func TestSpliceRefusesInvalidJSONAndNonObjects(t *testing.T) {
	for _, in := range []string{
		"",
		"{\n  \"a\": \n}",
		"{\n  \"a\": 1 /* open\n}",
		"{\n  \"a\": 1,,\n}",
		"{\n  \"a\" 1\n}",
	} {
		if _, err := setMember([]byte(in), nil, "k", []byte("1")); !errors.Is(err, errNotJSON) {
			t.Errorf("setMember(%q) err = %v, want errNotJSON", in, err)
		}
		if _, err := deleteMembers([]byte(in), nil, func(string) bool { return true }); !errors.Is(err, errNotJSON) {
			t.Errorf("deleteMembers(%q) err = %v, want errNotJSON", in, err)
		}
	}
	if _, err := setMember([]byte(`{"provider": []}`), []string{"provider"}, "k", []byte("1")); err == nil ||
		!strings.Contains(err.Error(), "provider is not an object") {
		t.Errorf("non-object path err = %v", err)
	}
	if _, err := setMember([]byte(`[1]`), nil, "k", []byte("1")); err == nil {
		t.Error("array root accepted")
	}
}

func TestStrictViewKeepsOffsetsAndStrings(t *testing.T) {
	in := "{ // c\n  \"u\": \"http://x // not a comment, /* nor this */\", /* b\n */\n  \"a\": [1, 2,],\n}"
	view, err := strictView([]byte(in))
	if err != nil {
		t.Fatal(err)
	}
	if len(view) != len(in) {
		t.Fatalf("view is %d bytes, want %d", len(view), len(in))
	}
	if !strings.Contains(string(view), `"http://x // not a comment, /* nor this */"`) {
		t.Fatalf("string content changed: %q", view)
	}
	if strings.Contains(string(view), "// c") || strings.Contains(string(view), "/* b") || strings.Contains(string(view), "2,]") {
		t.Fatalf("comment or trailing comma survives: %q", view)
	}
}

// Comments and trailing commas survive every edit, and the result is still JSONC.
func TestSpliceKeepsCommentsAndTrailingCommas(t *testing.T) {
	const in = `{
  // top
  "p": {
    "keep": 1, // after keep
    /* before gone */
    "vesta-a": { "x": 1 }, // after gone
    "vesta-b": 2, // last, trailing comma
  },
  "empty": {
    // nothing yet
  },
}
`
	isOld := func(k string) bool { return strings.HasPrefix(k, "vesta-") }
	got, err := deleteMembers([]byte(in), []string{"p"}, isOld)
	if err != nil {
		t.Fatal(err)
	}
	const wantDeleted = "{\n  // top\n  \"p\": {\n    \"keep\": 1 // after keep\n    /* before gone */\n    // after gone\n // last, trailing comma\n  },\n" +
		"  \"empty\": {\n    // nothing yet\n  },\n}\n"
	// "vesta-a" is not last: its comma and the whitespace after go, and the comment after its comma stays. "vesta-b" is
	// last: the comma before it goes with it. Either way the comments around them stay.
	if string(got) != wantDeleted {
		t.Fatalf("deleteMembers:\n%s\nwant\n%s", got, wantDeleted)
	}
	if _, err := strictView(got); err != nil {
		t.Fatalf("deleteMembers result is not JSONC: %v\n%s", err, got)
	}

	// Insert after a last member that has a trailing comma and a line comment: the comment stays on its member.
	got, err = setMember([]byte(in), []string{"p"}, "new", []byte("{\n  \"n\": 1\n}"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(got), "\"vesta-b\": 2, // last, trailing comma\n    \"new\": {\n      \"n\": 1\n    },\n  },") {
		t.Fatalf("setMember trailing comma:\n%s", got)
	}
	if _, err := strictView(got); err != nil {
		t.Fatalf("not JSONC: %v\n%s", err, got)
	}

	// Insert after a last member without a trailing comma that ends in a line comment.
	got, err = setMember([]byte("{\n  \"a\": 1 // one\n}\n"), nil, "b", []byte("2"))
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != "{\n  \"a\": 1, // one\n  \"b\": 2\n}\n" {
		t.Fatalf("setMember comment:\n%s", got)
	}

	// An object holding only a comment gets its first member before the closing brace.
	got, err = setMember([]byte(in), []string{"empty"}, "m", []byte("1"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(got), "\"empty\": {\n    // nothing yet\n    \"m\": 1\n  },") {
		t.Fatalf("setMember empty:\n%s", got)
	}
	if _, err := strictView(got); err != nil {
		t.Fatalf("not JSONC: %v\n%s", err, got)
	}

	// Deleting the last member keeps the previous member's comma-less form and its comment.
	got, err = deleteMembers([]byte("{\n  \"a\": 1, // one\n  \"b\": 2 // two\n}\n"), nil, func(k string) bool { return k == "b" })
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(got), "// one") || strings.Contains(string(got), `"b"`) {
		t.Fatalf("delete last:\n%s", got)
	}
	if _, err := strictView(got); err != nil {
		t.Fatalf("not JSONC: %v\n%s", err, got)
	}
}
