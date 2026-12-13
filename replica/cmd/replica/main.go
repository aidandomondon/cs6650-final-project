// Command replica is a headless whiteboard client. It works fully offline:
// strokes go to a durable local log first. With -relay it syncs to the relay
// over WebSocket (hello/catchup/ops/ack); `export` / `import` can also move ops
// between replicas through files.
//
//	replica -id alice -dir ./data -relay ws://localhost:8080/ws [-ui 127.0.0.1:9000]
//
// With -ui, open the printed address in a browser to draw on a canvas. The page
// talks only to this process; this process talks to the relay.
//
// Commands (one per line on stdin):
//
//	draw x,y x,y ...      add a stroke covering those pixels
//	line x0 y0 x1 y1      add a straight-line stroke
//	status                ops, pixels, pending, version vector, hash
//	hash                  print the board state hash
//	pending               list ops not yet acknowledged by the relay
//	export <file> [all]   write pending ops (or all ops) as JSON
//	import <file>         apply ops from a JSON file (idempotent)
//	reconnect             connect to the relay (-relay); retries with backoff
//	disconnect            drop the connection; edits keep queueing locally
//	wait                  block until the relay has acked every local op
//	quit
package main

import (
	"bufio"
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/aidandomondon/cs6650-final-project/replica"
	"github.com/aidandomondon/cs6650-final-project/replica/ui"
)

func main() {
	id := flag.String("id", "", "replica ID (required)")
	dir := flag.String("dir", "data", "directory for the replica's op log")
	relay := flag.String("relay", "", "relay WebSocket URL, e.g. ws://localhost:8080/ws (empty = offline only)")
	uiAddr := flag.String("ui", "", "serve the browser canvas on this address, e.g. 127.0.0.1:9000 (empty = no UI)")
	flag.Parse()
	if *id == "" {
		fmt.Fprintln(os.Stderr, "usage: replica -id <name> [-dir <dir>] [-relay <ws url>] [-ui <addr>]")
		os.Exit(2)
	}
	if err := os.MkdirAll(*dir, 0o755); err != nil {
		fatal(err)
	}
	r, err := replica.Open(*id, filepath.Join(*dir, *id+".log"))
	if err != nil {
		fatal(err)
	}
	c := replica.NewClient(r, *relay, func(f string, a ...any) { fmt.Printf("\n["+f+"]\n> ", a...) })
	defer c.Close()

	if *uiAddr != "" {
		srv := &http.Server{Addr: *uiAddr, Handler: ui.Handler(c), ReadHeaderTimeout: 10 * time.Second}
		go func() {
			if err := srv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
				fmt.Fprintln(os.Stderr, "ui:", err)
				os.Exit(1)
			}
		}()
		fmt.Printf("canvas: http://%s\n", *uiAddr)
	}

	fmt.Printf("replica %s ready (%d ops loaded). type 'quit' to exit.\n", *id, c.Status().Ops)
	sc := bufio.NewScanner(os.Stdin)
	for fmt.Print("> "); sc.Scan(); fmt.Print("> ") {
		f := strings.Fields(sc.Text())
		if len(f) == 0 {
			continue
		}
		switch f[0] {
		case "draw":
			px, err := parsePixels(f[1:])
			if err != nil {
				fmt.Println("error:", err)
				continue
			}
			report(c.Draw(px))
		case "line":
			if len(f) != 5 {
				fmt.Println("usage: line x0 y0 x1 y1")
				continue
			}
			n, err := ints(f[1:])
			if err != nil {
				fmt.Println("error:", err)
				continue
			}
			report(c.Draw(line(n[0], n[1], n[2], n[3])))
		case "status":
			s := c.Status()
			fmt.Printf("id=%s link=%s ops=%d pixels=%d pending=%d acked=%d nextSeq=%d lamport=%d\nvv=%v\nhash=%s\n",
				s.ID, linkName(c.Connected()), s.Ops, s.Pixels, s.Pending, s.Acked, s.NextSeq, s.Lamport, s.VV, s.Hash)
		case "hash":
			fmt.Println(c.Hash())
		case "pending":
			for _, op := range c.Pending() {
				fmt.Printf("%s lamport=%d pixels=%d\n", op.Key(), op.Lamport, len(op.Pixels))
			}
		case "export":
			if len(f) < 2 {
				fmt.Println("usage: export <file> [all]")
				continue
			}
			ops := c.Pending()
			if len(f) > 2 && f[2] == "all" {
				ops = c.Ops()
			}
			b, _ := json.MarshalIndent(ops, "", " ")
			if err := os.WriteFile(f[1], b, 0o644); err != nil {
				fmt.Println("error:", err)
				continue
			}
			fmt.Printf("wrote %d ops to %s\n", len(ops), f[1])
		case "import":
			if len(f) != 2 {
				fmt.Println("usage: import <file>")
				continue
			}
			b, err := os.ReadFile(f[1])
			if err != nil {
				fmt.Println("error:", err)
				continue
			}
			var ops []replica.Op
			if err := json.Unmarshal(b, &ops); err != nil {
				fmt.Println("error:", err)
				continue
			}
			n, err := c.Apply(ops)
			if err != nil {
				fmt.Println("error:", err)
				continue
			}
			fmt.Printf("applied %d new ops (%d already known)\n", n, len(ops)-n)
		case "disconnect":
			c.Disconnect()
			fmt.Println("link: offline (edits still work and queue up)")
		case "reconnect":
			if *relay == "" {
				fmt.Println("no -relay URL given; start with -relay ws://host:8080/ws")
				continue
			}
			c.Connect()
			fmt.Println("link: connecting (retries in the background)")
		case "wait":
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			if err := c.WaitSynced(ctx); err != nil {
				fmt.Println("not synced:", err)
			} else {
				fmt.Println("synced: relay has acknowledged all local ops")
			}
			cancel()
		case "quit", "exit":
			return
		default:
			fmt.Println("unknown command:", f[0])
		}
	}
	// stdin closed (not 'quit'): with a UI, keep serving until Ctrl+C.
	if *uiAddr != "" {
		sig := make(chan os.Signal, 1)
		signal.Notify(sig, os.Interrupt)
		<-sig
	}
}

func report(op replica.Op, err error) {
	if err != nil {
		fmt.Println("error:", err)
		return
	}
	fmt.Printf("drew %s (lamport %d, %d pixels)\n", op.Key(), op.Lamport, len(op.Pixels))
}

func linkName(on bool) string {
	if on {
		return "online"
	}
	return "offline"
}

func parsePixels(args []string) ([][2]int, error) {
	if len(args) == 0 {
		return nil, fmt.Errorf("usage: draw x,y x,y ...")
	}
	var out [][2]int
	for _, a := range args {
		xy := strings.Split(a, ",")
		if len(xy) != 2 {
			return nil, fmt.Errorf("bad pixel %q, want x,y", a)
		}
		n, err := ints(xy)
		if err != nil {
			return nil, err
		}
		out = append(out, [2]int{n[0], n[1]})
	}
	return out, nil
}

func ints(ss []string) ([]int, error) {
	out := make([]int, len(ss))
	for i, s := range ss {
		n, err := strconv.Atoi(s)
		if err != nil {
			return nil, fmt.Errorf("bad number %q", s)
		}
		out[i] = n
	}
	return out, nil
}

// line returns the pixels of a Bresenham line from (x0,y0) to (x1,y1).
func line(x0, y0, x1, y1 int) [][2]int {
	abs := func(n int) int {
		if n < 0 {
			return -n
		}
		return n
	}
	dx, dy := abs(x1-x0), -abs(y1-y0)
	sx, sy := 1, 1
	if x0 > x1 {
		sx = -1
	}
	if y0 > y1 {
		sy = -1
	}
	var px [][2]int
	for err := dx + dy; ; {
		px = append(px, [2]int{x0, y0})
		if x0 == x1 && y0 == y1 {
			return px
		}
		e2 := 2 * err
		if e2 >= dy {
			err += dy
			x0 += sx
		}
		if e2 <= dx {
			err += dx
			y0 += sy
		}
	}
}

func fatal(err error) {
	fmt.Fprintln(os.Stderr, "error:", err)
	os.Exit(1)
}
