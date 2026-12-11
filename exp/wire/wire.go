// Package wire is a minimal relay client for the experiments: the sync
// protocol messages (same JSON as sync/protocol, see docs/PROTOCOL.md on the
// sync-relay branch) and a WebSocket connection that speaks them. It is
// adapted from the relay's smoketest so the experiments measure the same way.
package wire

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/coder/websocket"
)

type Op struct {
	ReplicaID string   `json:"r"`
	Seq       int      `json:"s"`
	Lamport   int      `json:"l"`
	Pixels    [][2]int `json:"p"`
}

func (o Op) Key() string { return fmt.Sprintf("%s:%d", o.ReplicaID, o.Seq) }

type VV map[string]int

type Message struct {
	Type      string `json:"type"`
	ReplicaID string `json:"replicaId,omitempty"`
	VV        VV     `json:"vv,omitempty"`
	Ops       []Op   `json:"ops,omitempty"`
	Done      bool   `json:"done,omitempty"`
}

// Strokes makes ops from..to-1 for replica r, one pixel each.
func Strokes(r string, from, to int) []Op {
	var ops []Op
	for i := from; i < to; i++ {
		ops = append(ops, Op{ReplicaID: r, Seq: i, Lamport: i + 1, Pixels: [][2]int{{i % 100, i / 100}}})
	}
	return ops
}

// RelayVV asks the relay what it holds (/stats). Experiments send this in
// hello to skip catching up on strokes left by earlier runs.
func RelayVV(wsBase string) (VV, error) {
	resp, err := http.Get("http" + strings.TrimPrefix(wsBase, "ws") + "/stats")
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	var s struct {
		VV VV `json:"vv"`
	}
	err = json.NewDecoder(resp.Body).Decode(&s)
	return s.VV, err
}

// Conn is one replica's connection to the relay.
type Conn struct {
	c       *websocket.Conn
	writeMu sync.Mutex
	Bytes   int64 // bytes received so far
}

func Dial(ctx context.Context, wsBase string) (*Conn, error) {
	c, _, err := websocket.Dial(ctx, wsBase+"/ws", nil)
	if err != nil {
		return nil, err
	}
	c.SetReadLimit(16 << 20)
	return &Conn{c: c}, nil
}

func (c *Conn) Send(m Message) error {
	b, err := json.Marshal(m)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	c.writeMu.Lock()
	defer c.writeMu.Unlock()
	return c.c.Write(ctx, websocket.MessageText, b)
}

func (c *Conn) Recv(timeout time.Duration) (Message, error) {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	_, b, err := c.c.Read(ctx)
	if err != nil {
		return Message{}, err
	}
	c.Bytes += int64(len(b))
	var m Message
	return m, json.Unmarshal(b, &m)
}

// Expect reads until a message of type typ arrives; other types are skipped.
func (c *Conn) Expect(typ string, timeout time.Duration) (Message, error) {
	deadline := time.Now().Add(timeout)
	for {
		m, err := c.Recv(time.Until(deadline))
		if err != nil || m.Type == typ {
			return m, err
		}
	}
}

// Hello sends hello and reads the whole catch-up plus the ack after it.
// It returns the distinct ops received (live ops may be mixed in).
func (c *Conn) Hello(id string, vv VV) ([]Op, VV, error) {
	if err := c.Send(Message{Type: "hello", ReplicaID: id, VV: vv}); err != nil {
		return nil, nil, err
	}
	var ops []Op
	seen := map[string]bool{}
	for {
		m, err := c.Recv(30 * time.Second)
		if err != nil {
			return ops, nil, fmt.Errorf("catch-up: %w", err)
		}
		for _, op := range m.Ops {
			if !seen[op.Key()] {
				seen[op.Key()] = true
				ops = append(ops, op)
			}
		}
		if m.Type == "catchup" && m.Done {
			break
		}
	}
	ack, err := c.Expect("ack", 10*time.Second)
	return ops, ack.VV, err
}

func (c *Conn) Close() { c.c.Close(websocket.StatusNormalClosure, "") }

// Percentile of sorted durations, q in [0,1].
func Percentile(sorted []time.Duration, q float64) time.Duration {
	if len(sorted) == 0 {
		return 0
	}
	return sorted[int(q*float64(len(sorted)-1))]
}

func Ms(d time.Duration) string { return fmt.Sprintf("%.2f", float64(d.Microseconds())/1000) }
