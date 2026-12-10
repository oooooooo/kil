// Package port finds the processes listening on TCP ports with lsof, which
// macOS ships and Ubuntu installs by default.
package port

import (
	"bytes"
	"errors"
	"fmt"
	"os/exec"
	"strconv"
	"strings"
)

// Holders returns the PIDs of the processes listening on any of the TCP
// ports. A process only connected to a port, as a browser open on a dev
// server, is not a holder. Without root, lsof does not see other users'
// processes, so their ports look free.
func Holders(ports []int) ([]int, error) {
	args := []string{"-n", "-P", "-t", "-sTCP:LISTEN"}
	for _, p := range ports {
		args = append(args, "-iTCP:"+strconv.Itoa(p))
	}
	cmd := exec.Command("lsof", args...)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	// lsof exits with 1 when it finds nothing.
	var exit *exec.ExitError
	if errors.As(err, &exit) && exit.ExitCode() == 1 && len(out) == 0 && stderr.Len() == 0 {
		return nil, nil
	}
	if msg := strings.TrimSpace(stderr.String()); err != nil && msg != "" {
		return nil, fmt.Errorf("lsof failed: %w: %s", err, msg)
	}
	if err != nil {
		return nil, fmt.Errorf("lsof failed: %w", err)
	}
	var pids []int
	for _, field := range strings.Fields(string(out)) {
		pid, err := strconv.Atoi(field)
		if err != nil {
			return nil, fmt.Errorf("unexpected lsof output: %q", field)
		}
		pids = append(pids, pid)
	}
	return pids, nil
}
