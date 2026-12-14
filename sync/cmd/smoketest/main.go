// Command smoketest checks a running relay end to end by acting as several
// fake replicas. Works against a local relay or the deployed one:
//
//	go run ./cmd/smoketest                                   # ws://localhost:8080
//	go run ./cmd/smoketest -url ws://<alb-dns> -clients 100
//
// Replica IDs get a random prefix, so repeated runs against the same relay
// (and the same DynamoDB table) don't collide.
package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"math/rand"
	"net/http"
	"os"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/coder/websocket"

	"github.com/aidandomondon/cs6650-final-project/sync/protocol"
)

var (
	baseURL  = flag.String("url", "ws://localhost:8080", "relay base URL (ws://host[:port])")
	nClients = flag.Int("clients", 100, "clients for the fan-out latency test")
	nOffline = flag.Int("offline", 1000, "ops drawn while a replica is offline")
	run      = fmt.Sprintf("t%04d", rand.Intn(10000)) // unique prefix per run
	failed   = false
)

var (
	catchupAs = flag.String("catchup", "", "only connect as this replica, report the catch-up, and exit")
	catchupVV = flag.String("vv", "{}", `version vector to send with -catchup, e.g. '{"A":3}'`)
)

func main() {
	flag.Parse()
	if *catchupAs != "" {
		checkCatchup()
		return
	}
	fmt.Printf("relay %s, run %s\n\n", *baseURL, run)

	step("health check", testHealth)
	step("live forwarding", testLiveForwarding)
	step("duplicates and out-of-order ops", testDuplicates)
	step("offline catch-up", testOfflineCatchup)
	step("reconnect ack", testReconnectAck)
	step("first message must be hello", testBadHello)
	step(fmt.Sprintf("fan-out latency, %d clients", *nClients), testFanout)

	if failed {
		fmt.Println("\nSOME CHECKS FAILED")
		os.Exit(1)
	}
	fmt.Println("\nALL CHECKS PASSED")
}

// ---- tests ----

func testHealth() error {
	resp, err := http.Get(httpURL("/healthz"))
	if err != nil {
		return err
	}
	resp.Body.Close()
	if resp.StatusCode != 200 {
		return fmt.Errorf("status %d", resp.StatusCode)
	}
	return nil
}

func testLiveForwarding() error {
	a, _, _ := mustConnect(id("A"), nil)
	b, _, _ := mustConnect(id("B"), nil)
	defer a.close()
	defer b.close()

	a.send(protocol.Ops(strokes(id("A"), 0, 3)))
	if ack := a.expect(protocol.TypeAck); ack.VV[id("A")] != 3 {
		return fmt.Errorf("A's ack = %v, want 3", ack.VV)
	}
	got := b.expect(protocol.TypeOps)
	if len(got.Ops) != 3 {
		return fmt.Errorf("B received %d ops, want 3", len(got.Ops))
	}
	if a.quiet(300*time.Millisecond) != nil {
		return fmt.Errorf("A received its own ops back")
	}
	return a.err()
}

func testDuplicates() error {
	a, _, _ := mustConnect(id("D"), nil)
	b, _, _ := mustConnect(id("E"), nil)
	defer a.close()
	defer b.close()
	r := id("D")

	a.send(protocol.Ops(strokes(r, 0, 2)))
	a.expect(protocol.TypeAck)
	b.expect(protocol.TypeOps)

	a.send(protocol.Ops(strokes(r, 0, 2))) // resend: ack was "lost"
	if ack := a.expect(protocol.TypeAck); ack.VV[r] != 2 {
		return fmt.Errorf("ack after duplicate = %v, want 2", ack.VV)
	}
	a.send(protocol.Ops(strokes(r, 5, 6))) // skips 2..4
	if ack := a.expect(protocol.TypeAck); ack.VV[r] != 2 {
		return fmt.Errorf("ack after out-of-order op = %v, want 2 (op ignored)", ack.VV)
	}
	if m := b.quiet(300 * time.Millisecond); m != nil {
		return fmt.Errorf("B got %d ops that should have been ignored", len(m.Ops))
	}
	return a.err()
}

func testOfflineCatchup() error {
	a, _, _ := mustConnect(id("F"), nil)
	defer a.close()
	b, _, _ := mustConnect(id("G"), nil)
	vvB := protocol.VersionVector{} // B has seen nothing from F yet
	b.close()                       // B goes offline

	// A draws while B is offline, in batches like a real client would.
	r := id("F")
	for i := 0; i < *nOffline; i += 100 {
		a.send(protocol.Ops(strokes(r, i, min(i+100, *nOffline))))
		a.expect(protocol.TypeAck)
	}

	start := time.Now()
	b, ops, _ := mustConnect(id("G"), vvB) // B reconnects
	elapsed := time.Since(start)
	defer b.close()

	got := countFrom(ops, r)
	fmt.Printf("    caught up %d ops in %v (target < 1s)\n", got, elapsed.Round(time.Millisecond))
	if got != *nOffline {
		return fmt.Errorf("catch-up had %d of A's ops, want %d", got, *nOffline)
	}
	if elapsed > time.Second {
		return fmt.Errorf("catch-up took %v, target < 1s", elapsed)
	}

	// A replica that already has most of them gets only the rest.
	c, ops, _ := mustConnect(id("H"), protocol.VersionVector{r: *nOffline - 10})
	defer c.close()
	if got := countFrom(ops, r); got != 10 {
		return fmt.Errorf("partial catch-up had %d ops, want 10", got)
	}
	return nil
}

func testReconnectAck() error {
	r := id("R")
	a, _, _ := mustConnect(r, nil)
	a.send(protocol.Ops(strokes(r, 0, 3)))
	a.expect(protocol.TypeAck)
	a.close()

	// A drew 2 more strokes offline (vv says 5) but the relay only has 3.
	a, _, ack := mustConnect(r, protocol.VersionVector{r: 5})
	defer a.close()
	if ack[r] != 3 {
		return fmt.Errorf("reconnect ack = %v, want 3 (so A resends 3 and 4)", ack)
	}
	a.send(protocol.Ops(strokes(r, 3, 5)))
	if ack := a.expect(protocol.TypeAck); ack.VV[r] != 5 {
		return fmt.Errorf("ack after resend = %v, want 5", ack.VV)
	}
	return a.err()
}

func testBadHello() error {
	c := dial()
	defer c.close()
	c.send(protocol.Ops(strokes(id("X"), 0, 1)))
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	_, _, err := c.conn.Read(ctx)
	if websocket.CloseStatus(err) != websocket.StatusPolicyViolation {
		return fmt.Errorf("got %v, want the relay to close the connection", err)
	}
	return nil
}

// One replica draws; every other client measures how long each stroke takes
// to arrive. All clients run on this machine, so one clock times everything.
func testFanout() error {
	sender := id("S")
	vv := relayVV() // skip catch-up: start everyone at the current state
	var clients []*client
	for i := 0; i < *nClients; i++ {
		c, _, _ := mustConnect(id(fmt.Sprintf("L%03d", i)), vv)
		clients = append(clients, c)
	}
	s, _, _ := mustConnect(sender, vv)
	defer func() {
		for _, c := range append(clients, s) {
			c.close()
		}
	}()

	const nOps = 50
	sentAt := make([]time.Time, nOps)
	var mu sync.Mutex
	var latencies []time.Duration
	var wg sync.WaitGroup
	for _, c := range clients {
		wg.Add(1)
		go func(c *client) {
			defer wg.Done()
			for got := 0; got < nOps; {
				m := c.expect(protocol.TypeOps)
				if c.err() != nil {
					return
				}
				now := time.Now()
				mu.Lock()
				for _, op := range m.Ops {
					latencies = append(latencies, now.Sub(sentAt[op.Seq]))
				}
				mu.Unlock()
				got += len(m.Ops)
			}
		}(c)
	}
	for i := 0; i < nOps; i++ {
		mu.Lock()
		sentAt[i] = time.Now()
		mu.Unlock()
		s.send(protocol.Ops(strokes(sender, i, i+1)))
		s.expect(protocol.TypeAck)
		time.Sleep(20 * time.Millisecond) // ~50 strokes/s
	}
	wg.Wait()

	want := nOps * *nClients
	if len(latencies) != want {
		return fmt.Errorf("delivered %d of %d stroke copies", len(latencies), want)
	}
	sort.Slice(latencies, func(i, j int) bool { return latencies[i] < latencies[j] })
	p := func(q float64) time.Duration {
		return latencies[int(q*float64(len(latencies)-1))].Round(time.Microsecond)
	}
	fmt.Printf("    %d deliveries: p50 %v, p99 %v, max %v (target p99 < 200ms)\n",
		len(latencies), p(0.50), p(0.99), p(1))
	if p(0.99) > 200*time.Millisecond {
		return fmt.Errorf("p99 %v over 200ms", p(0.99))
	}
	return nil
}

// checkCatchup connects once as -catchup with -vv and compares what it
// received with what the relay says it holds (/stats). Used for the relay
// restart test: a fresh replica must get every stroke stored before the restart.
func checkCatchup() {
	var vv protocol.VersionVector
	if err := json.Unmarshal([]byte(*catchupVV), &vv); err != nil {
		fmt.Println("bad -vv:", err)
		os.Exit(1)
	}
	relay := relayVV()
	start := time.Now()
	c, ops, ack := mustConnect(*catchupAs, vv)
	elapsed := time.Since(start)
	c.close()

	got := map[string]int{}
	for _, op := range ops {
		got[op.ReplicaID]++
	}
	fmt.Printf("connected as %s with vv %v\n", *catchupAs, vv)
	fmt.Printf("catch-up: %d ops in %v, ack %v\n\n", len(ops), elapsed.Round(time.Millisecond), ack)
	fmt.Printf("%-12s %8s %8s %8s\n", "replica", "relay", "expected", "received")
	ok := true
	names := []string{}
	for r := range relay {
		names = append(names, r)
	}
	sort.Strings(names)
	for _, r := range names {
		want := max(relay[r]-max(vv[r], 0), 0)
		mark := ""
		if got[r] != want {
			mark, ok = "  <-- MISMATCH", false
		}
		fmt.Printf("%-12s %8d %8d %8d%s\n", r, relay[r], want, got[r], mark)
	}
	if !ok {
		fmt.Println("\nFAIL")
		os.Exit(1)
	}
	fmt.Println("\nPASS: received exactly what this replica lacked")
}

// ---- helpers ----

func step(name string, f func() error) {
	err := f()
	if err != nil {
		failed = true
		fmt.Printf("FAIL  %s: %v\n", name, err)
		return
	}
	fmt.Printf("PASS  %s\n", name)
}

func id(name string) string { return run + "-" + name }

func httpURL(path string) string { return "http" + strings.TrimPrefix(*baseURL, "ws") + path }

func strokes(r string, from, to int) []protocol.Op {
	var ops []protocol.Op
	for i := from; i < to; i++ {
		ops = append(ops, protocol.Op{ReplicaID: r, Seq: i, Lamport: i + 1, Pixels: [][2]int{{i % 100, i / 100}}})
	}
	return ops
}

func countFrom(ops []protocol.Op, r string) int {
	n := 0
	for _, op := range ops {
		if op.ReplicaID == r {
			n++
		}
	}
	return n
}

func relayVV() protocol.VersionVector {
	resp, err := http.Get(httpURL("/stats"))
	if err != nil {
		return nil
	}
	defer resp.Body.Close()
	var s struct {
		VV protocol.VersionVector `json:"vv"`
	}
	json.NewDecoder(resp.Body).Decode(&s)
	return s.VV
}

type client struct {
	conn *websocket.Conn
	mu   sync.Mutex
	e    error
}

func dial() *client {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	conn, _, err := websocket.Dial(ctx, *baseURL+"/ws", nil)
	if err != nil {
		fmt.Println("cannot connect:", err)
		os.Exit(1)
	}
	conn.SetReadLimit(16 << 20)
	return &client{conn: conn}
}

// mustConnect sends hello and returns everything received until catch-up is
// done, plus the ack that follows it.
func mustConnect(replica string, vv protocol.VersionVector) (*client, []protocol.Op, protocol.VersionVector) {
	c := dial()
	c.send(protocol.Hello(replica, vv))
	var ops []protocol.Op
	seen := map[string]bool{}
	for {
		m := c.recv(10 * time.Second)
		if m == nil {
			fmt.Printf("    %s: no catch-up: %v\n", replica, c.err())
			return c, ops, nil
		}
		for _, op := range m.Ops { // live ops may be mixed in; dedupe
			if !seen[op.Key()] {
				seen[op.Key()] = true
				ops = append(ops, op)
			}
		}
		if m.Type == protocol.TypeCatchup && m.Done {
			break
		}
	}
	ack := c.expect(protocol.TypeAck)
	return c, ops, ack.VV
}

func (c *client) send(m protocol.Message) {
	b, _ := protocol.Encode(m)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := c.conn.Write(ctx, websocket.MessageText, b); err != nil {
		c.fail(fmt.Errorf("write: %w", err))
	}
}

func (c *client) recv(timeout time.Duration) *protocol.Message {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	_, b, err := c.conn.Read(ctx)
	if err != nil {
		c.fail(fmt.Errorf("read: %w", err))
		return nil
	}
	m, err := protocol.Decode(b)
	if err != nil {
		c.fail(err)
		return nil
	}
	return &m
}

// expect returns the next message, recording an error if it is not of type typ.
func (c *client) expect(typ string) protocol.Message {
	m := c.recv(5 * time.Second)
	if m == nil {
		return protocol.Message{}
	}
	if m.Type != typ {
		c.fail(fmt.Errorf("got %s message, want %s", m.Type, typ))
	}
	return *m
}

// quiet returns a message if one arrives within d, or nil if none does.
func (c *client) quiet(d time.Duration) *protocol.Message {
	ctx, cancel := context.WithTimeout(context.Background(), d)
	defer cancel()
	_, b, err := c.conn.Read(ctx)
	if err != nil {
		return nil
	}
	m, _ := protocol.Decode(b)
	return &m
}

func (c *client) fail(err error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.e == nil {
		c.e = err
	}
}

func (c *client) err() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.e
}

func (c *client) close() { c.conn.Close(websocket.StatusNormalClosure, "") }
