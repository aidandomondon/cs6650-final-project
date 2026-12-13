package replica

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestSecondOpenOfSameLogIsRefused(t *testing.T) {
	path := filepath.Join(t.TempDir(), "alice.log")
	a, err := Open("alice", path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Open("alice", path); !errors.Is(err, ErrInUse) {
		t.Fatalf("second Open err=%v, want ErrInUse", err)
	}
	// The failed attempt must not have disturbed the first replica or its log.
	if _, err := a.Draw([][2]int{{1, 1}}); err != nil {
		t.Fatal(err)
	}
	if err := a.Close(); err != nil {
		t.Fatal(err)
	}
	b, err := Open("alice", path)
	if err != nil {
		t.Fatalf("Open after Close: %v", err)
	}
	defer b.Close()
	if b.Status().Ops != 1 {
		t.Fatalf("ops=%d, want 1", b.Status().Ops)
	}
}

func TestCloseTwiceIsSafe(t *testing.T) {
	r, err := Open("a", filepath.Join(t.TempDir(), "a.log"))
	if err != nil {
		t.Fatal(err)
	}
	if err := r.Close(); err != nil {
		t.Fatal(err)
	}
	r.Close() // must not panic or release a lock someone else now holds
}

func TestCorruptLogGivesActionableErrorAndReleasesLock(t *testing.T) {
	path := filepath.Join(t.TempDir(), "a.log")
	os.WriteFile(path, []byte("{\"t\":\"ack\",\"n\":1}\ngarbage\n{\"t\":\"ack\",\"n\":2}\n"), 0o644)
	_, err := Open("a", path)
	if err == nil || !strings.Contains(err.Error(), "move the file aside") {
		t.Fatalf("err=%v, want a corrupt-log error that says what to do", err)
	}
	// After the user moves the damaged file aside, a fresh start works, so the
	// failed Open must not have left the lock held.
	os.Rename(path, path+".bak")
	r, err := Open("a", path)
	if err != nil {
		t.Fatalf("Open after moving file aside: %v", err)
	}
	r.Close()
}

// Re-run the test binary as a second process, exactly like starting a second
// `replica -id alice -dir data`. It must be refused while the first is running.
func TestSecondProcessIsRefused(t *testing.T) {
	path := filepath.Join(t.TempDir(), "alice.log")
	run := func() (string, error) {
		cmd := exec.Command(os.Args[0], "-test.run=^TestHelperProcess$")
		cmd.Env = append(os.Environ(), "REPLICA_HELPER_LOG="+path)
		out, err := cmd.CombinedOutput()
		return string(out), err
	}

	first, err := Open("alice", path)
	if err != nil {
		t.Fatal(err)
	}
	out, err := run()
	var ee *exec.ExitError
	if !errors.As(err, &ee) || ee.ExitCode() != 3 || !strings.Contains(out, "in use") {
		t.Fatalf("second process should be refused (exit 3, 'in use'); err=%v out=%q", err, out)
	}
	if _, err := first.Draw([][2]int{{5, 5}}); err != nil {
		t.Fatal(err)
	}
	first.Close()

	out, err = run()
	if err != nil || !strings.Contains(out, "OPENED") {
		t.Fatalf("after the first process exits, a new one should open; err=%v out=%q", err, out)
	}
	again, err := Open("alice", path)
	if err != nil {
		t.Fatal(err)
	}
	defer again.Close()
	if again.Status().Ops != 1 {
		t.Fatalf("ops=%d, want 1", again.Status().Ops)
	}
}

// TestHelperProcess is not a test: it is the body of the second process above.
func TestHelperProcess(t *testing.T) {
	path := os.Getenv("REPLICA_HELPER_LOG")
	if path == "" {
		return
	}
	r, err := Open("alice", path)
	if err != nil {
		fmt.Println("ERR:", err)
		os.Exit(3)
	}
	r.Close()
	fmt.Println("OPENED")
	os.Exit(0)
}
