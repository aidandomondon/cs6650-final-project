// Command partition is the chaos test: real replica clients on two sides of a
// network cut made with Toxiproxy (report target: all replicas converge after
// the partition heals, zero lost strokes).
//
// Each run starts a fresh relay (memory store), puts side A and side B behind
// their own Toxiproxy proxy, and then:
//  1. all 4 replicas connect and sync
//  2. side B's proxy is disabled (connections drop, reconnects are refused)
//  3. both sides draw -backlog strokes each while cut off; side A keeps
//     syncing with itself through the relay
//  4. after -duration the proxy is re-enabled (heal)
//  5. recovery_ms = time from heal until every replica has every stroke and
//     all board hashes match
//
// Run it in Docker next to a Toxiproxy container (see exp/README.md).
package main

import (
	"bytes"
	"context"
	"encoding/csv"
	"encoding/json"
	"flag"
	"fmt"
	"log"
	"math/rand"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/aidandomondon/cs6650-final-project/replica"
)

var (
	toxi      = flag.String("toxiproxy", "http://toxiproxy:8474", "Toxiproxy API")
	toxiHost  = flag.String("toxihost", "toxiproxy", "host where the Toxiproxy proxies listen")
	relayBin  = flag.String("relay", "/tmp/relay", "relay binary to start for each run")
	relayAddr = flag.String("relayaddr", "exp:18080", "relay address as seen from Toxiproxy")
)

func main() {
	backlogs := flag.String("backlogs", "10,100,500,1000", "strokes drawn per side while partitioned")
	durations := flag.String("durations", "10s", "how long the partition lasts")
	reps := flag.Int("reps", 3, "runs per setting")
	out := flag.String("out", "partition.csv", "CSV output")
	flag.Parse()

	f, err := os.Create(*out)
	if err != nil {
		log.Fatal(err)
	}
	defer f.Close()
	w := csv.NewWriter(f)
	defer w.Flush()
	w.Write([]string{"backlog_per_side", "partition_s", "rep", "strokes_total", "a_synced_during",
		"b_offline_during", "converged", "lost", "recovery_ms"})

	for _, d := range strings.Split(*durations, ",") {
		dur, err := time.ParseDuration(d)
		if err != nil {
			log.Fatal(err)
		}
		for _, b := range strings.Split(*backlogs, ",") {
			backlog, _ := strconv.Atoi(b)
			for rep := 1; rep <= *reps; rep++ {
				r := runOnce(backlog, dur)
				fmt.Printf("backlog=%-5d partition=%-4v rep=%d total=%d a_synced=%v b_offline=%v converged=%v lost=%d recovery=%.0fms\n",
					backlog, dur, rep, r.total, r.aSynced, r.bOffline, r.converged, r.lost, r.recovery.Seconds()*1000)
				w.Write([]string{b, fmt.Sprint(dur.Seconds()), strconv.Itoa(rep), strconv.Itoa(r.total),
					strconv.FormatBool(r.aSynced), strconv.FormatBool(r.bOffline), strconv.FormatBool(r.converged),
					strconv.Itoa(r.lost), fmt.Sprintf("%.1f", r.recovery.Seconds()*1000)})
				w.Flush()
			}
		}
	}
}

type result struct {
	total, lost                  int
	aSynced, bOffline, converged bool
	recovery                     time.Duration
}

func runOnce(backlog int, dur time.Duration) result {
	stop := startRelay()
	defer stop()
	must(toxiCall("POST", "/reset", nil))
	for _, p := range []struct{ name, port string }{{"sideA", "26001"}, {"sideB", "26002"}} {
		toxiCall("DELETE", "/proxies/"+p.name, nil)
		must(toxiCall("POST", "/proxies", map[string]any{
			"name": p.name, "listen": "0.0.0.0:" + p.port, "upstream": *relayAddr, "enabled": true}))
	}

	dir, err := os.MkdirTemp("", "partition-")
	must(err)
	defer os.RemoveAll(dir)
	run := fmt.Sprintf("p%04d", rand.Intn(10000))
	open := func(name, port string) *replica.Client {
		r, err := replica.Open(run+"-"+name, filepath.Join(dir, name+".log"))
		must(err)
		c := replica.NewClient(r, fmt.Sprintf("ws://%s:%s/ws", *toxiHost, port), nil)
		c.Connect()
		return c
	}
	a := []*replica.Client{open("a0", "26001"), open("a1", "26001")}
	b := []*replica.Client{open("b0", "26002"), open("b1", "26002")}
	all := append(append([]*replica.Client{}, a...), b...)
	defer func() {
		for _, c := range all {
			c.Close()
		}
	}()

	// 1. Everyone online and in sync, with a few strokes each.
	total := 0
	for _, c := range all {
		draw(c, 5)
		total += 5
	}
	if !waitUntil(30*time.Second, func() bool { return converged(all, total) }) {
		log.Fatal("replicas did not sync before the partition")
	}

	// 2-3. Cut side B off, draw on both sides.
	must(toxiCall("POST", "/proxies/sideB", map[string]any{"enabled": false}))
	cutAt := time.Now()
	for i, c := range all {
		n := backlog / 2
		if i%2 == 1 {
			n = backlog - backlog/2
		}
		draw(c, n)
	}
	total += 2 * backlog
	aSynced := waitUntil(dur, func() bool { return sameHash(a) })
	bOffline := !b[0].Connected() && !b[1].Connected()
	time.Sleep(time.Until(cutAt.Add(dur)))

	// 4-5. Heal and time recovery.
	must(toxiCall("POST", "/proxies/sideB", map[string]any{"enabled": true}))
	healed := time.Now()
	ok := waitUntil(60*time.Second, func() bool { return converged(all, total) })
	rec := time.Since(healed)

	lost := 0
	for _, c := range all {
		if n := len(c.Ops()); n < total {
			lost = max(lost, total-n)
		}
	}
	return result{total: total, lost: lost, aSynced: aSynced, bOffline: bOffline, converged: ok, recovery: rec}
}

func draw(c *replica.Client, n int) {
	for i := 0; i < n; i++ {
		_, err := c.Draw([][2]int{{rand.Intn(120), rand.Intn(80)}, {rand.Intn(120), rand.Intn(80)}})
		must(err)
	}
}

func converged(cs []*replica.Client, total int) bool {
	for _, c := range cs {
		if len(c.Ops()) != total {
			return false
		}
	}
	return sameHash(cs)
}

func sameHash(cs []*replica.Client) bool {
	h := cs[0].Hash()
	for _, c := range cs[1:] {
		if c.Hash() != h {
			return false
		}
	}
	return true
}

func waitUntil(timeout time.Duration, cond func() bool) bool {
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if cond() {
			return true
		}
		time.Sleep(10 * time.Millisecond)
	}
	return cond()
}

// startRelay runs a fresh in-memory relay, so every run starts empty.
func startRelay() func() {
	cmd := exec.Command(*relayBin)
	cmd.Env = append(os.Environ(), "ADDR=:18080", "STORE=memory")
	must(cmd.Start())
	if !waitUntil(10*time.Second, func() bool {
		resp, err := http.Get("http://localhost:18080/healthz")
		if err == nil {
			resp.Body.Close()
		}
		return err == nil && resp.StatusCode == 200
	}) {
		log.Fatal("relay did not start")
	}
	return func() { cmd.Process.Kill(); cmd.Wait() }
}

func toxiCall(method, path string, body any) error {
	var r *bytes.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		r = bytes.NewReader(b)
	} else {
		r = bytes.NewReader(nil)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, method, *toxi+path, r)
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 && method != "DELETE" {
		return fmt.Errorf("toxiproxy %s %s: %s", method, path, resp.Status)
	}
	return nil
}

func must(err error) {
	if err != nil {
		log.Fatal(err)
	}
}
