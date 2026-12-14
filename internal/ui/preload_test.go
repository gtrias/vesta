package ui

import (
	"regexp"
	"sort"
	"testing"
)

var importFrom = regexp.MustCompile(`(?:from|import)\s+"\./([^"]+\.js)"`)
var preloadLink = regexp.MustCompile(`<link rel="modulepreload" href="([^"]+)">`)

// TestModulepreloadCoversTheImportGraph: the page preloads every module app.js reaches and nothing else, so a new
// import brings its preload (or fails here) and a removed module leaves no 404 link behind.
func TestModulepreloadCoversTheImportGraph(t *testing.T) {
	reached := map[string]bool{"app.js": true}
	for queue := []string{"app.js"}; len(queue) > 0; queue = queue[1:] {
		for _, m := range importFrom.FindAllStringSubmatch(string(embeddedFile(t, queue[0])), -1) {
			if !reached[m[1]] {
				reached[m[1]] = true
				queue = append(queue, m[1])
			}
		}
	}
	linked := map[string]bool{}
	for _, m := range preloadLink.FindAllStringSubmatch(string(embeddedFile(t, "index.html")), -1) {
		linked[m[1]] = true
	}
	if !equalSets(reached, linked) {
		t.Errorf("modules reached from app.js: %v\nmodulepreload links:           %v", keys(reached), keys(linked))
	}
}

func equalSets(a, b map[string]bool) bool {
	if len(a) != len(b) {
		return false
	}
	for k := range a {
		if !b[k] {
			return false
		}
	}
	return true
}

func keys(m map[string]bool) []string {
	var out []string
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}
