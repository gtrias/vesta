package cookbook

import (
	"embed"
	"io/fs"
)

// SeedFile is one file a new Cookbook holds, by path under its directory.
type SeedFile struct{ Path, Body string }

//go:embed testdata/apple/cards testdata/apple/engines
var appleFS embed.FS

// AppleSeeds are the Apple cards and the llama.cpp Metal engine profile (testdata/apple), which `cookbook init` writes
// on a Mac so no copy from the source tree is needed.
func AppleSeeds() []SeedFile {
	var out []SeedFile
	_ = fs.WalkDir(appleFS, "testdata/apple", func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		b, err := appleFS.ReadFile(p)
		if err == nil {
			out = append(out, SeedFile{Path: p[len("testdata/apple/"):], Body: string(b)})
		}
		return err
	})
	return out
}
