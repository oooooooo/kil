package proc

import (
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"
)

func TestParseLaysOutPIDUserAndCommandLine(t *testing.T) {
	out := "    1     0 root     /sbin/init splash\n" +
		"12345     1 alice    sleep 100\n"
	procs, err := Parse(out)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{
		"    1 root  /sbin/init splash",
		"12345 alice sleep 100",
	}
	if len(procs) != len(want) {
		t.Fatalf("got %d processes, want %d", len(procs), len(want))
	}
	for i, p := range procs {
		if p.Line != want[i] {
			t.Errorf("line %d = %q, want %q", i, p.Line, want[i])
		}
		if got := p.Line[:p.Frozen]; got != want[i][:12] {
			t.Errorf("frozen part of line %d = %q, want the PID and user columns %q", i, got, want[i][:12])
		}
	}
	if procs[1].PID != 12345 {
		t.Errorf("PID = %d, want 12345", procs[1].PID)
	}
}

// kil hides itself and the ps it runs, which match the query typed as
// kil's arguments.
func TestParseHidesTheGivenPIDs(t *testing.T) {
	out := "100 1 me kil node\n" +
		"101 100 me ps -A\n" +
		"102 100 me node server.js\n"
	procs, err := Parse(out, 100, 101)
	if err != nil {
		t.Fatal(err)
	}
	if len(procs) != 1 || procs[0].PID != 102 {
		t.Errorf("got %+v, want only PID 102", procs)
	}
}

// A process can put escape sequences in its command line; written to the
// terminal as they are, they could repaint kil's screen.
func TestParseShowsControlCharactersAsQuestionMarks(t *testing.T) {
	out := "7 1 me evil \x1b[2Jcleared\tx\u202ereversed\xff\n"
	procs, err := Parse(out)
	if err != nil || len(procs) != 1 {
		t.Fatalf("Parse = %+v, %v; want one process", procs, err)
	}
	if got, want := procs[0].Line, "7 me evil ?[2Jcleared?x?reversed?"; got != want {
		t.Errorf("line = %q, want %q", got, want)
	}
}

func TestParseRejectsALineWithoutAPID(t *testing.T) {
	if _, err := Parse("abc 1 me sleep\n"); err == nil {
		t.Error("Parse accepted a line whose PID is not a number")
	}
}

// The check before signalling must tell a process from another one that
// reused its PID, so the identity covers the user and the command line.
func TestIdentityDiffersWhenTheCommandLineDiffers(t *testing.T) {
	a, _ := Parse("7 1 me sleep 1\n")
	b, _ := Parse("7 1 me sleep 2\n")
	if len(a) != 1 || len(b) != 1 {
		t.Fatalf("Parse gave %d and %d processes, want 1 each", len(a), len(b))
	}
	if a[0].Identity == b[0].Identity {
		t.Error("two command lines gave the same identity")
	}
}

// When KIL_TEST_SLEEPER is set, this test is a process for the others to
// find: it sleeps with its tag on its command line.
func TestSleeperChild(t *testing.T) {
	if os.Getenv("KIL_TEST_SLEEPER") == "" {
		t.Skip("run by the tests that look for it")
	}
	time.Sleep(time.Minute)
}

func startSleeper(t *testing.T, tag string) *exec.Cmd {
	t.Helper()
	cmd := exec.Command(os.Args[0], "-test.run=^TestSleeperChild$", tag)
	cmd.Env = append(os.Environ(), "KIL_TEST_SLEEPER=1")
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
	})
	return cmd
}

func TestListFindsARunningProcessAndCheckFindsItAgain(t *testing.T) {
	tag := "proctest" + time.Now().Format("150405.000000000")
	sleeper := startSleeper(t, tag)
	procs, err := List(os.Getpid())
	if err != nil {
		t.Fatal(err)
	}
	var found *Process
	for i, p := range procs {
		if p.PID == sleeper.Process.Pid {
			found = &procs[i]
		}
		if p.PID == os.Getpid() {
			t.Error("List included the calling process")
		}
		if p.PPID == os.Getpid() && strings.Contains(p.Line, "ps -ww -o "+columns()) {
			t.Errorf("List included the ps it ran: %q", p.Line)
		}
	}
	if found == nil || !strings.Contains(found.Line, tag) {
		t.Fatalf("List did not find the sleeper with %q: %+v", tag, found)
	}
	same, err := Same(*found)
	if err != nil || !same {
		t.Errorf("Same(sleeper) = %v, %v; want true", same, err)
	}

	_ = sleeper.Process.Kill()
	_ = sleeper.Wait()
	same, err = Same(*found)
	if err != nil || same {
		t.Errorf("Same(exited sleeper) = %v, %v; want false without an error", same, err)
	}
}
