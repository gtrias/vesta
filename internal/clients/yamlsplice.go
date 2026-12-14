package clients

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"strings"

	"gopkg.in/yaml.v3"
)

// The YAML Harness files (omp's models.yml, Hermes's config.yaml) hold their providers in a top-level `providers` block
// mapping. yaml.v3 only locates lines there: Vesta's block is encoded alone and spliced over the old one, so every
// other byte of the file is kept. file names the file in errors.

// syncYAMLProvider replaces providers.<providerKey> in the YAML file at path with block (adding it if absent) and
// removes every vesta-* provider. It returns false when the file would not change. See writeConfig for backups and
// modes.
func syncYAMLProvider(path string, block any) (bool, error) {
	data, exists, perm, err := readConfig(path)
	if err != nil {
		return false, err
	}
	file := filepath.Base(path)
	out, err := removeStaleProviders(file, data)
	if err != nil {
		return false, err
	}
	out, err = spliceProvider(file, out, providerKey, block)
	if err != nil {
		return false, err
	}
	return writeConfig(path, data, exists, out, perm)
}

// spliceProvider returns data with providers.<name> set to p, adding the providers map if missing. yaml.v3
// locates the lines only: the new block is encoded alone and written over the old block (or inserted), so
// every other byte of the file is kept as it was. The block uses the file's line ending: CRLF if data has one.
func spliceProvider(file string, data []byte, name string, p any) ([]byte, error) {
	nl := "\n"
	if bytes.Contains(data, []byte("\r\n")) {
		nl = "\r\n"
	}
	doc, err := parseSingle(file, data)
	if err != nil {
		return nil, err
	}
	lines := yamlLines(data)
	var root *yaml.Node
	if len(doc.Content) > 0 {
		root = doc.Content[0]
		if root.Kind != yaml.MappingNode {
			return nil, fmt.Errorf("%s: top level is not a mapping", file)
		}
	}
	pi := -1
	if root != nil {
		pi = keyIndex(root, "providers")
	}
	if pi < 0 {
		block, err := providerBlock(name, p, 2, nl)
		if err != nil {
			return nil, err
		}
		at := len(lines)
		if root != nil {
			at = documentEnd(lines, root.Line-1)
		}
		return spliceChecked(file, lines, at, at, "providers:"+nl+block, nl, name, p)
	}
	pKey := root.Content[pi].Line - 1
	rootEnd := rootEndOf(lines, root, pi)
	pv := root.Content[pi+1]
	if isEmptyProviders(pv) {
		block, err := providerBlock(name, p, 2, nl)
		if err != nil {
			return nil, err
		}
		end := pKey + 1
		if pv.Kind == yaml.MappingNode && pv.Line > pKey+1 { // `{}` on the lines after the key
			end = pv.Line
		}
		return spliceChecked(file, lines, pKey, end, "providers:"+nl+block, nl, name, p)
	}
	if pv.Kind != yaml.MappingNode || pv.Style&yaml.FlowStyle != 0 {
		return nil, fmt.Errorf("%s: providers is not a block mapping", file)
	}
	indent := pv.Content[0].Column - 1
	block, err := providerBlock(name, p, indent, nl)
	if err != nil {
		return nil, err
	}
	if ki := keyIndex(pv, name); ki >= 0 {
		start := pv.Content[ki].Line - 1
		boundary := rootEnd
		if ki+2 < len(pv.Content) {
			boundary = pv.Content[ki+2].Line - 1
		}
		end := blockEnd(lines, start, boundary, indent, keepsBlanks(lines, pv.Content[ki+1]))
		return spliceChecked(file, lines, start, end, block, nl, name, p)
	}
	end := blockEnd(lines, pKey, rootEnd, indent, keepsBlanks(lines, pv))
	return spliceChecked(file, lines, end, end, block, nl, name, p)
}

// parseSingle decodes data, which must hold at most one YAML document: Vesta's block goes into the first, and a
// splice would cut or strand whatever follows it. An empty file gives a zero node.
func parseSingle(file string, data []byte) (yaml.Node, error) {
	var doc yaml.Node
	dec := yaml.NewDecoder(bytes.NewReader(data))
	if err := dec.Decode(&doc); err != nil && !errors.Is(err, io.EOF) {
		return doc, fmt.Errorf("%s: %w", file, err)
	}
	var next yaml.Node
	if err := dec.Decode(&next); !errors.Is(err, io.EOF) {
		if err != nil {
			return doc, fmt.Errorf("%s: %w", file, err)
		}
		return doc, fmt.Errorf("%s: more than one YAML document; Vesta edits single-document files only", file)
	}
	return doc, nil
}

// docMarker matches a line that starts or ends a YAML document: `---` or `...` at column 0 followed by a space or the
// end of the line.
var docMarker = regexp.MustCompile(`^(---|\.\.\.)(\s|$)`)

// documentEnd returns the index of the first line at or after from that is a document marker, or len(lines): what the
// block of the first document must stay above.
func documentEnd(lines []string, from int) int {
	for i := from; i < len(lines); i++ {
		if docMarker.MatchString(lines[i]) {
			return i
		}
	}
	return len(lines)
}

// rootEndOf is the exclusive end of the top-level value after the key at root.Content[ki]: the line of the next key,
// or the end of the document (a `...` line ends it, so a block never lands after it).
func rootEndOf(lines []string, root *yaml.Node, ki int) int {
	if ki+2 < len(root.Content) {
		return root.Content[ki+2].Line - 1
	}
	return documentEnd(lines, root.Content[ki].Line)
}

// keepsBlanks reports whether the last scalar under n is a block scalar with keep chomping (`|+`, `>+`): the blank
// lines after it are its value, not spacing.
func keepsBlanks(lines []string, n *yaml.Node) bool {
	for n.Kind != yaml.ScalarNode && n.Kind != yaml.AliasNode && len(n.Content) > 0 {
		n = n.Content[len(n.Content)-1]
	}
	if n.Kind != yaml.ScalarNode || n.Style&(yaml.LiteralStyle|yaml.FoldedStyle) == 0 || n.Line < 1 || n.Line > len(lines) {
		return false
	}
	return keepHeader.MatchString(lines[n.Line-1])
}

// keepHeader matches a block scalar header with the keep indicator, with or without an indentation digit.
var keepHeader = regexp.MustCompile(`[|>](?:\d\+|\+\d?)(?:\s+#.*)?\s*$`)

// isEmptyProviders reports a providers value with no entries: null (`providers:`, `null`, `~`) or `{}`.
func isEmptyProviders(n *yaml.Node) bool {
	return n.Tag == "!!null" || (n.Kind == yaml.MappingNode && n.Style&yaml.FlowStyle != 0 && len(n.Content) == 0)
}

// providerBlock encodes providers.<name> = p as text: every line indented by indent spaces and ended by nl.
func providerBlock(name string, p any, indent int, nl string) (string, error) {
	var pv yaml.Node
	if err := pv.Encode(p); err != nil {
		return "", err
	}
	kv := &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map", Content: []*yaml.Node{
		{Kind: yaml.ScalarNode, Tag: "!!str", Value: name}, &pv,
	}}
	var buf bytes.Buffer
	enc := yaml.NewEncoder(&buf)
	enc.SetIndent(2)
	if err := enc.Encode(kv); err != nil {
		return "", err
	}
	if err := enc.Close(); err != nil {
		return "", err
	}
	pad := strings.Repeat(" ", indent)
	var b strings.Builder
	for _, l := range splitLines(buf.Bytes()) {
		b.WriteString(pad + strings.TrimSuffix(l, "\n") + nl)
	}
	return b.String(), nil
}

// spliceChecked is spliceLines for a block that sets providers.<name> to p: besides valid YAML, the result must
// hold p under providers.<name>, so a cut that landed wrong is an error and never a written file.
func spliceChecked(file string, lines []string, start, end int, block, nl, name string, p any) ([]byte, error) {
	out, err := spliceLines(file, lines, start, end, block, nl)
	if err != nil {
		return nil, err
	}
	doc, err := parseSingle(file, out)
	if err != nil {
		return nil, err
	}
	var got *yaml.Node
	if len(doc.Content) > 0 && doc.Content[0].Kind == yaml.MappingNode {
		if pi := keyIndex(doc.Content[0], "providers"); pi >= 0 && doc.Content[0].Content[pi+1].Kind == yaml.MappingNode {
			pv := doc.Content[0].Content[pi+1]
			if ki := keyIndex(pv, name); ki >= 0 {
				got = pv.Content[ki+1]
			}
		}
	}
	if got == nil || !sameYAML(*got, p) {
		return nil, fmt.Errorf("%s: splice did not leave providers.%s as written; the file is unusual, edit it by hand", file, name)
	}
	return out, nil
}

// spliceLines returns lines[:start], block and lines[end:] joined. It fails if the result is not one valid YAML
// document with unique keys.
func spliceLines(file string, lines []string, start, end int, block, nl string) ([]byte, error) {
	var b strings.Builder
	for _, l := range lines[:start] {
		b.WriteString(l)
	}
	if start > 0 && !endsLine(lines[start-1]) {
		b.WriteString(nl)
	}
	b.WriteString(block)
	for _, l := range lines[end:] {
		b.WriteString(l)
	}
	out := []byte(b.String())
	doc, err := parseSingle(file, out)
	if err != nil {
		return nil, fmt.Errorf("%s: splice is not valid YAML: %w", file, err)
	}
	var tree any
	if err := doc.Decode(&tree); err != nil { // a duplicated key fails here, which the node tree does not report
		return nil, fmt.Errorf("%s: splice is not valid YAML: %w", file, err)
	}
	return out, nil
}

// splitLines splits data into lines that keep their newlines; an empty final piece is dropped.
func splitLines(data []byte) []string {
	lines := strings.SplitAfter(string(data), "\n")
	if n := len(lines); n > 0 && lines[n-1] == "" {
		lines = lines[:n-1]
	}
	return lines
}

// yamlLines splits data into lines that keep their breaks, counting them as yaml.v3 does, so that a node's Line is an
// index into the result: a lone CR, NEL (U+0085), LS (U+2028) and PS (U+2029) end a line as well as LF, and CRLF
// is one break. An empty final piece is dropped.
func yamlLines(data []byte) []string {
	var lines []string
	start := 0
	for i := 0; i < len(data); {
		n := 0
		switch {
		case data[i] == '\n':
			n = 1
		case data[i] == '\r' && i+1 < len(data) && data[i+1] == '\n':
			n = 2
		case data[i] == '\r':
			n = 1
		case data[i] == 0xC2 && i+1 < len(data) && data[i+1] == 0x85:
			n = 2
		case data[i] == 0xE2 && i+2 < len(data) && data[i+1] == 0x80 && (data[i+2] == 0xA8 || data[i+2] == 0xA9):
			n = 3
		}
		if n == 0 {
			i++
			continue
		}
		i += n
		lines = append(lines, string(data[start:i]))
		start = i
	}
	if start < len(data) {
		lines = append(lines, string(data[start:]))
	}
	return lines
}

// endsLine reports whether line ends with a line break (see yamlLines).
func endsLine(line string) bool {
	return strings.HasSuffix(line, "\n") || strings.HasSuffix(line, "\r") || strings.HasSuffix(line, "\u0085") ||
		strings.HasSuffix(line, "\u2028") || strings.HasSuffix(line, "\u2029")
}

// blockEnd returns the exclusive end of the block that starts at line start and is followed by boundary. Blank
// lines and comments indented no deeper than indent after the block belong to what follows, so they stay put. When
// the block ends in a keep-chomping block scalar (keep), the blank lines right after its content are its value and
// stay in the block.
func blockEnd(lines []string, start, boundary, indent int, keep bool) int {
	end := boundary
	for end > start && isSpacer(lines[end-1], indent) {
		end--
	}
	if keep {
		for end < boundary && strings.TrimSpace(lines[end]) == "" {
			end++
		}
	}
	return end
}

func isSpacer(line string, indent int) bool {
	t := strings.TrimSpace(line)
	if t == "" {
		return true
	}
	return strings.HasPrefix(t, "#") && len(line)-len(strings.TrimLeft(line, " ")) <= indent
}

// keyIndex returns the index in m.Content of the key node named key, or -1.
func keyIndex(m *yaml.Node, key string) int {
	for i := 0; i+1 < len(m.Content); i += 2 {
		if m.Content[i].Value == key {
			return i
		}
	}
	return -1
}

// sameYAML reports whether n holds what want encodes to. Both sides are compared as generic YAML, so a field added
// or changed by hand shows as a difference.
func sameYAML(n yaml.Node, want any) bool {
	raw, err := yaml.Marshal(want)
	if err != nil {
		return false
	}
	var w, got any
	if err := yaml.Unmarshal(raw, &w); err != nil {
		return false
	}
	if err := n.Decode(&got); err != nil {
		return false
	}
	return reflect.DeepEqual(w, got)
}

// readProviders returns every provider in the YAML file at path as a raw node, so providers this package does not
// write are kept whatever their fields hold. An absent file has none.
func readProviders(path string) (map[string]yaml.Node, error) {
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return map[string]yaml.Node{}, nil
	}
	if err != nil {
		return nil, err
	}
	var f struct {
		Providers map[string]yaml.Node `yaml:"providers"`
	}
	if err := yaml.Unmarshal(data, &f); err != nil {
		return nil, fmt.Errorf("%s: %w", filepath.Base(path), err)
	}
	return f.Providers, nil
}

// removeStaleProviders returns data without any providers.vesta-* block. Each block goes with the comment lines right
// above it at its own indent, which describe it; every other byte is kept.
func removeStaleProviders(file string, data []byte) ([]byte, error) {
	for {
		start, end, ok, err := staleProvider(file, data)
		if err != nil || !ok {
			return data, err
		}
		out, err := spliceLines(file, yamlLines(data), start, end, "", "\n")
		if err != nil {
			return nil, err
		}
		data = out
	}
}

// staleProvider locates the first providers.vesta-* block in data: its first line, comments above it at its indent
// included, and its exclusive end. ok is false when there is none, or when providers is not a block mapping
// (spliceProvider reports that case).
func staleProvider(file string, data []byte) (start, end int, ok bool, err error) {
	if len(bytes.TrimSpace(data)) == 0 {
		return 0, 0, false, nil
	}
	doc, err := parseSingle(file, data)
	if err != nil {
		return 0, 0, false, err
	}
	if len(doc.Content) == 0 || doc.Content[0].Kind != yaml.MappingNode {
		return 0, 0, false, nil
	}
	root := doc.Content[0]
	pi := keyIndex(root, "providers")
	if pi < 0 {
		return 0, 0, false, nil
	}
	pv := root.Content[pi+1]
	if pv.Kind != yaml.MappingNode || pv.Style&yaml.FlowStyle != 0 || len(pv.Content) == 0 {
		return 0, 0, false, nil
	}
	lines := yamlLines(data)
	pKey := root.Content[pi].Line - 1
	rootEnd := rootEndOf(lines, root, pi)
	indent := pv.Content[0].Column - 1
	for ki := 0; ki+1 < len(pv.Content); ki += 2 {
		if !isStale(pv.Content[ki].Value) {
			continue
		}
		start = pv.Content[ki].Line - 1
		boundary := rootEnd
		if ki+2 < len(pv.Content) {
			boundary = pv.Content[ki+2].Line - 1
		}
		end = blockEnd(lines, start, boundary, indent, keepsBlanks(lines, pv.Content[ki+1]))
		for start-1 > pKey && isOwnComment(lines[start-1], indent) {
			start--
		}
		return start, end, true, nil
	}
	return 0, 0, false, nil
}

// isOwnComment reports a comment line indented exactly like the providers' keys.
func isOwnComment(line string, indent int) bool {
	t := strings.TrimLeft(line, " ")
	return strings.HasPrefix(t, "#") && len(line)-len(t) == indent
}
