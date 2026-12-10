package main

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

// When KIL_TEST_AS_KIL is set, the test binary is kil itself, with the
// arguments in KIL_TEST_ARGS, one per line.
func TestMain(m *testing.M) {
	if os.Getenv("KIL_TEST_AS_KIL") != "" {
		args := []string{"kil"}
		if a := os.Getenv("KIL_TEST_ARGS"); a != "" {
			args = append(args, strings.Split(a, "\n")...)
		}
		os.Args = args
		main()
		return
	}
	os.Exit(m.Run())
}

func openPTY(t *testing.T) (master, slave *os.File) {
	t.Helper()
	master, err := os.OpenFile("/dev/ptmx", os.O_RDWR|syscall.O_NOCTTY, 0)
	if err != nil {
		t.Skipf("no pseudo-terminal: %v", err)
	}
	fd := int(master.Fd())
	if err := unix.IoctlSetPointerInt(fd, unix.TIOCSPTLCK, 0); err != nil {
		t.Fatal(err)
	}
	n, err := unix.IoctlGetInt(fd, unix.TIOCGPTN)
	if err != nil {
		t.Fatal(err)
	}
	slave, err = os.OpenFile(fmt.Sprintf("/dev/pts/%d", n), os.O_RDWR|syscall.O_NOCTTY, 0)
	if err != nil {
		t.Fatal(err)
	}
	return master, slave
}

// ptyKil is kil running as its own process on a pseudo-terminal of 100x24.
type ptyKil struct {
	t       *testing.T
	cmd     *exec.Cmd
	master  *os.File
	initial *unix.Termios
	done    chan struct{}
	err     error

	mu  sync.Mutex
	out bytes.Buffer
}

// startPTYKil starts kil with args in exact mode, so that a test's tag
// matches only the test's own processes.
func startPTYKil(t *testing.T, args ...string) *ptyKil {
	t.Helper()
	return startPTYKilEnv(t, []string{"TERM=xterm-256color"}, args...)
}

// startPTYKilEnv starts kil as startPTYKil does, with env added to its
// environment.
func startPTYKilEnv(t *testing.T, env []string, args ...string) *ptyKil {
	t.Helper()
	args = append([]string{"-e"}, args...)
	master, slave := openPTY(t)
	if err := unix.IoctlSetWinsize(int(master.Fd()), unix.TIOCSWINSZ, &unix.Winsize{Row: 24, Col: 100}); err != nil {
		t.Fatal(err)
	}
	initial, err := unix.IoctlGetTermios(int(master.Fd()), unix.TCGETS)
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(os.Args[0])
	cmd.Env = append(os.Environ(), "KIL_TEST_AS_KIL=1", "KIL_TEST_ARGS="+strings.Join(args, "\n"))
	cmd.Env = append(cmd.Env, env...)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = slave, slave, slave
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true, Setctty: true, Ctty: 0}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	_ = slave.Close()
	k := &ptyKil{t: t, cmd: cmd, master: master, initial: initial, done: make(chan struct{})}
	go func() {
		buf := make([]byte, 4096)
		for {
			n, err := master.Read(buf)
			k.mu.Lock()
			k.out.Write(buf[:n])
			k.mu.Unlock()
			if err != nil {
				return
			}
		}
	}()
	go func() {
		k.err = cmd.Wait()
		close(k.done)
	}()
	t.Cleanup(func() {
		_ = cmd.Process.Kill()
		<-k.done
		_ = master.Close()
	})
	return k
}

func (k *ptyKil) output() string {
	k.mu.Lock()
	defer k.mu.Unlock()
	return k.out.String()
}

// waitOutput waits until kil has written s to the terminal.
func (k *ptyKil) waitOutput(s string) {
	k.t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !strings.Contains(k.output(), s) {
		if time.Now().After(deadline) {
			k.t.Fatalf("timed out waiting for %q; kil wrote %d bytes, ending with %q", s, len(k.output()), tail(k.output()))
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func tail(s string) string {
	return s[max(len(s)-500, 0):]
}

// exitStatus waits for kil to exit and returns its status, or 128 plus the
// signal that ended it.
func (k *ptyKil) exitStatus() int {
	k.t.Helper()
	select {
	case <-k.done:
	case <-time.After(10 * time.Second):
		k.t.Fatalf("kil did not exit; it wrote %q", tail(k.output()))
	}
	var exit *exec.ExitError
	if errors.As(k.err, &exit) {
		return exit.ExitCode()
	}
	if k.err != nil {
		k.t.Fatal(k.err)
	}
	return 0
}

// restored fails the test unless the terminal is in the mode it had before
// kil started.
func (k *ptyKil) restored() {
	k.t.Helper()
	now, err := unix.IoctlGetTermios(int(k.master.Fd()), unix.TCGETS)
	if err != nil {
		k.t.Fatal(err)
	}
	if *now != *k.initial {
		k.t.Errorf("terminal mode %+v, want it restored to %+v", *now, *k.initial)
	}
}

// raw fails the test unless kil has put the terminal in raw mode, so that
// restored checks that kil restored a mode it changed.
func (k *ptyKil) raw() {
	k.t.Helper()
	now, err := unix.IoctlGetTermios(int(k.master.Fd()), unix.TCGETS)
	if err != nil {
		k.t.Fatal(err)
	}
	if now.Lflag&(unix.ICANON|unix.ECHO) != 0 {
		k.t.Errorf("terminal lflag=%#x, want ICANON and ECHO off while kil runs", now.Lflag)
	}
}

func TestOnATerminalEnterSignalsAndRestoresTheTerminal(t *testing.T) {
	tag := newTag()
	target := startSleeper(t, tag)
	k := startPTYKil(t, tag)
	k.waitOutput(strconv.Itoa(target.pid))
	k.raw()
	if _, err := k.master.WriteString("\r"); err != nil {
		t.Fatal(err)
	}
	if code := k.exitStatus(); code != 0 {
		t.Errorf("exit status %d, want 0; kil wrote %q", code, tail(k.output()))
	}
	if got := target.signalled(t); got != syscall.SIGKILL {
		t.Errorf("process ended by %v, want SIGKILL", got)
	}
	k.restored()
	if out := k.output(); !strings.Contains(out, "sent SIGKILL: ") {
		t.Errorf("kil did not report the signal on the terminal: %q", tail(out))
	}
}

// Ended by a signal while picking, kil restores the terminal rather than
// leave it in raw mode, and ends with 128 plus the signal's number.
func TestOnATerminalSIGTERMRestoresTheTerminal(t *testing.T) {
	for _, s := range []syscall.Signal{syscall.SIGTERM, syscall.SIGHUP, syscall.SIGINT} {
		t.Run(s.String(), func(t *testing.T) {
			tag := newTag()
			target := startSleeper(t, tag)
			k := startPTYKil(t, tag)
			k.waitOutput(strconv.Itoa(target.pid))
			k.raw()
			// A selection is not signalled when kil is ended.
			if _, err := k.master.WriteString("\t"); err != nil {
				t.Fatal(err)
			}
			time.Sleep(100 * time.Millisecond)
			if err := k.cmd.Process.Signal(s); err != nil {
				t.Fatal(err)
			}
			if code := k.exitStatus(); code != 128+int(s) {
				t.Errorf("exit status %d, want %d", code, 128+int(s))
			}
			k.restored()
			time.Sleep(100 * time.Millisecond)
			target.alive(t)
		})
	}
}

func TestOnATerminalEscRestoresTheTerminal(t *testing.T) {
	tag := newTag()
	target := startSleeper(t, tag)
	k := startPTYKil(t, tag)
	k.waitOutput(strconv.Itoa(target.pid))
	k.raw()
	if _, err := k.master.WriteString("\x1b"); err != nil {
		t.Fatal(err)
	}
	if code := k.exitStatus(); code != 130 {
		t.Errorf("exit status %d, want 130", code)
	}
	k.restored()
	target.alive(t)
}

// Alt-A and Shift-Tab arrive from a terminal as escape sequences, which kil
// must read as those keys.
func TestOnATerminalAltASelectsEveryRow(t *testing.T) {
	tag := newTag()
	a := startSleeper(t, tag)
	b := startSleeper(t, tag)
	k := startPTYKil(t, tag)
	k.waitOutput(strconv.Itoa(a.pid))
	k.waitOutput(strconv.Itoa(b.pid))
	if _, err := k.master.WriteString("\x1ba"); err != nil {
		t.Fatal(err)
	}
	time.Sleep(100 * time.Millisecond)
	if _, err := k.master.WriteString("\r"); err != nil {
		t.Fatal(err)
	}
	if code := k.exitStatus(); code != 0 {
		t.Errorf("exit status %d, want 0; kil wrote %q", code, tail(k.output()))
	}
	a.signalled(t)
	b.signalled(t)
}

func TestOnATerminalShiftTabSelectsTheCursorRow(t *testing.T) {
	tag := newTag()
	a := startSleeper(t, tag)
	b := startSleeper(t, tag)
	k := startPTYKil(t, tag)
	k.waitOutput(strconv.Itoa(a.pid))
	k.waitOutput(strconv.Itoa(b.pid))
	// The first frame draws the rows top to bottom.
	first, second := a, b
	if out := k.output(); strings.Index(out, strconv.Itoa(b.pid)) < strings.Index(out, strconv.Itoa(a.pid)) {
		first, second = b, a
	}
	// Shift-Tab selects the first row, Down moves the cursor off it, and
	// Enter signals the selection, not the cursor row.
	if _, err := k.master.WriteString("\x1b[Z\x1b[B"); err != nil {
		t.Fatal(err)
	}
	time.Sleep(100 * time.Millisecond)
	if _, err := k.master.WriteString("\r"); err != nil {
		t.Fatal(err)
	}
	if code := k.exitStatus(); code != 0 {
		t.Errorf("exit status %d, want 0; kil wrote %q", code, tail(k.output()))
	}
	first.signalled(t)
	time.Sleep(100 * time.Millisecond)
	second.alive(t)
}

// Text pasted with a newline in it goes into the query: the newline does not
// act as Enter, which would signal processes the user has not chosen yet.
func TestOnATerminalAPastedNewlineDoesNotSignal(t *testing.T) {
	tag := newTag()
	target := startSleeper(t, tag)
	k := startPTYKil(t, tag)
	k.waitOutput(strconv.Itoa(target.pid))
	if _, err := k.master.WriteString("\x1b[200~x\ry\x1b[201~"); err != nil {
		t.Fatal(err)
	}
	time.Sleep(300 * time.Millisecond)
	select {
	case <-k.done:
		t.Fatalf("kil ended on a pasted newline; it wrote %q", tail(k.output()))
	default:
	}
	if _, err := k.master.WriteString("\x1b"); err != nil {
		t.Fatal(err)
	}
	if code := k.exitStatus(); code != 130 {
		t.Errorf("exit status %d, want 130", code)
	}
	target.alive(t)
}

// attrsOf returns the colors and attributes in effect where each drawing of
// text starts in out, the output of kil to its terminal: the foreground, the
// background, and each attribute, as SGR parameters joined with "|".
func attrsOf(out, text string) []string {
	var plain strings.Builder
	var attrs []string
	fg, bg, flags := "", "", map[string]bool{}
	current := func() string {
		var on []string
		for _, f := range []string{"1", "2", "4", "7"} {
			if flags[f] {
				on = append(on, f)
			}
		}
		return strings.Join(append([]string{fg, bg}, on...), "|")
	}
	for i := 0; i < len(out); i++ {
		if out[i] != 0x1b {
			plain.WriteByte(out[i])
			attrs = append(attrs, current())
			continue
		}
		if i+1 >= len(out) || out[i+1] != '[' {
			i += 2 // a two-byte escape, or a charset choice such as ESC ( B
			continue
		}
		end := i + 2
		for end < len(out) && (out[end] < 0x40 || out[end] > 0x7e) {
			end++
		}
		if end < len(out) && out[end] == 'm' {
			params := strings.Split(out[i+2:end], ";")
			for j := 0; j < len(params); j++ {
				switch p := params[j]; {
				case p == "" || p == "0":
					fg, bg, flags = "", "", map[string]bool{}
				case p == "38" || p == "48":
					n := 3 // 38;5;N
					if j+1 < len(params) && params[j+1] == "2" {
						n = 5 // 38;2;R;G;B
					}
					value := strings.Join(params[j:min(j+n, len(params))], ";")
					if p == "38" {
						fg = value
					} else {
						bg = value
					}
					j += n - 1
				case p == "39":
					fg = ""
				case p == "49":
					bg = ""
				case p == "22":
					flags["1"], flags["2"] = false, false
				case p == "24" || p == "27":
					flags[p[1:]] = false
				case len(p) == 2 && (p[0] == '3' || p[0] == '9'):
					fg = p
				case len(p) == 2 && p[0] == '4' || len(p) == 3 && p[:2] == "10":
					bg = p
				default:
					flags[p] = true
				}
			}
		}
		i = end
	}
	var found []string
	s := plain.String()
	for i := strings.Index(s, text); i >= 0; {
		found = append(found, attrs[i])
		next := strings.Index(s[i+1:], text)
		if next < 0 {
			break
		}
		i += 1 + next
	}
	return found
}

// drawnWith reports whether text was drawn at least once with every one of
// want in effect, each a color or an attribute as attrsOf gives it.
func drawnWith(out, text string, want ...string) bool {
	return slices.ContainsFunc(attrsOf(out, text), func(attrs string) bool {
		in := strings.Split(attrs, "|")
		for _, w := range want {
			if !slices.Contains(in, w) {
				return false
			}
		}
		return true
	})
}

// colorScreen runs kil with env on two processes tagged alike, and returns
// the tag, the PID on the cursor row, and what kil wrote.
func colorScreen(t *testing.T, env ...string) (tag string, cursorPID int, out string) {
	t.Helper()
	tag = newTag()
	a := startSleeper(t, tag)
	b := startSleeper(t, tag)
	k := startPTYKilEnv(t, env, tag)
	k.waitOutput(strconv.Itoa(a.pid))
	k.waitOutput(strconv.Itoa(b.pid))
	time.Sleep(200 * time.Millisecond)
	out = k.output()
	if _, err := k.master.WriteString("\x1b"); err != nil {
		t.Fatal(err)
	}
	k.exitStatus()
	cursorPID = a.pid
	if strings.Index(out, strconv.Itoa(b.pid)) < strings.Index(out, strconv.Itoa(a.pid)) {
		cursorPID = b.pid
	}
	return tag, cursorPID, out
}

// On a terminal with 8 colors, matches and the screen's parts use the basic
// colors, as fzf's 16-color theme does, rather than all coming out alike.
func TestOnAnEightColorTerminalMatchesAreGreen(t *testing.T) {
	tag, cursorPID, out := colorScreen(t, "TERM=xterm", "COLORTERM=", "NO_COLOR=")
	if !drawnWith(out, tag, "32") {
		t.Errorf("no match was drawn green (32); attributes at the tag: %q", attrsOf(out, tag))
	}
	// fzf's cursor row is bright white on gray, which 8 colors turn into
	// white on white, so the cursor row is reversed instead.
	pid := strconv.Itoa(cursorPID)
	if !drawnWith(out, pid, "7") || drawnWith(out, pid, "47") {
		t.Errorf("the cursor row's PID was not reversed (7) with no background; attributes at it: %q", attrsOf(out, pid))
	}
	if !drawnWith(out, "> ", "34") {
		t.Errorf("the prompt was not drawn blue (34); attributes at it: %q", attrsOf(out, "> "))
	}
}

// On a terminal that takes 24-bit colors, the 256-color theme is sent as
// RGB, so terminfo with fewer colors does not turn it into one color.
func TestOnATrueColorTerminalTheThemeIsSentAsRGB(t *testing.T) {
	tag, _, out := colorScreen(t, "TERM=xterm", "COLORTERM=truecolor", "NO_COLOR=")
	// Color 108 is #87AF87.
	if !drawnWith(out, tag, "38;2;135;175;135") {
		t.Errorf("no match was drawn #87AF87; attributes at the tag: %q", attrsOf(out, tag))
	}
}

// With NO_COLOR, the cursor row is reversed and its match also underlined,
// as in fzf, since colors cannot show them.
func TestWithNoColorTheCursorRowIsReversed(t *testing.T) {
	tag, cursorPID, out := colorScreen(t, "TERM=xterm-256color", "NO_COLOR=1")
	if !drawnWith(out, strconv.Itoa(cursorPID), "7") {
		t.Errorf("the cursor row's PID was not reversed (7); attributes at it: %q", attrsOf(out, strconv.Itoa(cursorPID)))
	}
	if !drawnWith(out, tag, "4", "7") {
		t.Errorf("the cursor row's match was not reversed and underlined (4, 7); attributes at the tag: %q", attrsOf(out, tag))
	}
}
