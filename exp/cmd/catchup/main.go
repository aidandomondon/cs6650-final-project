// Command catchup measures reconnect catch-up time against the relay as the
// offline backlog grows (report target: 1,000 offline ops in under 1 s).
//
// For each backlog size N: a writer sends N strokes (batches of 100, like a
// real client), then a reader that has missed exactly those N reconnects.
//
//   - network_ms: hello sent -> last catch-up chunk received (relay + network)
//
//   - apply_ms:   applying the N strokes on a real replica.Replica with its
//     fsynced log on this machine's disk (what the client does next)
//
//     go run ./cmd/catchup -url ws://<alb-dns> -out ../results/catchup.csv
package main

import (
	"context"
	"encoding/csv"
	"flag"
	"fmt"
	"log"
	"math/rand"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/aidandomondon/cs6650-final-project/exp/wire"
	"github.com/aidandomondon/cs6650-final-project/replica"
)

func main() {
	url := flag.String("url", "ws://localhost:8080", "relay base URL")
	sizes := flag.String("sizes", "100,500,1000,2000,5000", "backlog sizes")
	reps := flag.Int("reps", 5, "runs per size")
	out := flag.String("out", "catchup.csv", "CSV output")
	flag.Parse()

	f, err := os.Create(*out)
	if err != nil {
		log.Fatal(err)
	}
	defer f.Close()
	w := csv.NewWriter(f)
	defer w.Flush()
	w.Write([]string{"ops", "rep", "received", "bytes", "network_ms", "apply_ms", "total_ms"})

	run := fmt.Sprintf("cu%04d", rand.Intn(10000))
	for _, s := range strings.Split(*sizes, ",") {
		n, _ := strconv.Atoi(s)
		for rep := 1; rep <= *reps; rep++ {
			writer := fmt.Sprintf("%s-w%d-%d", run, n, rep)
			if err := write(*url, writer, n); err != nil {
				log.Fatalf("write %d: %v", n, err)
			}
			// The reader holds everything except the writer's strokes.
			vv, err := wire.RelayVV(*url)
			if err != nil {
				log.Fatal(err)
			}
			delete(vv, writer)

			start := time.Now()
			c, err := wire.Dial(context.Background(), *url)
			if err != nil {
				log.Fatal(err)
			}
			ops, _, err := c.Hello(fmt.Sprintf("%s-r%d-%d", run, n, rep), vv)
			network := time.Since(start)
			c.Close()
			if err != nil {
				log.Fatalf("catch-up %d: %v", n, err)
			}
			got := 0
			for _, op := range ops {
				if op.ReplicaID == writer {
					got++
				}
			}
			apply := applyOnReplica(ops)
			fmt.Printf("ops=%-5d rep=%d received=%-5d network=%7sms apply=%7sms\n",
				n, rep, got, wire.Ms(network), wire.Ms(apply))
			w.Write([]string{s, strconv.Itoa(rep), strconv.Itoa(got), strconv.FormatInt(c.Bytes, 10),
				wire.Ms(network), wire.Ms(apply), wire.Ms(network + apply)})
			w.Flush()
			if got != n {
				log.Fatalf("received %d of %d strokes", got, n)
			}
		}
	}
}

func write(url, id string, n int) error {
	vv, err := wire.RelayVV(url)
	if err != nil {
		return err
	}
	c, err := wire.Dial(context.Background(), url)
	if err != nil {
		return err
	}
	defer c.Close()
	if _, _, err := c.Hello(id, vv); err != nil {
		return err
	}
	for i := 0; i < n; i += 100 {
		if err := c.Send(wire.Message{Type: "ops", Ops: wire.Strokes(id, i, min(i+100, n))}); err != nil {
			return err
		}
		if _, err := c.Expect("ack", 10*time.Second); err != nil {
			return err
		}
	}
	return nil
}

// applyOnReplica times a fresh replica (log on local disk) applying the
// caught-up strokes, as replica.Client does after each catch-up chunk.
func applyOnReplica(ops []wire.Op) time.Duration {
	dir, err := os.MkdirTemp("", "catchup-")
	if err != nil {
		log.Fatal(err)
	}
	defer os.RemoveAll(dir)
	r, err := replica.Open("reader", filepath.Join(dir, "reader.log"))
	if err != nil {
		log.Fatal(err)
	}
	defer r.Close()
	in := make([]replica.Op, len(ops))
	for i, op := range ops {
		in[i] = replica.Op(op)
	}
	start := time.Now()
	if _, err := r.Apply(in); err != nil {
		log.Fatal(err)
	}
	return time.Since(start)
}
