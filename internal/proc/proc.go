// Package proc lists processes with ps, which works the same on Linux and
// macOS.
package proc

import (
	"bytes"
	"errors"
	"fmt"
	"os/exec"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/rivo/uniseg"
)

// A Process is a process as kil lists it.
type Process struct {
	PID  int
	PPID int
	// Line is what kil shows and matches: the PID and user columns, padded
	// to line up, and the command line.
	Line string
	// Frozen is the number of bytes of Line before the command line, which
	// stay on screen when a long line is scrolled.
	Frozen int
	// Identity tells the process from another one that later has its PID.
	Identity string
}

// columns are the ps columns kil reads. The command line is last, as it
// contains spaces. procps cuts user names to 8 characters unless the column
// is widened; ps on macOS does not cut them and rejects a width.
func columns() string {
	if runtime.GOOS == "linux" {
		return "pid=,ppid=,user:64=,args="
	}
	return "pid=,ppid=,user=,args="
}

// Parse reads the output of ps with columns, leaving out the processes in
// hidden.
func Parse(out string, hidden ...int) ([]Process, error) {
	type row struct {
		pid, ppid  int
		user, args string
	}
	var rows []row
	for line := range strings.Lines(out) {
		fields := strings.Fields(line)
		if len(fields) == 0 {
			continue
		}
		pid, err := strconv.Atoi(fields[0])
		if err != nil || pid <= 0 || len(fields) < 3 {
			return nil, fmt.Errorf("unexpected ps line: %q", line)
		}
		ppid, err := strconv.Atoi(fields[1])
		if err != nil {
			return nil, fmt.Errorf("unexpected ps line: %q", line)
		}
		if slices.Contains(hidden, pid) {
			continue
		}
		// The command line is what follows the user column, as ps printed
		// it, spaces included.
		rest := strings.TrimLeft(line, " ")
		for range 3 {
			_, rest, _ = strings.Cut(rest, " ")
			rest = strings.TrimLeft(rest, " ")
		}
		rows = append(rows, row{pid, ppid, fields[2], strings.TrimRight(rest, " \n")})
	}

	var pidWidth, userWidth int
	for _, r := range rows {
		pidWidth = max(pidWidth, len(strconv.Itoa(r.pid)))
		userWidth = max(userWidth, uniseg.StringWidth(printable(r.user)))
	}
	procs := make([]Process, len(rows))
	for i, r := range rows {
		user := printable(r.user)
		frozen := fmt.Sprintf("%*d %s%s ", pidWidth, r.pid, user, strings.Repeat(" ", userWidth-uniseg.StringWidth(user)))
		procs[i] = Process{
			PID:      r.pid,
			PPID:     r.ppid,
			Line:     frozen + printable(r.args),
			Frozen:   len(frozen),
			Identity: r.user + "\x00" + r.args,
		}
	}
	return procs, nil
}

// printable shows control characters, bidirectional controls, line and
// paragraph separators, and invalid UTF-8 as "?". ps on macOS prints a
// command line as it is, so a process could otherwise send escape sequences
// to the terminal or make its line read as another one.
func printable(s string) string {
	var b strings.Builder
	for len(s) > 0 {
		r, size := utf8.DecodeRuneInString(s)
		s = s[size:]
		if r == utf8.RuneError && size <= 1 || unicode.IsControl(r) ||
			unicode.Is(unicode.Bidi_Control, r) || r == ' ' || r == ' ' {
			r = '?'
		}
		b.WriteRune(r)
	}
	return b.String()
}

// ps runs ps with kil's columns and the given selection. ps exits with 1
// and prints nothing when no process is selected.
func ps(selection ...string) (string, *exec.Cmd, error) {
	cmd := exec.Command("ps", append([]string{"-ww", "-o", columns()}, selection...)...)
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Start(); err != nil {
		return "", cmd, fmt.Errorf("ps failed: %w", err)
	}
	err := cmd.Wait()
	var exit *exec.ExitError
	if errors.As(err, &exit) && exit.ExitCode() == 1 && stdout.Len() == 0 && stderr.Len() == 0 {
		return "", cmd, nil
	}
	if err != nil {
		return "", cmd, fmt.Errorf("ps failed: %w: %s", err, printable(strings.TrimSpace(stderr.String())))
	}
	return stdout.String(), cmd, nil
}

// List returns every process except self and the ps it runs.
func List(self int) ([]Process, error) {
	out, cmd, err := ps("-A")
	if err != nil {
		return nil, err
	}
	return Parse(out, self, cmd.Process.Pid)
}

// Same reports whether p still runs with the same user and command line, so
// that a PID reused by another process is not signalled.
func Same(p Process) (bool, error) {
	out, _, err := ps("-p", strconv.Itoa(p.PID))
	if err != nil {
		return false, err
	}
	now, err := Parse(out)
	if err != nil {
		return false, err
	}
	return len(now) == 1 && now[0].PID == p.PID && now[0].Identity == p.Identity, nil
}
