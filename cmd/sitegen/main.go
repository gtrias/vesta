// Command sitegen writes the hardware pages of getvesta.app (/gpu and /models) from a Registry checkout. The pages
// are part of the site build (docs-site/scripts/assemble.mjs runs it).
//
//	go run ./cmd/sitegen -registry DIR -out OUT
package main

import (
	"flag"
	"fmt"
	"os"
	"strings"

	"github.com/vestahq/vesta/internal/cookbook"
	"github.com/vestahq/vesta/internal/pages"
)

// gpus are the cards that get a page; a card is added here once its recipes are worth publishing.
var gpus = []string{"rtx-5090-32gb"}

func main() {
	registry := flag.String("registry", "", "the Registry's directory (its recipes/, cards/, launches/ and models.json)")
	out := flag.String("out", "", "directory the pages are written under (gpu/ and models/)")
	cards := flag.String("gpus", strings.Join(gpus, ","), "comma-separated card ids to publish")
	flag.Parse()
	if *registry == "" || *out == "" {
		fmt.Fprintln(os.Stderr, "usage: sitegen -registry DIR -out OUT [-gpus ID,...]")
		os.Exit(2)
	}
	c, err := cookbook.Load(*registry, "registry")
	if err != nil {
		fmt.Fprintln(os.Stderr, "sitegen:", err)
		os.Exit(1)
	}
	rows := pages.Rows(c, strings.Split(*cards, ","))
	if len(rows) == 0 {
		fmt.Fprintln(os.Stderr, "sitegen: no proven recipe for", *cards)
		os.Exit(1)
	}
	if err := pages.Write(c, rows, *out); err != nil {
		fmt.Fprintln(os.Stderr, "sitegen:", err)
		os.Exit(1)
	}
	fmt.Printf("sitegen: %d recipes published under %s\n", len(rows), *out)
}
