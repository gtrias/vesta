package main

import (
	"errors"
	"fmt"
	"io"
	"net/http"
	neturl "net/url"
	"strings"
	"time"

	"github.com/vestahq/vesta/internal/control"
	"rsc.io/qr"
)

const uiUsage = "ui pair NAME"

// qrQuietZone is the blank margin, in modules, around a printed code.
const qrQuietZone = 2

func init() {
	commands["ui"] = command{usage: uiUsage, json: true, run: runUI}
}

func runUI(args []string, out io.Writer) error {
	if len(args) == 0 || args[0] != "pair" {
		return usageErr("ui", "")
	}
	return uiPair(args[1:], out)
}

// parseUIPairArgs reads "NAME".
func parseUIPairArgs(args []string) (string, error) {
	if len(args) != 1 || strings.HasPrefix(args[0], "-") {
		return "", usageErr("ui", "pair")
	}
	return args[0], nil
}

// uiPair asks the Host for a pairing code and prints its URLs, its expiry, and a QR code of the first URL.
func uiPair(args []string, out io.Writer) error {
	name, err := parseUIPairArgs(args)
	if err != nil {
		return err
	}
	var reply control.PairReply
	if err := call(http.MethodPost, "/ui/pair", map[string]string{"name": name}, &reply); err != nil {
		return err
	}
	if len(reply.URLs) == 0 {
		return errors.New("the Host returned no pairing URL")
	}
	if jsonOut {
		return printJSON(out, reply)
	}
	lines, err := qrBlocks(reply.URLs[0])
	if err != nil {
		return err
	}
	fmt.Fprintf(out, "pairing code for %s, valid until %s, single use\n", reply.Name, reply.Expires.Local().Format(time.TimeOnly))
	for _, u := range reply.URLs {
		fmt.Fprintf(out, "  %s\n", u)
	}
	for _, l := range lines {
		fmt.Fprintln(out, l)
	}
	if reply.LoopbackOnly {
		fmt.Fprint(out, loopbackNote(reply.URLs[0]))
	}
	return nil
}

// loopbackNote says that a pairing URL no other device reaches is for this machine, and how to reach the Host from
// another one: an ssh tunnel to the port the URL names.
func loopbackNote(url string) string {
	port := "7700"
	if u, err := neturl.Parse(url); err == nil && u.Port() != "" {
		port = u.Port()
	}
	return fmt.Sprintf("this Host listens on loopback only: open the link on this machine, or from another one with\n"+
		"  ssh -L %[1]s:127.0.0.1:%[1]s HOST\nand then open the link there; add a tailnet or LAN address to listen in host.json to reach it directly.\n", port)
}

// qrBlocks encodes text at medium error correction and renders it as lines of half blocks.
func qrBlocks(text string) ([]string, error) {
	code, err := qr.Encode(text, qr.M)
	if err != nil {
		return nil, err
	}
	return renderBlocks(code, qrQuietZone), nil
}

// renderBlocks draws code with quiet blank modules on every side. Each character covers one column and two module
// rows: a dark pair is a full block, a dark top is an upper half, a dark bottom is a lower half, and a light pair is a
// space. Module rows past the margin count as light.
func renderBlocks(code *qr.Code, quiet int) []string {
	n := code.Size + 2*quiet
	dark := func(x, y int) bool { return code.Black(x-quiet, y-quiet) }
	lines := make([]string, 0, (n+1)/2)
	for y := 0; y < n; y += 2 {
		var b strings.Builder
		for x := 0; x < n; x++ {
			b.WriteRune(blockFor(dark(x, y), dark(x, y+1)))
		}
		lines = append(lines, b.String())
	}
	return lines
}

// blockFor returns the half-block character for a pair of module rows.
func blockFor(top, bottom bool) rune {
	switch {
	case top && bottom:
		return '█'
	case top:
		return '▀'
	case bottom:
		return '▄'
	default:
		return ' '
	}
}
