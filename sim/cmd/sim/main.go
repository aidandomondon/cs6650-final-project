// Command sim runs many convergence trials and reports how many passed.
//
//	go run ./cmd/sim                         # 10,000 trials, 5 replicas, real replica + CRDT
//	go run ./cmd/sim -board ref              # same, on the stand-in board
//	go run ./cmd/sim -trials 1 -seed 42 -v   # replay one trial
package main

import (
	"encoding/csv"
	"flag"
	"fmt"
	"log"
	"os"
	"runtime"
	"strconv"
	"sync"
	"time"

	"github.com/aidandomondon/cs6650-final-project/sim"
)

func main() {
	cfg := sim.DefaultConfig()
	trials := flag.Int("trials", 10000, "number of trials")
	seed := flag.Int64("seed", 1, "seed of the first trial; trial i uses seed+i")
	flag.IntVar(&cfg.Replicas, "replicas", cfg.Replicas, "replicas per trial")
	flag.IntVar(&cfg.Strokes, "strokes", cfg.Strokes, "strokes drawn per trial")
	flag.Float64Var(&cfg.DupProb, "dup", cfg.DupProb, "chance a message is duplicated")
	flag.Float64Var(&cfg.DropProb, "drop", cfg.DropProb, "chance a message is dropped and resent")
	board := flag.String("board", "replica", "board to test: replica (real client + CRDT) or ref (stand-in)")
	workers := flag.Int("workers", runtime.NumCPU(), "trials run in parallel")
	out := flag.String("out", "sim_results.csv", "CSV file, one row per trial")
	verbose := flag.Bool("v", false, "print every replica's hash and stroke count")
	flag.Parse()

	newBoard := map[string]sim.NewBoardFunc{"replica": sim.NewReplicaBoard, "ref": sim.NewRefBoard}[*board]
	if newBoard == nil {
		log.Fatalf("unknown -board %q", *board)
	}

	// Run trials on a worker pool; results are stored by index so the CSV stays in seed order.
	type row struct {
		r   sim.Result
		dur time.Duration
	}
	rows := make([]row, *trials)
	next := make(chan int)
	var wg sync.WaitGroup
	start := time.Now()
	for w := 0; w < *workers; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := range next {
				t0 := time.Now()
				rows[i] = row{sim.RunTrial(*seed+int64(i), cfg, newBoard), time.Since(t0)}
			}
		}()
	}
	for i := 0; i < *trials; i++ {
		next <- i
	}
	close(next)
	wg.Wait()
	elapsed := time.Since(start)

	f, err := os.Create(*out)
	if err != nil {
		log.Fatal(err)
	}
	defer f.Close()
	w := csv.NewWriter(f)
	defer w.Flush()
	w.Write([]string{"seed", "board", "replicas", "strokes", "delivered", "duplicates", "dropped",
		"converged", "none_lost", "same_pixels", "duration_us"})

	passed := 0
	for _, x := range rows {
		r := x.r
		if r.Pass() {
			passed++
		} else {
			fmt.Printf("FAIL seed=%d converged=%v none_lost=%v same_pixels=%v  (replay: go run ./cmd/sim -trials 1 -seed %d -v)\n",
				r.Seed, r.Converged, r.NoneLost, r.SamePixels, r.Seed)
		}
		if *verbose {
			for j := range r.Hashes {
				fmt.Printf("  r%d strokes=%d hash=%s\n", j, r.Lens[j], r.Hashes[j][:12])
			}
		}
		w.Write([]string{strconv.FormatInt(r.Seed, 10), *board, strconv.Itoa(cfg.Replicas), strconv.Itoa(cfg.Strokes),
			strconv.Itoa(r.Delivered), strconv.Itoa(r.Duplicates), strconv.Itoa(r.Dropped),
			strconv.FormatBool(r.Converged), strconv.FormatBool(r.NoneLost), strconv.FormatBool(r.SamePixels),
			strconv.FormatInt(x.dur.Microseconds(), 10)})
	}

	fmt.Printf("board=%s: %d/%d trials converged with no lost strokes (%.2f%%) in %v -> %s\n",
		*board, passed, *trials, 100*float64(passed)/float64(*trials), elapsed.Round(time.Millisecond), *out)
	if passed != *trials {
		os.Exit(1)
	}
}
