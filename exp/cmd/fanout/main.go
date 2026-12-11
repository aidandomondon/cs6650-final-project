// Command fanout measures how long a stroke takes to reach the other clients
// as the number of clients on one relay grows (report target: 100 clients,
// p99 delivery under 200 ms). All clients run in this process, so one clock
// times both the send and every receive.
//
// Modes:
//
//   - one:  one client draws 50 strokes at 50/s, the other N receive them
//     (same as the relay smoketest's fan-out check)
//
//   - all:  all N clients draw, each at -rate strokes/s for -dur, and every
//     client receives everyone else's strokes
//
//     go run ./cmd/fanout -url ws://<alb-dns> -mode all -clients 10,25,50,100,200
package main

import (
	"context"
	"encoding/csv"
	"flag"
	"fmt"
	"log"
	"math/rand"
	"os"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/aidandomondon/cs6650-final-project/exp/wire"
)

var (
	url  = flag.String("url", "ws://localhost:8080", "relay base URL")
	mode = flag.String("mode", "all", "one (single writer) or all (every client draws)")
	rate = flag.Float64("rate", 1, "strokes per second per client (mode all)")
	dur  = flag.Duration("dur", 20*time.Second, "how long clients draw (mode all)")
)

func main() {
	counts := flag.String("clients", "10,25,50,100,200", "client counts")
	reps := flag.Int("reps", 3, "runs per client count")
	out := flag.String("out", "fanout.csv", "CSV output")
	flag.Parse()

	f, err := os.Create(*out)
	if err != nil {
		log.Fatal(err)
	}
	defer f.Close()
	w := csv.NewWriter(f)
	defer w.Flush()
	w.Write([]string{"mode", "clients", "rep", "expected", "delivered", "lost",
		"p50_ms", "p95_ms", "p99_ms", "max_ms", "deliveries_per_s"})

	for _, s := range strings.Split(*counts, ",") {
		n, _ := strconv.Atoi(s)
		for rep := 1; rep <= *reps; rep++ {
			r := runOnce(n)
			fmt.Printf("mode=%s clients=%-4d rep=%d delivered=%d/%d p50=%sms p95=%sms p99=%sms max=%sms (%.0f/s)\n",
				*mode, n, rep, r.delivered, r.expected, wire.Ms(r.p50), wire.Ms(r.p95), wire.Ms(r.p99), wire.Ms(r.max), r.perSec)
			w.Write([]string{*mode, s, strconv.Itoa(rep), strconv.Itoa(r.expected), strconv.Itoa(r.delivered),
				strconv.Itoa(r.expected - r.delivered), wire.Ms(r.p50), wire.Ms(r.p95), wire.Ms(r.p99), wire.Ms(r.max),
				fmt.Sprintf("%.0f", r.perSec)})
			w.Flush()
			time.Sleep(2 * time.Second) // let the relay settle between runs
		}
	}
}

type result struct {
	expected, delivered int
	p50, p95, p99, max  time.Duration
	perSec              float64
}

func runOnce(n int) result {
	run := fmt.Sprintf("fo%04d", rand.Intn(10000))
	vv, err := wire.RelayVV(*url)
	if err != nil {
		log.Fatal(err)
	}

	// Connect everyone first, starting at the relay's current state.
	total := n
	if *mode == "one" {
		total = n + 1 // n listeners + 1 sender
	}
	conns := make([]*wire.Conn, total)
	ids := make([]string, total)
	var wg sync.WaitGroup
	for i := range conns {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			ids[i] = fmt.Sprintf("%s-c%04d", run, i)
			c, err := wire.Dial(context.Background(), *url)
			if err != nil {
				log.Fatalf("dial: %v", err)
			}
			if _, _, err := c.Hello(ids[i], vv); err != nil {
				log.Fatalf("hello: %v", err)
			}
			conns[i] = c
		}(i)
	}
	wg.Wait()
	defer func() {
		for _, c := range conns {
			c.Close()
		}
	}()

	// Who draws, and how many strokes each.
	var senders []int
	perSender := 0
	if *mode == "one" {
		senders, perSender = []int{n}, 50
	} else {
		for i := 0; i < n; i++ {
			senders = append(senders, i)
		}
		perSender = int(*rate * dur.Seconds())
	}
	expected := len(senders) * perSender * (total - 1)

	var mu sync.Mutex
	sentAt := map[string]time.Time{}
	var lat []time.Duration

	// Receivers: record the latency of every stroke from another client.
	var recv sync.WaitGroup
	quietFor := 5 * time.Second
	for i, c := range conns {
		recv.Add(1)
		go func(i int, c *wire.Conn) {
			defer recv.Done()
			for {
				m, err := c.Recv(quietFor)
				if err != nil {
					return // no more strokes coming
				}
				if m.Type != "ops" {
					continue
				}
				now := time.Now()
				mu.Lock()
				for _, op := range m.Ops {
					if op.ReplicaID == ids[i] {
						continue
					}
					if t, ok := sentAt[op.Key()]; ok {
						lat = append(lat, now.Sub(t))
					}
				}
				mu.Unlock()
			}
		}(i, c)
	}

	// Senders: draw at a steady rate, each starting at a random offset.
	interval := time.Duration(float64(time.Second) / *rate)
	if *mode == "one" {
		interval = 20 * time.Millisecond // 50 strokes/s
	}
	start := time.Now()
	var send sync.WaitGroup
	for _, i := range senders {
		send.Add(1)
		go func(i int) {
			defer send.Done()
			time.Sleep(time.Duration(rand.Int63n(int64(interval))))
			for seq := 0; seq < perSender; seq++ {
				op := wire.Strokes(ids[i], seq, seq+1)
				mu.Lock()
				sentAt[op[0].Key()] = time.Now()
				mu.Unlock()
				if err := conns[i].Send(wire.Message{Type: "ops", Ops: op}); err != nil {
					log.Printf("send: %v", err)
					return
				}
				time.Sleep(interval)
			}
		}(i)
	}
	send.Wait()
	sendTime := time.Since(start)
	recv.Wait() // each receiver stops after a quiet period

	sort.Slice(lat, func(a, b int) bool { return lat[a] < lat[b] })
	return result{
		expected: expected, delivered: len(lat),
		p50: wire.Percentile(lat, 0.50), p95: wire.Percentile(lat, 0.95),
		p99: wire.Percentile(lat, 0.99), max: wire.Percentile(lat, 1),
		perSec: float64(len(lat)) / sendTime.Seconds(),
	}
}
