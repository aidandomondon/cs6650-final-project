// Command demo is the scripted end-to-end check for the replica client.
//
// It starts the real relay (or uses one that is already running), runs two
// replicas in this process, takes Alice offline, draws on both sides,
// reconnects, restarts Alice from her log, and checks at each step that the
// replicas hold the same board. It prints timings and exits 0 on PASS, 1 on FAIL.
//
//	go run ./cmd/demo -relay-dir ../../relay-wt/sync
//	go run ./cmd/demo -relay-url ws://localhost:18082/ws
package main

import (
	"context"
	"flag"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"time"

	"github.com/aidandomondon/cs6650-final-project/replica"
)

var failed bool

func check(name string, ok bool, detail string) {
	mark := "PASS"
	if !ok {
		mark = "FAIL"
		failed = true
	}
	fmt.Printf("  [%s] %s", mark, name)
	if detail != "" {
		fmt.Printf("  (%s)", detail)
	}
	fmt.Println()
}

func main() {
	relayDir := flag.String("relay-dir", "../../relay-wt/sync", "folder of the relay module (has cmd/relay); the demo builds and runs it")
	relayURL := flag.String("relay-url", "", "use an already-running relay, e.g. ws://localhost:18082/ws (skips starting one)")
	port := flag.Int("port", 18083, "port for the relay the demo starts")
	online := flag.Int("online", 20, "strokes each replica draws while both are online")
	offline := flag.Int("offline", 50, "strokes each replica draws while Alice is offline")
	flag.Parse()

	url := *relayURL
	if url == "" {
		stop, u, err := startRelay(*relayDir, *port)
		if err != nil {
			fmt.Fprintln(os.Stderr, "could not start the relay:", err)
			fmt.Fprintln(os.Stderr, "start it yourself and pass -relay-url, e.g. ws://localhost:18082/ws")
			os.Exit(2)
		}
		defer stop()
		url = u
	}

	dir, err := os.MkdirTemp("", "replica-demo-")
	if err != nil {
		fatal(err)
	}
	defer os.RemoveAll(dir)

	open := func(id string) (*replica.Replica, *replica.Client) {
		r, err := replica.Open(id, filepath.Join(dir, id+".log"))
		if err != nil {
			fatal(err)
		}
		return r, replica.NewClient(r, url, nil)
	}
	_, alice := open("alice")
	_, bob := open("bob")
	defer bob.Close()

	// stroke returns a short, distinct horizontal segment for stroke n.
	stroke := func(n int) [][2]int {
		y := n % 80
		x := (n * 7) % 100
		return [][2]int{{x, y}, {x + 1, y}, {x + 2, y}}
	}

	fmt.Println("== 1. connect and sync an empty board ==")
	alice.Connect()
	bob.Connect()
	check("both replicas connected and synced", waitSynced(alice, bob), "")

	fmt.Printf("\n== 2. both online, %d strokes each ==\n", *online)
	var lat []time.Duration
	for i := 0; i < *online; i++ {
		lat = append(lat, drawAndWaitFor(alice, bob, stroke(i)))
		lat = append(lat, drawAndWaitFor(bob, alice, stroke(1000+i)))
	}
	ok, took := converged(alice, bob, 15*time.Second)
	check("hashes equal", ok, fmt.Sprintf("settled in %s", took.Round(time.Millisecond)))
	check("op count", len(alice.Ops()) == 2**online && len(bob.Ops()) == 2**online,
		fmt.Sprintf("alice=%d bob=%d, want %d", len(alice.Ops()), len(bob.Ops()), 2**online))
	p50, p95, max := percentiles(lat)
	fmt.Printf("  propagation delay, draw to visible on the peer: p50=%s p95=%s max=%s (%d samples)\n", p50, p95, max, len(lat))

	fmt.Printf("\n== 3. Alice goes offline; %d strokes each ==\n", *offline)
	alice.Disconnect()
	waitFor(func() bool { return !alice.Connected() }, 2*time.Second)
	for i := 0; i < *offline; i++ {
		if _, err := alice.Draw(stroke(2000 + i)); err != nil {
			fatal(err)
		}
		if _, err := bob.Draw(stroke(3000 + i)); err != nil {
			fatal(err)
		}
	}
	time.Sleep(300 * time.Millisecond) // give any wrongly-sent op time to show up
	check("Alice queued her edits", len(alice.Pending()) == *offline, fmt.Sprintf("pending=%d, want %d", len(alice.Pending()), *offline))
	check("boards diverged while offline", alice.Hash() != bob.Hash(), "")
	check("Bob has none of Alice's offline strokes", countFrom(bob, "alice") == *online, fmt.Sprintf("bob holds %d alice ops, want %d", countFrom(bob, "alice"), *online))

	fmt.Println("\n== 4. Alice reconnects ==")
	alice.Connect()
	ok, took = converged(alice, bob, 20*time.Second)
	total := 2**online + 2**offline
	check("hashes equal after reconnect", ok, fmt.Sprintf("converged %s after Connect()", took.Round(time.Millisecond)))
	check("Alice's queue drained", len(alice.Pending()) == 0, fmt.Sprintf("pending=%d", len(alice.Pending())))
	check("op count", len(alice.Ops()) == total && len(bob.Ops()) == total, fmt.Sprintf("alice=%d bob=%d, want %d", len(alice.Ops()), len(bob.Ops()), total))
	check("same pixels on both boards", len(alice.Pixels()) == len(bob.Pixels()), fmt.Sprintf("%d pixels", len(alice.Pixels())))
	fmt.Printf("  catch-up: %d ops each way converged in %s\n", *offline, took.Round(time.Millisecond))

	fmt.Println("\n== 5. Alice restarts from her log ==")
	before := alice.Hash()
	nextBefore := alice.Status().NextSeq
	alice.Close()
	_, alice2 := open("alice")
	defer alice2.Close()
	check("state rebuilt from the log (same hash)", alice2.Hash() == before, "")
	op, err := alice2.Draw(stroke(4000))
	if err != nil {
		fatal(err)
	}
	check("sequence continues, no ID reused", op.Seq == nextBefore, fmt.Sprintf("new seq=%d, want %d", op.Seq, nextBefore))
	alice2.Connect()
	ok, took = converged(alice2, bob, 15*time.Second)
	check("converges again after restart", ok, fmt.Sprintf("%s", took.Round(time.Millisecond)))

	fmt.Println()
	if failed {
		fmt.Println("RESULT: FAIL")
		os.Exit(1)
	}
	fmt.Printf("RESULT: PASS  (final hash %s)\n", alice2.Hash()[:12])
}

func fatal(err error) {
	fmt.Fprintln(os.Stderr, "error:", err)
	os.Exit(2)
}

// waitSynced waits until both clients are connected with nothing unacknowledged.
func waitSynced(cs ...*replica.Client) bool {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	for _, c := range cs {
		if err := c.WaitSynced(ctx); err != nil {
			return false
		}
	}
	return true
}

// converged polls until both replicas have the same hash and no pending ops.
func converged(a, b *replica.Client, timeout time.Duration) (bool, time.Duration) {
	start := time.Now()
	for time.Since(start) < timeout {
		if a.Hash() == b.Hash() && len(a.Pending()) == 0 && len(b.Pending()) == 0 {
			return true, time.Since(start)
		}
		time.Sleep(5 * time.Millisecond)
	}
	return false, time.Since(start)
}

// drawAndWaitFor draws on src and returns how long until dst holds the op.
func drawAndWaitFor(src, dst *replica.Client, px [][2]int) time.Duration {
	op, err := src.Draw(px)
	if err != nil {
		fatal(err)
	}
	start := time.Now()
	for time.Since(start) < 10*time.Second {
		for _, o := range dst.Ops() {
			if o.ReplicaID == op.ReplicaID && o.Seq == op.Seq {
				return time.Since(start)
			}
		}
		time.Sleep(time.Millisecond)
	}
	return 10 * time.Second
}

func countFrom(c *replica.Client, id string) int {
	n := 0
	for _, o := range c.Ops() {
		if o.ReplicaID == id {
			n++
		}
	}
	return n
}

func waitFor(cond func() bool, timeout time.Duration) {
	for start := time.Now(); time.Since(start) < timeout && !cond(); {
		time.Sleep(10 * time.Millisecond)
	}
}

func percentiles(d []time.Duration) (p50, p95, max time.Duration) {
	if len(d) == 0 {
		return
	}
	s := append([]time.Duration(nil), d...)
	sort.Slice(s, func(i, j int) bool { return s[i] < s[j] })
	r := func(x time.Duration) time.Duration { return x.Round(100 * time.Microsecond) }
	return r(s[len(s)/2]), r(s[len(s)*95/100]), r(s[len(s)-1])
}

// startRelay builds the relay from dir, runs it on port and waits for /healthz.
func startRelay(dir string, port int) (stop func(), url string, err error) {
	tmp, err := os.MkdirTemp("", "relay-bin-")
	if err != nil {
		return nil, "", err
	}
	bin := filepath.Join(tmp, "relay")
	if runtime.GOOS == "windows" {
		bin += ".exe"
	}
	build := exec.Command("go", "build", "-o", bin, "./cmd/relay")
	build.Dir = dir
	if out, err := build.CombinedOutput(); err != nil {
		os.RemoveAll(tmp)
		return nil, "", fmt.Errorf("building relay in %s: %v\n%s", dir, err, out)
	}
	cmd := exec.Command(bin, "-addr", fmt.Sprintf(":%d", port))
	if err := cmd.Start(); err != nil {
		os.RemoveAll(tmp)
		return nil, "", err
	}
	stop = func() {
		cmd.Process.Kill()
		cmd.Wait()
		os.RemoveAll(tmp)
	}
	health := fmt.Sprintf("http://127.0.0.1:%d/healthz", port)
	for start := time.Now(); time.Since(start) < 15*time.Second; time.Sleep(100 * time.Millisecond) {
		if resp, err := http.Get(health); err == nil {
			resp.Body.Close()
			fmt.Printf("relay started on :%d\n\n", port)
			return stop, fmt.Sprintf("ws://127.0.0.1:%d/ws", port), nil
		}
	}
	stop()
	return nil, "", fmt.Errorf("relay did not become healthy at %s", health)
}
