package main

import (
	"fmt"
	"io"
	"net/http"
	"strings"

	"github.com/vestahq/vesta/internal/control"
	"github.com/vestahq/vesta/internal/roles"
)

func init() {
	commands["roles"] = command{usage: "roles", json: true, run: runRoles}
}

// runRoles prints, per Harness on this Host, each Role the Cookbook claims: the model it uses now, the one its Pool
// recommends and why, and the members the Strategies dropped on the way (GET /roles), then the warnings: what omp on
// the Host cannot resolve or has no approval for. It changes no Harness config.
func runRoles(args []string, out io.Writer) error {
	if len(args) != 0 {
		return fmt.Errorf("usage: vesta roles: %w", errUsage)
	}
	var reply control.RolesReply
	if err := call(http.MethodGet, "/roles", nil, &reply); err != nil {
		return err
	}
	if jsonOut {
		return printJSON(out, reply)
	}
	if len(reply.Roles) == 0 {
		fmt.Fprintln(out, "no Roles: the Cookbook has no vesta/roles.json")
	}
	harness := ""
	for _, c := range reply.Roles {
		if c.Harness != harness {
			if harness != "" {
				fmt.Fprintln(out)
			}
			harness = c.Harness
			fmt.Fprintln(out, harness)
		}
		printRole(out, c)
	}
	if len(reply.Warnings) > 0 {
		fmt.Fprintln(out)
		for _, w := range reply.Warnings {
			fmt.Fprintln(out, "warning: "+w)
		}
	}
	if len(reply.Errors) > 0 {
		fmt.Fprintln(out, "\nnot read: "+strings.Join(reply.Errors, "; "))
	}
	if len(reply.Unreachable) > 0 {
		fmt.Fprintln(out, "\nnot reached: "+control.JoinUnreached(reply.Unreachable))
	}
	return nil
}

// printRole writes a Role's line, current model then what to do, and the why and dropped members under it.
func printRole(out io.Writer, c roles.Choice) {
	current := c.Current
	if current == "" {
		current = "(its default)"
	}
	switch {
	case c.Model == "":
		fmt.Fprintf(out, "  %-10s %s  keep\n", c.Role, current)
	case c.Change:
		fmt.Fprintf(out, "  %-10s %s  → %s\n", c.Role, current, c.Model)
	default:
		fmt.Fprintf(out, "  %-10s %s  as recommended\n", c.Role, current)
	}
	const indent = "             "
	printWrapped(out, indent+"pool "+c.Pool+": ", indent+"  ", c.Why)
	for _, s := range c.Skipped {
		printWrapped(out, indent+"dropped "+s.Member+": ", indent+"  ", s.Why)
	}
}
