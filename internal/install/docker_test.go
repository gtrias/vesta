package install

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestDockerInfo(t *testing.T) {
	dir := t.TempDir()
	write := func(name, body string) string {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, []byte("#!/bin/sh\n"+body+"\n"), 0o755); err != nil {
			t.Fatal(err)
		}
		return p
	}
	if err := DockerInfo(context.Background(), write("up", `test "$1 $2 $3" = "info --format {{.ServerVersion}}"`)); err != nil {
		t.Fatalf("answering docker: %v", err)
	}
	err := DockerInfo(context.Background(), write("down", `echo "Cannot connect to the Docker daemon" >&2; echo ""; exit 1`))
	if !errors.Is(err, ErrNoDocker) || !strings.Contains(err.Error(), "docker info: Cannot connect to the Docker daemon") {
		t.Fatalf("docker down: %v", err)
	}
	if err := DockerInfo(context.Background(), filepath.Join(dir, "missing")); !errors.Is(err, ErrNoDocker) {
		t.Fatalf("no docker: %v", err)
	}
}
