package main

import (
	"bytes"
	"errors"
	"testing"
)

func TestPublishRequiresOneModel(t *testing.T) {
	for _, args := range [][]string{nil, {"a", "b"}, {"--force", "a"}} {
		if err := runPublish(args, &bytes.Buffer{}); !errors.Is(err, errUsage) {
			t.Fatalf("runPublish(%v) = %v, want errUsage", args, err)
		}
	}
}
