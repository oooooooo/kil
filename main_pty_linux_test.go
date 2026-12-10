package main

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"os/exec"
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
	cmd.Env = append(os.Environ(), "KIL_TEST_AS_KIL=1", "KIL_TEST_ARGS="+strings.Join(args, "\n"), "TERM=xterm-256color")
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
