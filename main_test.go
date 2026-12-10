package main

import (
	"bytes"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"os/signal"
	"os/user"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/gdamore/tcell/v2"
)

// When KIL_TEST_SLEEPER is set, this test is a process for kil to find and
// signal: it sleeps with its tag on its command line. With
// KIL_TEST_LISTEN_FILE set, it also listens on a TCP port, the one in
// KIL_TEST_LISTEN_PORT or any, and writes the port to that file. With
// KIL_TEST_CHILD_FILE set, it starts a sleeper of its own, with "child"
// after its tag, and writes the child's PID to that file. With
// KIL_TEST_REEXEC set, SIGUSR1 makes it run again under the same PID with
// "changed" after its tag.
func TestSleeperChild(t *testing.T) {
	if os.Getenv("KIL_TEST_SLEEPER") == "" {
		t.Skip("run by the tests that signal it")
	}
	tag := os.Args[len(os.Args)-1]
	if file := os.Getenv("KIL_TEST_LISTEN_FILE"); file != "" {
		l, err := net.Listen("tcp4", "127.0.0.1:"+os.Getenv("KIL_TEST_LISTEN_PORT"))
		if err != nil {
			panic(err)
		}
		writeFile(file, strconv.Itoa(l.Addr().(*net.TCPAddr).Port))
	}
	if file := os.Getenv("KIL_TEST_CHILD_FILE"); file != "" {
		child := exec.Command(os.Args[0], "-test.run=^TestSleeperChild$", tag+"child")
		child.Env = append(os.Environ(), "KIL_TEST_CHILD_FILE=")
		if err := child.Start(); err != nil {
			panic(err)
		}
		writeFile(file, strconv.Itoa(child.Process.Pid))
	}
	if os.Getenv("KIL_TEST_REEXEC") != "" {
		usr1 := make(chan os.Signal, 1)
		signal.Notify(usr1, syscall.SIGUSR1)
		<-usr1
		env := append(os.Environ(), "KIL_TEST_REEXEC=")
		if err := syscall.Exec(os.Args[0], []string{os.Args[0], "-test.run=^TestSleeperChild$", tag + "changed"}, env); err != nil {
			panic(err)
		}
	}
	time.Sleep(time.Minute)
}

// writeFile writes s to file so that a reader never sees it half written.
func writeFile(file, s string) {
	if err := os.WriteFile(file+".tmp", []byte(s), 0o600); err != nil {
		panic(err)
	}
	if err := os.Rename(file+".tmp", file); err != nil {
		panic(err)
	}
}

// readFile waits for file to be written and returns what it holds.
func readFile(t *testing.T, file string) string {
	t.Helper()
	for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		if b, err := os.ReadFile(file); err == nil {
			return string(b)
		}
		if time.Now().After(deadline) {
			t.Fatalf("%s was not written", file)
		}
	}
}

// gone waits until no process has pid, as for a process this test did not
// start and cannot wait for.
func gone(t *testing.T, pid int) {
	t.Helper()
	for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		out, _ := exec.Command("ps", "-o", "stat=", "-p", strconv.Itoa(pid)).Output()
		if s := strings.TrimSpace(string(out)); s == "" || strings.HasPrefix(s, "Z") {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("process %d was not signalled", pid)
		}
	}
}

// A sleeper is a process started for kil to signal.
type sleeper struct {
	cmd  *exec.Cmd
	pid  int
	done chan struct{}
	err  error
}

// newTag returns a word that only this test's processes have on their
// command lines.
func newTag() string {
	return fmt.Sprintf("kt%x", time.Now().UnixNano())
}

func startSleeper(t *testing.T, args ...string) *sleeper {
	t.Helper()
	return startSleeperEnv(t, nil, args...)
}

func startSleeperEnv(t *testing.T, env []string, args ...string) *sleeper {
	t.Helper()
	cmd := exec.Command(os.Args[0], append([]string{"-test.run=^TestSleeperChild$"}, args...)...)
	cmd.Env = append(append(os.Environ(), "KIL_TEST_SLEEPER=1"), env...)
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	s := &sleeper{cmd: cmd, pid: cmd.Process.Pid, done: make(chan struct{})}
	go func() {
		s.err = cmd.Wait()
		close(s.done)
	}()
	t.Cleanup(func() {
		_ = cmd.Process.Kill()
		<-s.done
	})
	return s
}

// signalled waits for the sleeper to end and returns the signal that ended
// it, failing the test if it does not end.
func (s *sleeper) signalled(t *testing.T) syscall.Signal {
	t.Helper()
	select {
	case <-s.done:
	case <-time.After(5 * time.Second):
		t.Fatalf("process %d was not signalled", s.pid)
	}
	var exit *exec.ExitError
	if !errors.As(s.err, &exit) {
		t.Fatalf("process %d ended without a signal: %v", s.pid, s.err)
	}
	return exit.Sys().(syscall.WaitStatus).Signal()
}

// alive fails the test if the sleeper has ended.
func (s *sleeper) alive(t *testing.T) {
	t.Helper()
	select {
	case <-s.done:
		t.Errorf("process %d was signalled: %v", s.pid, s.err)
	default:
	}
}

// kill ends the sleeper, as a process that exits by itself.
func (s *sleeper) kill() {
	_ = s.cmd.Process.Kill()
	<-s.done
}

// syncBuffer is a buffer kil writes to while the test reads it.
type syncBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.b.Write(p)
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.b.String()
}

// initialised is a screen whose Init the test has already called. Its Show
// holds mu, as the test does while it reads the screen: tcell's simulation
// screen copies the frame in Show without a lock against GetContents.
type initialised struct {
	tcell.SimulationScreen
	mu *sync.Mutex
}

func (initialised) Init() error { return nil }

func (s initialised) Show() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.SimulationScreen.Show()
}

// session is kil running in this process on a simulated 80x25 screen.
type session struct {
	t              *testing.T
	screen         tcell.SimulationScreen
	screenMu       sync.Mutex
	stdout, stderr syncBuffer
	exit           chan int
}

// startKil starts kil with args in exact mode, so that a test's tag matches
// only the test's own processes: matched fuzzily, a tag also matched long
// command lines of other processes of the user, which a test could signal.
func startKil(t *testing.T, args ...string) *session {
	t.Helper()
	return startKilFuzzy(t, append([]string{"-e"}, args...)...)
}

// startKilFuzzy starts kil with args as they are. A test that uses it must
// not signal anything.
func startKilFuzzy(t *testing.T, args ...string) *session {
	t.Helper()
	s := &session{t: t, screen: tcell.NewSimulationScreen("UTF-8"), exit: make(chan int, 1)}
	// The test initialises the screen before kil starts, so that it can
	// read the screen while kil runs.
	if err := s.screen.Init(); err != nil {
		t.Fatal(err)
	}
	go func() {
		s.exit <- run(args, func() (tcell.Screen, error) { return initialised{s.screen, &s.screenMu}, nil }, &s.stdout, &s.stderr)
	}()
	s.waitScreen("Tab: select  Alt-A: all  Enter: ")
	return s
}

// text returns the screen, one line per row with trailing spaces removed.
func (s *session) text() string {
	// GetContents returns the screen's own cells, which Show writes.
	s.screenMu.Lock()
	defer s.screenMu.Unlock()
	cells, w, h := s.screen.GetContents()
	var b strings.Builder
	for y := range h {
		var line strings.Builder
		for x := range w {
			r := cells[y*w+x].Runes
			if len(r) == 0 {
				line.WriteByte(' ')
			} else {
				line.WriteString(string(r))
			}
		}
		b.WriteString(strings.TrimRight(line.String(), " "))
		b.WriteByte('\n')
	}
	return b.String()
}

// waitScreen waits until every one of want is on screen, and fails the test
// with the last screen otherwise.
func (s *session) waitScreen(want ...string) {
	s.t.Helper()
	s.waitScreenFunc(fmt.Sprintf("%q", want), func(screen string) bool {
		for _, w := range want {
			if !strings.Contains(screen, w) {
				return false
			}
		}
		return true
	})
}

func (s *session) waitScreenFunc(what string, ok func(string) bool) {
	s.t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		screen := s.text()
		if ok(screen) {
			return
		}
		if time.Now().After(deadline) {
			s.t.Fatalf("timed out waiting for %s on screen; the screen was:\n%s", what, screen)
		}
		select {
		case code := <-s.exit:
			s.t.Fatalf("kil exited with %d while waiting for %s; stderr: %s\nthe screen was:\n%s", code, what, s.stderr.String(), screen)
		case <-time.After(10 * time.Millisecond):
		}
	}
}

// row returns the screen line showing pid, or "" if none does.
func (s *session) row(pid int) string {
	for line := range strings.Lines(s.text()) {
		fields := strings.Fields(strings.TrimLeft(line, ">+ "))
		if len(fields) > 0 && fields[0] == strconv.Itoa(pid) {
			return strings.TrimSuffix(line, "\n")
		}
	}
	return ""
}

func (s *session) waitRow(pid int, want bool) {
	s.t.Helper()
	s.waitScreenFunc(fmt.Sprintf("row of %d shown=%v", pid, want), func(string) bool {
		return (s.row(pid) != "") == want
	})
}

func (s *session) typeText(text string) {
	for _, r := range text {
		s.screen.InjectKey(tcell.KeyRune, r, tcell.ModNone)
	}
}

func (s *session) key(k tcell.Key) {
	s.screen.InjectKey(k, 0, tcell.ModNone)
}

func (s *session) altA() {
	s.screen.InjectKey(tcell.KeyRune, 'a', tcell.ModAlt)
}

// code waits for kil to exit and returns its exit status.
func (s *session) code() int {
	s.t.Helper()
	select {
	case code := <-s.exit:
		return code
	case <-time.After(10 * time.Second):
		s.t.Fatalf("kil did not exit; the screen was:\n%s", s.text())
		return -1
	}
}

// rowPIDs returns the PIDs of the rows on screen, top to bottom.
func (s *session) rowPIDs() []int {
	var pids []int
	for i, line := range strings.Split(s.text(), "\n") {
		if i < 3 {
			continue
		}
		fields := strings.Fields(strings.TrimLeft(line, ">+ "))
		if len(fields) == 0 {
			continue
		}
		if pid, err := strconv.Atoi(fields[0]); err == nil {
			pids = append(pids, pid)
		}
	}
	return pids
}

// sleepers returns the sleepers in the order of the rows showing them.
func (s *session) inRowOrder(sleepers ...*sleeper) []*sleeper {
	var out []*sleeper
	for _, pid := range s.rowPIDs() {
		for _, sl := range sleepers {
			if sl.pid == pid {
				out = append(out, sl)
			}
		}
	}
	return out
}

func TestEnterSignalsOnlyTheProcessUnderTheCursor(t *testing.T) {
	tag := newTag()
	a := startSleeper(t, tag)
	b := startSleeper(t, tag)
	k := startKil(t, tag)
	k.waitRow(a.pid, true)
	k.waitRow(b.pid, true)
	rows := k.inRowOrder(a, b)
	k.key(tcell.KeyEnter)
	if code := k.code(); code != 0 {
		t.Errorf("exit status %d, want 0; stderr: %s", code, k.stderr.String())
	}
	if got := rows[0].signalled(t); got != syscall.SIGKILL {
		t.Errorf("process ended by %v, want SIGKILL", got)
	}
	time.Sleep(100 * time.Millisecond)
	rows[1].alive(t)
	out := k.stdout.String()
	fields := strings.Fields(out)
	if strings.Count(out, "\n") != 1 || !strings.HasPrefix(out, "sent SIGKILL: ") || len(fields) < 3 ||
		fields[2] != strconv.Itoa(rows[0].pid) || !strings.HasSuffix(out, tag+"\n") {
		t.Errorf("stdout = %q, want one line reporting SIGKILL sent to %d", out, rows[0].pid)
	}
}

func TestDownMovesTheCursorAndShiftTabSelectsUpward(t *testing.T) {
	tag := newTag()
	a := startSleeper(t, tag)
	b := startSleeper(t, tag)
	k := startKil(t, tag)
	k.waitRow(a.pid, true)
	k.waitRow(b.pid, true)
	rows := k.inRowOrder(a, b)
	k.key(tcell.KeyDown)
	k.waitScreenFunc("the cursor on the second row", func(string) bool { return strings.HasPrefix(k.row(rows[1].pid), ">") })
	k.key(tcell.KeyBacktab)
	k.waitScreen("(1)")
	k.waitScreenFunc("the cursor on the first row", func(string) bool { return strings.HasPrefix(k.row(rows[0].pid), ">") })
	k.key(tcell.KeyEnter)
	if code := k.code(); code != 0 {
		t.Errorf("exit status %d, want 0; stderr: %s", code, k.stderr.String())
	}
	rows[1].signalled(t)
	time.Sleep(100 * time.Millisecond)
	rows[0].alive(t)
}

// A process selected under one query stays on screen, pinned, while the user
// types another query, and Enter signals every selection.
func TestSelectionsAcrossQueriesAreSignalledTogether(t *testing.T) {
	tag := newTag()
	first := startSleeper(t, tag+"first")
	second := startSleeper(t, tag+"second")
	other := startSleeper(t, tag+"other")
	k := startKil(t)
	k.typeText(tag + "first")
	k.waitRow(first.pid, true)
	k.waitRow(other.pid, false)
	k.key(tcell.KeyTab)
	k.waitScreen("(1)")
	k.key(tcell.KeyCtrlU)
	k.typeText(tag + "second")
	k.waitRow(second.pid, true)
	if k.row(first.pid) == "" {
		t.Fatalf("the selection made under the first query left the screen:\n%s", k.text())
	}
	k.key(tcell.KeyTab)
	k.waitScreen("(2)")
	k.key(tcell.KeyEnter)
	if code := k.code(); code != 0 {
		t.Errorf("exit status %d, want 0; stderr: %s", code, k.stderr.String())
	}
	first.signalled(t)
	second.signalled(t)
	other.alive(t)
	if out := k.stdout.String(); strings.Count(out, "sent SIGKILL: ") != 2 {
		t.Errorf("stdout = %q, want two reports", out)
	}
}

func TestAltASelectsEveryShownRowAndAgainDeselectsThem(t *testing.T) {
	tag := newTag()
	a := startSleeper(t, tag+"one")
	b := startSleeper(t, tag+"two")
	other := startSleeper(t, "unrelatedsleeper")
	k := startKil(t, tag)
	k.waitRow(a.pid, true)
	k.waitRow(b.pid, true)
	k.altA()
	k.waitScreen("(2)")
	k.altA()
	k.waitScreen("(0)")
	k.altA()
	k.waitScreen("(2)")
	k.key(tcell.KeyEnter)
	if code := k.code(); code != 0 {
		t.Errorf("exit status %d, want 0; stderr: %s", code, k.stderr.String())
	}
	a.signalled(t)
	b.signalled(t)
	other.alive(t)
}

func TestEscAndCtrlCAbortWithoutSignalling(t *testing.T) {
	for _, key := range []tcell.Key{tcell.KeyEscape, tcell.KeyCtrlC} {
		t.Run(tcell.KeyNames[key], func(t *testing.T) {
			tag := newTag()
			target := startSleeper(t, tag)
			k := startKil(t, tag)
			k.waitRow(target.pid, true)
			k.key(tcell.KeyTab)
			k.waitScreen("(1)")
			k.key(key)
			if code := k.code(); code != 130 {
				t.Errorf("exit status %d, want 130", code)
			}
			time.Sleep(100 * time.Millisecond)
			target.alive(t)
			if out := k.stdout.String(); out != "" {
				t.Errorf("stdout = %q, want nothing", out)
			}
		})
	}
}

func TestEnterWithoutAMatchSignalsNothing(t *testing.T) {
	k := startKil(t, newTag()+"nomatch")
	k.waitScreen("\n0/")
	k.key(tcell.KeyEnter)
	if code := k.code(); code != 1 {
		t.Errorf("exit status %d, want 1", code)
	}
	if out := k.stdout.String(); out != "" {
		t.Errorf("stdout = %q, want nothing", out)
	}
}

// A process that exited after kil listed it is not signalled: its PID may
// already belong to another process.
func TestAProcessThatExitedIsSkipped(t *testing.T) {
	tag := newTag()
	target := startSleeper(t, tag)
	k := startKil(t, tag)
	k.waitRow(target.pid, true)
	k.key(tcell.KeyTab)
	k.waitScreen("(1)")
	target.kill()
	k.key(tcell.KeyEnter)
	if code := k.code(); code != 1 {
		t.Errorf("exit status %d, want 1", code)
	}
	if got := k.stderr.String(); !strings.HasPrefix(got, "skipped: process changed or exited: ") || !strings.Contains(got, tag) {
		t.Errorf("stderr = %q, want the process reported as skipped", got)
	}
	if out := k.stdout.String(); out != "" {
		t.Errorf("stdout = %q, want nothing", out)
	}
}

func TestSignalOptionChoosesTheSignal(t *testing.T) {
	for _, args := range [][]string{{"-s", "TERM"}, {"--signal", "15"}, {"--signal=SIGTERM"}} {
		t.Run(strings.Join(args, " "), func(t *testing.T) {
			tag := newTag()
			target := startSleeper(t, tag)
			k := startKil(t, append(args, tag)...)
			k.waitRow(target.pid, true)
			k.waitScreen("Enter: SIGTERM")
			k.key(tcell.KeyEnter)
			if code := k.code(); code != 0 {
				t.Errorf("exit status %d, want 0; stderr: %s", code, k.stderr.String())
			}
			if got := target.signalled(t); got != syscall.SIGTERM {
				t.Errorf("process ended by %v, want SIGTERM", got)
			}
			if out := k.stdout.String(); !strings.HasPrefix(out, "sent SIGTERM: ") {
				t.Errorf("stdout = %q, want SIGTERM reported", out)
			}
		})
	}
}

func TestCtrlRListsAProcessStartedAfterKil(t *testing.T) {
	tag := newTag()
	first := startSleeper(t, tag)
	k := startKil(t, tag)
	k.waitRow(first.pid, true)
	late := startSleeper(t, tag)
	time.Sleep(100 * time.Millisecond)
	if k.row(late.pid) != "" {
		t.Fatalf("a process started after kil was shown before Ctrl-R")
	}
	k.key(tcell.KeyCtrlR)
	k.waitRow(late.pid, true)
	k.key(tcell.KeyEscape)
	k.code()
}

// A selected process that exited stays selected after Ctrl-R, so that Enter
// does not fall back to the cursor row, which the user never chose.
func TestCtrlRKeepsASelectionWhoseProcessExited(t *testing.T) {
	tag := newTag()
	chosen := startSleeper(t, tag+"chosen")
	bystander := startSleeper(t, tag+"bystander")
	k := startKil(t, tag+"chosen")
	k.waitRow(chosen.pid, true)
	k.key(tcell.KeyTab)
	k.waitScreen("(1)")
	k.key(tcell.KeyCtrlU)
	k.typeText(tag + "bystander")
	k.waitRow(bystander.pid, true)
	chosen.kill()
	// A process started now shows only once Ctrl-R has listed again.
	late := startSleeper(t, tag+"bystander")
	k.key(tcell.KeyCtrlR)
	k.waitRow(late.pid, true)
	k.waitScreen("(1)")
	k.waitRow(chosen.pid, true)
	k.key(tcell.KeyEnter)
	if code := k.code(); code != 1 {
		t.Errorf("exit status %d, want 1", code)
	}
	time.Sleep(100 * time.Millisecond)
	bystander.alive(t)
	late.alive(t)
	if got := k.stderr.String(); !strings.HasPrefix(got, "skipped: process changed or exited: ") || !strings.Contains(got, tag+"chosen") {
		t.Errorf("stderr = %q, want the exited selection reported as skipped", got)
	}
}

// A process that runs another program under the same PID after kil listed it
// is not signalled: it is no longer what the user chose.
func TestAProcessThatChangedItsCommandLineIsSkipped(t *testing.T) {
	tag := newTag()
	target := startSleeperEnv(t, []string{"KIL_TEST_REEXEC=1"}, tag)
	k := startKil(t, tag)
	k.waitRow(target.pid, true)
	k.key(tcell.KeyTab)
	k.waitScreen("(1)")
	if err := target.cmd.Process.Signal(syscall.SIGUSR1); err != nil {
		t.Fatal(err)
	}
	for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		out, _ := exec.Command("ps", "-ww", "-o", "args=", "-p", strconv.Itoa(target.pid)).Output()
		if strings.Contains(string(out), tag+"changed") {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the process did not change its command line")
		}
	}
	k.key(tcell.KeyEnter)
	if code := k.code(); code != 1 {
		t.Errorf("exit status %d, want 1", code)
	}
	time.Sleep(100 * time.Millisecond)
	target.alive(t)
	if got := k.stderr.String(); !strings.HasPrefix(got, "skipped: process changed or exited: ") {
		t.Errorf("stderr = %q, want the process reported as skipped", got)
	}
}

// Killing a parent gives its child a new parent. A child selected with its
// parent is still the process the user chose, and is signalled too.
func TestAChildSelectedAfterItsParentIsSignalledToo(t *testing.T) {
	tag := newTag()
	file := filepath.Join(t.TempDir(), "child")
	parent := startSleeperEnv(t, []string{"KIL_TEST_CHILD_FILE=" + file}, tag+"parent")
	child, err := strconv.Atoi(readFile(t, file))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = syscall.Kill(child, syscall.SIGKILL) })
	k := startKil(t, tag+"parent")
	k.waitRow(parent.pid, true)
	k.key(tcell.KeyTab)
	k.waitScreen("(1)")
	k.key(tcell.KeyCtrlU)
	k.typeText(tag + "parentchild")
	k.waitRow(child, true)
	k.key(tcell.KeyTab)
	k.waitScreen("(2)")
	k.key(tcell.KeyEnter)
	if code := k.code(); code != 0 {
		t.Errorf("exit status %d, want 0; stderr: %s", code, k.stderr.String())
	}
	parent.signalled(t)
	gone(t, child)
}

// listener starts a sleeper listening on port, or on any port if it is 0,
// and returns it with its port.
func listener(t *testing.T, tag string, port int) (*sleeper, int) {
	t.Helper()
	if _, err := exec.LookPath("lsof"); err != nil {
		t.Skip("lsof is not installed")
	}
	file := filepath.Join(t.TempDir(), "port")
	env := []string{"KIL_TEST_LISTEN_FILE=" + file}
	if port != 0 {
		env = append(env, "KIL_TEST_LISTEN_PORT="+strconv.Itoa(port))
	}
	s := startSleeperEnv(t, env, tag)
	port, err := strconv.Atoi(readFile(t, file))
	if err != nil {
		t.Fatal(err)
	}
	return s, port
}

func TestPortListsOnlyItsHolder(t *testing.T) {
	tag := newTag()
	holder, port := listener(t, tag, 0)
	other := startSleeper(t, tag)
	k := startKil(t, ":"+strconv.Itoa(port))
	k.waitRow(holder.pid, true)
	if k.row(other.pid) != "" {
		t.Errorf("a process not holding the port is listed:\n%s", k.text())
	}
	k.waitScreen("\n1/1 ")
	k.key(tcell.KeyEnter)
	if code := k.code(); code != 0 {
		t.Errorf("exit status %d, want 0; stderr: %s", code, k.stderr.String())
	}
	holder.signalled(t)
	other.alive(t)
}

func TestPortWithAQueryFiltersItsHolders(t *testing.T) {
	tag := newTag()
	holder, port := listener(t, tag, 0)
	k := startKil(t, ":"+strconv.Itoa(port), tag+"nomatch")
	k.waitScreen("\n0/1 ")
	k.key(tcell.KeyCtrlW)
	k.typeText(tag)
	k.waitRow(holder.pid, true)
	k.key(tcell.KeyEscape)
	k.code()
	holder.alive(t)
}

// Ctrl-R looks the port up again, so a server restarted on it is listed.
func TestCtrlRLooksThePortUpAgain(t *testing.T) {
	tag := newTag()
	first, port := listener(t, tag, 0)
	k := startKil(t, ":"+strconv.Itoa(port))
	k.waitRow(first.pid, true)
	first.kill()
	second, _ := listener(t, tag, port)
	k.key(tcell.KeyCtrlR)
	k.waitRow(second.pid, true)
	k.waitRow(first.pid, false)
	k.waitScreen("\n1/1 ")
	k.key(tcell.KeyEscape)
	k.code()
}

func TestPortWithoutAHolderSaysSo(t *testing.T) {
	if _, err := exec.LookPath("lsof"); err != nil {
		t.Skip("lsof is not installed")
	}
	l, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Skip(err)
	}
	port := strconv.Itoa(l.Addr().(*net.TCPAddr).Port)
	_ = l.Close()
	var stdout, stderr syncBuffer
	code := run([]string{":" + port}, func() (tcell.Screen, error) {
		t.Error("kil opened the screen with nothing to list")
		return tcell.NewSimulationScreen("UTF-8"), nil
	}, &stdout, &stderr)
	if code != 1 {
		t.Errorf("exit status %d, want 1", code)
	}
	want := "kil: no process found listening on TCP port " + port + " (try sudo for other users' processes)\n"
	if got := stderr.String(); got != want {
		t.Errorf("stderr = %q, want %q", got, want)
	}
}

func TestUsageErrors(t *testing.T) {
	for _, tc := range []struct {
		args []string
		want string
	}{
		{[]string{"-x"}, "kil: unknown option: -x"},
		{[]string{"--bogus"}, "kil: unknown option: --bogus"},
		{[]string{"-s"}, "kil: option needs a value: -s"},
		{[]string{"-s", "BOGUS"}, "kil: invalid signal: BOGUS"},
		{[]string{"--signal="}, "kil: invalid signal: "},
		{[]string{":abc"}, "kil: invalid port: :abc"},
		{[]string{":0"}, "kil: invalid port: :0"},
		{[]string{":65536"}, "kil: invalid port: :65536"},
	} {
		t.Run(strings.Join(tc.args, " "), func(t *testing.T) {
			var stdout, stderr syncBuffer
			code := run(tc.args, func() (tcell.Screen, error) {
				t.Error("kil opened the screen after a usage error")
				return tcell.NewSimulationScreen("UTF-8"), nil
			}, &stdout, &stderr)
			if code != 2 {
				t.Errorf("exit status %d, want 2", code)
			}
			if want := tc.want + "\nTry 'kil -h'.\n"; stderr.String() != want {
				t.Errorf("stderr = %q, want %q", stderr.String(), want)
			}
		})
	}
}

func TestHelp(t *testing.T) {
	for _, arg := range []string{"-h", "--help"} {
		var stdout, stderr syncBuffer
		code := run([]string{arg}, nil, &stdout, &stderr)
		if code != 0 || !strings.HasPrefix(stdout.String(), "Usage: kil") || stderr.String() != "" {
			t.Errorf("kil %s: status %d, stdout %q, stderr %q", arg, code, stdout.String(), stderr.String())
		}
	}
}

// After --, an argument that looks like an option or a port is part of the
// query.
func TestDoubleDashEndsOptions(t *testing.T) {
	k := startKil(t, "--", "-s", ":1")
	k.waitScreen("> -s :1")
	k.key(tcell.KeyEscape)
	k.code()
}

func TestExactOptionMatchesSubstringsOnly(t *testing.T) {
	tag := newTag()
	target := startSleeper(t, tag+"abc")
	fuzzy := startKilFuzzy(t, tag+"ac")
	fuzzy.waitRow(target.pid, true)
	fuzzy.key(tcell.KeyEscape)
	fuzzy.code()

	exact := startKilFuzzy(t, "-e", tag+"ac")
	exact.waitScreen("\n0/")
	if exact.row(target.pid) != "" {
		t.Errorf("-e matched %q fuzzily:\n%s", tag+"ac", exact.text())
	}
	exact.key(tcell.KeyCtrlU)
	exact.typeText(tag[3:] + "ab")
	exact.waitRow(target.pid, true)
	exact.key(tcell.KeyEscape)
	exact.code()
}

// The PID column stays on screen when the match is past the right edge, so
// the user can tell which process a row is.
func TestThePIDStaysOnScreenWhenTheMatchIsFarRight(t *testing.T) {
	tag := newTag()
	target := startSleeper(t, strings.Repeat("x", 150), tag)
	k := startKil(t, tag)
	k.waitRow(target.pid, true)
	me, err := user.Current()
	if err != nil {
		t.Fatal(err)
	}
	if row := k.row(target.pid); !strings.Contains(row, tag) || !strings.Contains(row, " "+me.Username+" ") {
		t.Errorf("row = %q, want it to show the PID, the user %q, and the match %q", row, me.Username, tag)
	}
	k.key(tcell.KeyEscape)
	k.code()
}

func TestControlCharactersInACommandLineShowAsQuestionMarks(t *testing.T) {
	tag := newTag()
	// ps on Linux shows ESC and BEL as "?" itself, but prints a
	// bidirectional control as it is.
	target := startSleeper(t, tag+"\x1b[2J\x07\u202eend")
	k := startKil(t, tag)
	k.waitRow(target.pid, true)
	if row := k.row(target.pid); !strings.Contains(row, tag+"?[2J??end") {
		t.Errorf("row = %q, want the control characters shown as ?", row)
	}
	k.key(tcell.KeyEscape)
	k.code()
}

// The query is edited with readline's keys.
func TestQueryEditingKeys(t *testing.T) {
	k := startKil(t, "abc def")
	k.waitScreen("> abc def")
	k.key(tcell.KeyCtrlW)
	k.waitScreen("> abc\n")
	k.key(tcell.KeyCtrlA)
	k.typeText("x")
	k.waitScreen("> xabc\n")
	k.key(tcell.KeyCtrlK)
	k.waitScreen("> x\n")
	k.key(tcell.KeyBackspace2)
	k.waitScreenFunc("an empty query", func(s string) bool { return strings.HasPrefix(s, ">\n") })
	k.key(tcell.KeyEscape)
	k.code()
}

func TestWithoutATerminalKilSaysSo(t *testing.T) {
	var stdout, stderr syncBuffer
	code := run(nil, func() (tcell.Screen, error) { return nil, errors.New("open /dev/tty: no such device") }, &stdout, &stderr)
	if code != 1 {
		t.Errorf("exit status %d, want 1", code)
	}
	if want := "kil: cannot open the terminal: open /dev/tty: no such device\n"; stderr.String() != want {
		t.Errorf("stderr = %q, want %q", stderr.String(), want)
	}
}

func TestWithoutPsKilSaysSo(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	var stdout, stderr syncBuffer
	code := run(nil, func() (tcell.Screen, error) {
		t.Error("kil opened the screen without a process list")
		return tcell.NewSimulationScreen("UTF-8"), nil
	}, &stdout, &stderr)
	if code != 1 {
		t.Errorf("exit status %d, want 1", code)
	}
	if got := stderr.String(); !strings.HasPrefix(got, "kil: listing processes failed: ") || strings.Count(got, "\n") != 1 {
		t.Errorf("stderr = %q, want one line saying listing processes failed", got)
	}
}

func TestPortWithoutLsofKilSaysSo(t *testing.T) {
	ps, err := exec.LookPath("ps")
	if err != nil {
		t.Skip(err)
	}
	dir := t.TempDir()
	if err := os.Symlink(ps, filepath.Join(dir, "ps")); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir)
	var stdout, stderr syncBuffer
	code := run([]string{":3000"}, func() (tcell.Screen, error) {
		t.Error("kil opened the screen without lsof")
		return tcell.NewSimulationScreen("UTF-8"), nil
	}, &stdout, &stderr)
	if code != 1 {
		t.Errorf("exit status %d, want 1", code)
	}
	if got := stderr.String(); !strings.HasPrefix(got, "kil: lsof failed: ") || strings.Count(got, "\n") != 1 {
		t.Errorf("stderr = %q, want one line saying lsof failed", got)
	}
}

// A terminal too narrow for the prompt still shows kil, which still quits.
func TestATinyTerminalDoesNotStopKil(t *testing.T) {
	k := startKil(t, "a long query")
	k.screen.SetSize(2, 2)
	k.typeText("x")
	time.Sleep(100 * time.Millisecond)
	k.key(tcell.KeyEscape)
	if code := k.code(); code != 130 {
		t.Errorf("exit status %d, want 130", code)
	}
}

// A match in the PID column on a narrow terminal is drawn without scrolling
// the command line.
func TestAMatchInThePIDColumnOnANarrowTerminal(t *testing.T) {
	tag := newTag()
	target := startSleeper(t, tag)
	k := startKil(t, strconv.Itoa(target.pid))
	k.waitScreen("Tab: select")
	k.screen.SetSize(12, 6)
	k.typeText(" ")
	time.Sleep(100 * time.Millisecond)
	k.key(tcell.KeyEscape)
	if code := k.code(); code != 130 {
		t.Errorf("exit status %d, want 130", code)
	}
	target.alive(t)
}

// A long command line, as Java's with its class path, is drawn at once even
// when the match is at its end.
func TestALongCommandLineIsDrawnQuickly(t *testing.T) {
	tag := newTag()
	target := startSleeper(t, strings.Repeat("x", 30000), tag)
	start := time.Now()
	k := startKil(t, tag)
	k.waitRow(target.pid, true)
	if elapsed := time.Since(start); elapsed > time.Second {
		t.Errorf("the row took %v to show, want under a second", elapsed)
	}
	if row := k.row(target.pid); !strings.Contains(row, tag) {
		t.Errorf("row = %q, want it to show the match", row)
	}
	k.key(tcell.KeyEscape)
	k.code()
}

// fg and bg are the colors of the cell at column x on the line of the screen
// that contains text.
func (s *session) colorsAt(text string, x int) (fg, bg tcell.Color) {
	s.t.Helper()
	s.screenMu.Lock()
	defer s.screenMu.Unlock()
	cells, w, h := s.screen.GetContents()
	for y := range h {
		var line strings.Builder
		for _, c := range cells[y*w : (y+1)*w] {
			line.WriteString(string(c.Runes))
		}
		if strings.Contains(line.String(), text) {
			fg, bg, _ = cells[y*w+x].Style.Decompose()
			return fg, bg
		}
	}
	s.t.Fatalf("no line contains %q", text)
	return
}

// The screen uses fzf's default 256-color theme, as the fzf-based kil did,
// and colors the PID and USER columns.
func TestTheScreenIsColoredAsFzf(t *testing.T) {
	tag := newTag()
	a := startSleeper(t, tag)
	b := startSleeper(t, tag)
	k := startKil(t, tag)
	k.waitRow(a.pid, true)
	k.waitRow(b.pid, true)
	k.key(tcell.KeyTab)
	k.waitScreen("(1)")
	// Tab selected the first row and moved the cursor to the second.
	order := k.inRowOrder(a, b)
	selected, focused := k.row(order[0].pid), k.row(order[1].pid)
	user := strings.Fields(strings.TrimLeft(selected, ">+ "))[1]
	pidX := strings.Index(selected, strconv.Itoa(order[0].pid))
	userX := strings.Index(selected, user)
	tagX := strings.Index(selected, tag)
	focusedTagX := strings.Index(focused, tag)
	color := tcell.PaletteColor
	for _, c := range []struct {
		name   string
		line   string
		x      int
		fg, bg tcell.Color
	}{
		{"prompt", "> " + tag, 0, color(110), tcell.ColorDefault},
		{"info", "2/", 0, color(144), tcell.ColorDefault},
		{"header", "Tab: select", 0, color(109), tcell.ColorDefault},
		{"selection mark", selected, 1, color(168), tcell.ColorDefault},
		{"PID", selected, pidX, color(179), tcell.ColorDefault},
		{"USER", selected, userX, color(73), tcell.ColorDefault},
		{"match", selected, tagX, color(108), tcell.ColorDefault},
		{"cursor mark", focused, 0, color(161), color(236)},
		{"match under the cursor", focused, focusedTagX, color(151), color(236)},
	} {
		fg, bg := k.colorsAt(c.line, c.x)
		if fg != c.fg || bg != c.bg {
			t.Errorf("%s: colors %v on %v, want %v on %v", c.name, fg, bg, c.fg, c.bg)
		}
	}
	// As in fzf, the cursor row's background reaches the last column, past
	// the end of the command line.
	k.screen.SetSize(400, 25)
	k.typeText(" ")
	k.waitScreenFunc("the cursor row's background at column 399", func(string) bool {
		_, bg := k.colorsAt(" "+strconv.Itoa(order[1].pid)+" ", 399)
		return bg == color(236)
	})
	k.key(tcell.KeyEscape)
	k.code()
}

// -v and --version print the version Go recorded in the kil that go build
// or go install made, the one `go version -m` shows.
func TestVersionIsTheOneGoRecorded(t *testing.T) {
	bin := filepath.Join(t.TempDir(), "kil")
	if out, err := exec.Command("go", "build", "-o", bin, ".").CombinedOutput(); err != nil {
		t.Fatalf("go build: %v\n%s", err, out)
	}
	out, err := exec.Command("go", "version", "-m", bin).Output()
	if err != nil {
		t.Fatal(err)
	}
	// The line "mod <module path> <version> ..." gives kil's version.
	var want string
	for line := range strings.Lines(string(out)) {
		if fields := strings.Fields(line); len(fields) >= 3 && fields[0] == "mod" {
			want = fields[2]
		}
	}
	if want == "" {
		t.Fatalf("go version -m shows no module version:\n%s", out)
	}
	for _, flag := range []string{"-v", "--version"} {
		var stdout, stderr bytes.Buffer
		cmd := exec.Command(bin, flag)
		cmd.Stdout, cmd.Stderr = &stdout, &stderr
		err := cmd.Run()
		if err != nil || stdout.String() != "kil "+want+"\n" || stderr.Len() > 0 {
			t.Errorf("kil %s: %v, stdout %q, stderr %q; want stdout %q", flag, err, stdout.String(), stderr.String(), "kil "+want+"\n")
		}
	}
	if !strings.Contains(usage, "-v, --version") {
		t.Error("the usage does not mention -v, --version")
	}
}
