package port

import (
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"testing"
	"time"
)

func needLsof(t *testing.T) {
	t.Helper()
	if _, err := exec.LookPath("lsof"); err != nil {
		t.Skip("lsof is not installed")
	}
}

func listen(t *testing.T, network, addr string) int {
	t.Helper()
	l, err := net.Listen(network, addr)
	if err != nil {
		t.Skipf("cannot listen on %s %s: %v", network, addr, err)
	}
	t.Cleanup(func() { _ = l.Close() })
	return l.Addr().(*net.TCPAddr).Port
}

func TestHoldersFindsTheListeningProcess(t *testing.T) {
	needLsof(t)
	p := listen(t, "tcp4", "127.0.0.1:0")
	pids, err := Holders([]int{p})
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(pids, os.Getpid()) {
		t.Errorf("Holders(%d) = %v, want it to include this process %d", p, pids, os.Getpid())
	}
}

func TestHoldersFindsAnIPv6Listener(t *testing.T) {
	needLsof(t)
	p := listen(t, "tcp6", "[::1]:0")
	pids, err := Holders([]int{p})
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(pids, os.Getpid()) {
		t.Errorf("Holders(%d) = %v, want this process", p, pids)
	}
}

// A process connected to the port, as a browser open on a dev server, holds
// a socket whose remote end is the port; it is not the port's holder.
func TestHoldersLeavesOutAClientOfThePort(t *testing.T) {
	needLsof(t)
	l, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Skip(err)
	}
	t.Cleanup(func() { _ = l.Close() })
	p := l.Addr().(*net.TCPAddr).Port
	if _, err := exec.LookPath("bash"); err != nil {
		t.Skip("bash is not installed")
	}
	client := exec.Command("bash", "-c", "exec 3<>/dev/tcp/127.0.0.1/"+strconv.Itoa(p)+"; sleep 30")
	if err := client.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = client.Process.Kill()
		_ = client.Wait()
	})
	// The client is connected once the listener accepts it.
	_ = l.(*net.TCPListener).SetDeadline(time.Now().Add(5 * time.Second))
	conn, err := l.Accept()
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close() }()
	pids, err := Holders([]int{p})
	if err != nil {
		t.Fatal(err)
	}
	if slices.Contains(pids, client.Process.Pid) {
		t.Errorf("Holders(%d) = %v, includes the client %d", p, pids, client.Process.Pid)
	}
	if !slices.Contains(pids, os.Getpid()) {
		t.Errorf("Holders(%d) = %v, want the listener %d", p, pids, os.Getpid())
	}
}

func TestHoldersOfAFreePortIsEmpty(t *testing.T) {
	needLsof(t)
	l, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Skip(err)
	}
	p := l.Addr().(*net.TCPAddr).Port
	_ = l.Close()
	pids, err := Holders([]int{p})
	if err != nil || len(pids) != 0 {
		t.Errorf("Holders(free port) = %v, %v; want none and no error", pids, err)
	}
}

// When KIL_TEST_LISTEN_FILE is set, this test is a process holding a TCP
// port, which it writes to that file.
func TestListenerChild(t *testing.T) {
	file := os.Getenv("KIL_TEST_LISTEN_FILE")
	if file == "" {
		t.Skip("run by the tests that look for it")
	}
	l, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		panic(err)
	}
	if err := os.WriteFile(file+".tmp", []byte(strconv.Itoa(l.Addr().(*net.TCPAddr).Port)), 0o600); err != nil {
		panic(err)
	}
	if err := os.Rename(file+".tmp", file); err != nil {
		panic(err)
	}
	time.Sleep(time.Minute)
}

// startListener starts a process holding a TCP port and returns its PID
// and the port.
func startListener(t *testing.T) (pid, port int) {
	t.Helper()
	file := filepath.Join(t.TempDir(), "port")
	cmd := exec.Command(os.Args[0], "-test.run=^TestListenerChild$")
	cmd.Env = append(os.Environ(), "KIL_TEST_LISTEN_FILE="+file)
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
	})
	for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		if b, err := os.ReadFile(file); err == nil {
			port, err := strconv.Atoi(string(b))
			if err != nil {
				t.Fatal(err)
			}
			return cmd.Process.Pid, port
		}
		if time.Now().After(deadline) {
			t.Fatal("the listener did not start")
		}
	}
}

func TestHoldersOfSeveralPortsFindsEachHolder(t *testing.T) {
	needLsof(t)
	a, portA := startListener(t)
	b, portB := startListener(t)
	pids, err := Holders([]int{portA, portB})
	if err != nil {
		t.Fatal(err)
	}
	slices.Sort(pids)
	want := []int{min(a, b), max(a, b)}
	if !slices.Equal(pids, want) {
		t.Errorf("Holders(%d, %d) = %v, want %v", portA, portB, pids, want)
	}
}

func TestHoldersWithoutLsofIsAnError(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	if _, err := Holders([]int{3000}); err == nil {
		t.Error("Holders without lsof gave no error")
	}
}
