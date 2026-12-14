package install

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"strings"
	"time"
)

// DockerFix is how to get a working docker, for ErrNoDocker and vesta host check.
const DockerFix = "install Docker, start its daemon (`systemctl start docker`) and let this user use it (`usermod -aG docker $USER`)"

// dockerWait bounds docker info: a daemon that does not answer must not hold an install or vesta host check.
const dockerWait = 10 * time.Second

// DockerInfo is nil when the docker command bin (usually "docker") reaches a daemon that answers `docker info`, else
// an error wrapping ErrNoDocker that says what docker said.
func DockerInfo(ctx context.Context, bin string) error {
	ctx, cancel := context.WithTimeout(ctx, dockerWait)
	defer cancel()
	out, err := exec.CommandContext(ctx, bin, "info", "--format", "{{.ServerVersion}}").CombinedOutput()
	if err == nil {
		return nil
	}
	why := lastLine(string(out))
	switch {
	case errors.Is(ctx.Err(), context.DeadlineExceeded):
		why = fmt.Sprintf("no answer in %s", dockerWait)
	case why == "":
		why = err.Error()
	}
	return fmt.Errorf("%w: docker info: %s", ErrNoDocker, strings.TrimSpace(why))
}
