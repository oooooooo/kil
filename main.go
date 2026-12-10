// Command kil filters processes interactively and signals the chosen ones.
package main

import (
	"errors"
	"fmt"
	"io"
	"os"
	"runtime/debug"
	"slices"
	"strconv"
	"strings"
	"syscall"

	"github.com/gdamore/tcell/v2"

	"github.com/oooooooo/kil/internal/picker"
	"github.com/oooooooo/kil/internal/port"
	"github.com/oooooooo/kil/internal/proc"
	"github.com/oooooooo/kil/internal/sig"
	"github.com/oooooooo/kil/internal/ui"
)

const usage = `Usage: kil [options] [:PORT...] [--] [query...]

Filter processes interactively and send a signal to the chosen ones.
The arguments after the options are joined with spaces into the initial
query. :PORT, as :3000, lists only the processes listening on that TCP port.

Keys:
  Tab / Shift-Tab   select the row and move down / up
  Alt-A             select every row shown; again, deselect them
  Enter             signal the selected rows, or the cursor row
  Esc / Ctrl-C      quit without signalling
  Ctrl-R            read the process list again
  Up / Down         move the cursor; the query is edited with readline keys

Options:
  -e, --exact       match plain terms exactly, as fzf --exact
  -s, --signal SIG  signal to send, as 15 or TERM (default: KILL)
  -h, --help        show this help
  -v, --version     show the version
  --                treat the remaining arguments as the query

Exit status: 0 every chosen process was signalled; 1 nothing was chosen,
or some process was skipped or failed; 2 usage error; 130 quit with Esc or
Ctrl-C; 128+n ended by signal n.
`

func main() {
	os.Exit(run(os.Args[1:], tcell.NewScreen, os.Stdout, os.Stderr))
}

type options struct {
	exact  bool
	signal syscall.Signal
	ports  []int
	query  string
}

var (
	errHelp    = errors.New("help")
	errVersion = errors.New("version")
)

func parseArgs(args []string) (options, error) {
	opts := options{signal: syscall.SIGKILL}
	for len(args) > 0 {
		arg := args[0]
		name, value, hasValue := strings.Cut(arg, "=")
		switch {
		case arg == "--":
			args = args[1:]
			opts.query = strings.Join(args, " ")
			return opts, nil
		case arg == "-h" || arg == "--help":
			return opts, errHelp
		case arg == "-v" || arg == "--version":
			return opts, errVersion
		case arg == "-e" || arg == "--exact":
			opts.exact = true
		case arg == "-s" || name == "--signal":
			if !hasValue {
				if len(args) < 2 {
					return opts, fmt.Errorf("option needs a value: %s", arg)
				}
				value = args[1]
				args = args[1:]
			}
			s, err := sig.Parse(value)
			if err != nil {
				return opts, err
			}
			opts.signal = s
		case strings.HasPrefix(arg, ":"):
			p, err := strconv.Atoi(arg[1:])
			if err != nil || p < 1 || p > 65535 {
				return opts, fmt.Errorf("invalid port: %s", arg)
			}
			opts.ports = append(opts.ports, p)
		case strings.HasPrefix(arg, "-") && arg != "-":
			return opts, fmt.Errorf("unknown option: %s", arg)
		default:
			opts.query = strings.Join(args, " ")
			return opts, nil
		}
		args = args[1:]
	}
	return opts, nil
}

func run(args []string, newScreen func() (tcell.Screen, error), stdout, stderr io.Writer) int {
	opts, err := parseArgs(args)
	if errors.Is(err, errHelp) {
		_, _ = io.WriteString(stdout, usage)
		return 0
	}
	if errors.Is(err, errVersion) {
		_, _ = fmt.Fprintf(stdout, "kil %s\n", version())
		return 0
	}
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "kil: %v\nTry 'kil -h'.\n", err)
		return 2
	}

	// listed keeps every process listed, by item ID, so that a selection a
	// reload no longer lists is still checked before it is signalled.
	listed := map[string]proc.Process{}
	list := func() ([]picker.Item, error) { return listItems(opts.ports, listed) }
	items, err := list()
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "kil: %v\n", err)
		return 1
	}
	if len(opts.ports) > 0 && len(items) == 0 {
		_, _ = fmt.Fprintf(stderr, "kil: no process found listening on TCP port %s (try sudo for other users' processes)\n", joinPorts(opts.ports))
		return 1
	}

	screen, err := newScreen()
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "kil: cannot open the terminal: %v\n", err)
		return 1
	}
	result, err := ui.Run(screen, ui.Options{
		Items: items, Query: opts.query, Exact: opts.exact,
		Signal: sig.Name(opts.signal), Reload: list,
	})
	switch {
	case err != nil:
		_, _ = fmt.Fprintf(stderr, "kil: cannot open the terminal: %v\n", err)
		return 1
	case result.Signal != 0:
		return 128 + int(result.Signal)
	case result.Aborted:
		return 130
	case len(result.Targets) == 0:
		return 1
	}
	return send(result.Targets, listed, opts.signal, stdout, stderr)
}

// listItems lists the processes, only those listening on ports if any are
// given, as picker items, and adds them to listed.
func listItems(ports []int, listed map[string]proc.Process) ([]picker.Item, error) {
	procs, err := proc.List(os.Getpid())
	if err != nil {
		return nil, fmt.Errorf("listing processes failed: %w", err)
	}
	if len(ports) > 0 {
		holders, err := port.Holders(ports)
		if err != nil {
			return nil, err
		}
		procs = slices.DeleteFunc(procs, func(p proc.Process) bool { return !slices.Contains(holders, p.PID) })
	}
	items := make([]picker.Item, len(procs))
	for i, p := range procs {
		id := strconv.Itoa(p.PID) + "\x00" + p.Identity
		listed[id] = p
		items[i] = picker.Item{ID: id, Text: p.Line, Frozen: p.Frozen}
	}
	return items, nil
}

func joinPorts(ports []int) string {
	s := make([]string, len(ports))
	for i, p := range ports {
		s[i] = strconv.Itoa(p)
	}
	return strings.Join(s, ", ")
}

// send signals each target that still runs as listed, and reports each one.
// It returns 0 if every target was signalled and 1 otherwise.
func send(targets []picker.Item, listed map[string]proc.Process, s syscall.Signal, stdout, stderr io.Writer) int {
	code := 0
	for _, t := range targets {
		p := listed[t.ID]
		same, err := proc.Same(p)
		if err == nil && !same {
			_, _ = fmt.Fprintf(stderr, "skipped: process changed or exited: %s\n", t.Text)
			code = 1
			continue
		}
		if err == nil {
			err = syscall.Kill(p.PID, s)
		}
		if err != nil {
			_, _ = fmt.Fprintf(stderr, "failed: %v: %s\n", err, t.Text)
			code = 1
			continue
		}
		_, _ = fmt.Fprintf(stdout, "sent %s: %s\n", sig.Name(s), t.Text)
	}
	return code
}

// version returns the version Go records in a build: a module version for
// go install of a tagged version, and otherwise a pseudo-version with the
// commit, marked "+dirty" for a tree with changes. A build without the
// module's version or its VCS information records "(devel)".
func version() string {
	if info, ok := debug.ReadBuildInfo(); ok && info.Main.Version != "" {
		return info.Main.Version
	}
	return "(devel)"
}
