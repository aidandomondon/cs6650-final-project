package sim

import (
	"fmt"
	"io"
	"math/rand"
)

// Config controls one trial.
type Config struct {
	Replicas int     // number of fake replicas
	Strokes  int     // total strokes drawn across all replicas
	DupProb  float64 // chance a delivered message is also delivered again later
	DropProb float64 // chance a message is lost and has to be resent later
}

// DefaultConfig matches the project plan: 5 replicas.
func DefaultConfig() Config {
	return Config{Replicas: 5, Strokes: 50, DupProb: 0.2, DropProb: 0.2}
}

// Result is what one trial measured.
type Result struct {
	Seed       int64
	Converged  bool     // all boards have the same hash
	NoneLost   bool     // every board has every stroke
	Delivered  int      // messages delivered, duplicates included
	Duplicates int      // extra copies delivered
	Dropped    int      // messages lost and resent
	Hashes     []string // final hash per replica
	Lens       []int    // final stroke count per replica
	SamePixels bool     // every board renders exactly its strokes' pixels, and all match (renderer boards only)
}

// Pass reports whether the trial converged with nothing lost.
func (r Result) Pass() bool { return r.Converged && r.NoneLost && r.SamePixels }

// renderer is implemented by boards that render pixels: PixelHash is what the
// board draws, ExpectedPixelHash is the union of its strokes' pixels.
type renderer interface {
	PixelHash() string
	ExpectedPixelHash() string
}

// msg is one stroke on its way to one replica.
type msg struct {
	to int
	op Op
}

// RunTrial runs one random trial. The same seed always gives the same run,
// so a failing trial can be replayed.
func RunTrial(seed int64, cfg Config, newBoard NewBoardFunc) Result {
	rng := rand.New(rand.NewSource(seed))
	boards := make([]Board, cfg.Replicas)
	for i := range boards {
		boards[i] = newBoard(fmt.Sprintf("r%d", i))
	}
	res := Result{Seed: seed}
	var queue []msg // messages in flight

	// deliver takes a random message from the queue (this shuffles the order)
	// and may drop it (resend later) or duplicate it.
	deliver := func(allowDup bool) {
		i := rng.Intn(len(queue))
		m := queue[i]
		queue[i] = queue[len(queue)-1]
		queue = queue[:len(queue)-1]

		if rng.Float64() < cfg.DropProb {
			res.Dropped++
			queue = append(queue, m) // lost; the sender resends it later
			return
		}
		boards[m.to].Apply(m.op)
		res.Delivered++
		if allowDup && rng.Float64() < cfg.DupProb {
			res.Duplicates++
			queue = append(queue, m) // the same message will arrive again
		}
	}

	// Phase 1: mix drawing and delivering, so replicas draw while behind.
	drawn := 0
	for drawn < cfg.Strokes {
		if len(queue) == 0 || rng.Intn(2) == 0 {
			from := rng.Intn(cfg.Replicas)
			op := boards[from].LocalStroke(randomPixels(rng))
			drawn++
			for to := range boards {
				if to != from {
					queue = append(queue, msg{to, op})
				}
			}
		} else {
			deliver(true)
		}
	}

	// Phase 2: deliver everything left (no new duplicates, so it finishes).
	for len(queue) > 0 {
		deliver(false)
	}

	// Compare the boards.
	res.Converged, res.NoneLost, res.SamePixels = true, true, true
	firstPixels := ""
	for i, b := range boards {
		if rb, ok := b.(renderer); ok {
			h := rb.PixelHash()
			if h != rb.ExpectedPixelHash() {
				res.SamePixels = false
			}
			if i == 0 {
				firstPixels = h
			} else if h != firstPixels {
				res.SamePixels = false
			}
		}
		res.Hashes = append(res.Hashes, b.Hash())
		res.Lens = append(res.Lens, b.Len())
		if res.Hashes[len(res.Hashes)-1] != res.Hashes[0] {
			res.Converged = false
		}
		if b.Len() != cfg.Strokes {
			res.NoneLost = false
		}
	}
	for _, b := range boards {
		if c, ok := b.(io.Closer); ok {
			c.Close()
		}
	}
	return res
}

// randomPixels makes a short random stroke on a 100x100 board.
func randomPixels(rng *rand.Rand) [][2]int {
	n := 1 + rng.Intn(5)
	px := make([][2]int, n)
	for i := range px {
		px[i] = [2]int{rng.Intn(100), rng.Intn(100)}
	}
	return px
}
