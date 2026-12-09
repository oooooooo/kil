package sig

import (
	"syscall"
	"testing"
)

func TestParseAcceptsNumbersAndNames(t *testing.T) {
	for _, tc := range []struct {
		in   string
		want syscall.Signal
	}{
		{"9", syscall.SIGKILL},
		{"KILL", syscall.SIGKILL},
		{"SIGKILL", syscall.SIGKILL},
		{"term", syscall.SIGTERM},
		{"SigHup", syscall.SIGHUP},
		{"15", syscall.SIGTERM},
		// Signal 0 checks that a process exists and signals nothing, as
		// with kill -0, which makes a dry run.
		{"0", 0},
	} {
		got, err := Parse(tc.in)
		if err != nil || got != tc.want {
			t.Errorf("Parse(%q) = %v, %v; want %v", tc.in, got, err, tc.want)
		}
	}
}

func TestParseRejectsWhatIsNotASignal(t *testing.T) {
	for _, in := range []string{"", "FOO", "SIG", "-9", "999", "9x", " 9"} {
		if got, err := Parse(in); err == nil {
			t.Errorf("Parse(%q) = %v, want an error", in, got)
		}
	}
}

func TestName(t *testing.T) {
	for _, tc := range []struct {
		in   syscall.Signal
		want string
	}{
		{syscall.SIGKILL, "SIGKILL"},
		{syscall.SIGTERM, "SIGTERM"},
		{0, "signal 0"},
	} {
		if got := Name(tc.in); got != tc.want {
			t.Errorf("Name(%d) = %q, want %q", tc.in, got, tc.want)
		}
	}
}
