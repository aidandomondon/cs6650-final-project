package replica

import (
	"context"
	"encoding/json"
	"fmt"
	"sync"
	"time"

	"github.com/coder/websocket"
)

// message mirrors sync/protocol.Message (same JSON), so this client speaks the
// relay's wire format without importing the relay's module.
type message struct {
	Type      string         `json:"type"`
	ReplicaID string         `json:"replicaId,omitempty"`
	VV        map[string]int `json:"vv,omitempty"`
	Ops       []Op           `json:"ops,omitempty"`
	Done      bool           `json:"done,omitempty"`
}

const sendChunk = 500 // ops per `ops` message; the relay accepts up to 8 MiB

// Client keeps a Replica in sync with a relay. All edits still go to the local
// log first, so Draw works whether or not a connection is up. While connected
// it follows the relay protocol:
//
//	hello(vv) -> catchup chunks -> ack -> flush our unacknowledged ops,
//	then exchange `ops` and `ack` until the connection drops.
//
// If the connection drops it retries with backoff until Disconnect or Close.
type Client struct {
	url  string
	logf func(format string, args ...any)

	mu        sync.Mutex // guards r and the fields below
	r         *Replica
	connected bool
	cancel    context.CancelFunc // non-nil while Connect is active
	wg        sync.WaitGroup

	kick chan struct{} // signals "new local ops to send"
}

// NewClient wraps r. url is the relay's WebSocket endpoint (e.g.
// ws://localhost:8080/ws). logf may be nil.
func NewClient(r *Replica, url string, logf func(string, ...any)) *Client {
	if logf == nil {
		logf = func(string, ...any) {}
	}
	return &Client{r: r, url: url, logf: logf, kick: make(chan struct{}, 1)}
}

// Draw records a stroke locally and, if connected, sends it to the relay.
func (c *Client) Draw(pixels [][2]int) (Op, error) {
	c.mu.Lock()
	op, err := c.r.Draw(pixels)
	c.mu.Unlock()
	if err == nil {
		select {
		case c.kick <- struct{}{}:
		default:
		}
	}
	return op, err
}

// Apply merges ops from a peer or file (idempotent).
func (c *Client) Apply(ops []Op) (int, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.r.Apply(ops)
}

func (c *Client) Status() Status { c.mu.Lock(); defer c.mu.Unlock(); return c.r.Status() }
func (c *Client) Hash() string   { c.mu.Lock(); defer c.mu.Unlock(); return c.r.Hash() }
func (c *Client) Pending() []Op  { c.mu.Lock(); defer c.mu.Unlock(); return c.r.Pending() }
func (c *Client) Ops() []Op      { c.mu.Lock(); defer c.mu.Unlock(); return c.r.Ops() }

// Pixels returns the filled pixels of the board (union of all strokes).
func (c *Client) Pixels() map[[2]int]struct{} {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.r.Pixels()
}

// HasRelay reports whether a relay URL was configured.
func (c *Client) HasRelay() bool { return c.url != "" }

// Connected reports whether a relay session is currently established.
func (c *Client) Connected() bool { c.mu.Lock(); defer c.mu.Unlock(); return c.connected }

// Connect starts (or keeps) the background sync loop. It returns immediately.
func (c *Client) Connect() {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.cancel != nil {
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	c.cancel = cancel
	c.wg.Add(1)
	go func() {
		defer c.wg.Done()
		c.loop(ctx)
	}()
}

// Disconnect drops the connection and stops retrying. Local edits keep working
// and queue up as pending ops.
func (c *Client) Disconnect() {
	c.mu.Lock()
	cancel := c.cancel
	c.cancel = nil
	c.mu.Unlock()
	if cancel != nil {
		cancel()
	}
	c.wg.Wait()
}

// Close disconnects and closes the replica's log.
func (c *Client) Close() error {
	c.Disconnect()
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.r.Close()
}

// WaitSynced blocks until connected with no pending ops, or ctx ends.
// "Synced" here means the relay has acknowledged everything we drew; it does
// not wait for ops other replicas have not sent yet.
func (c *Client) WaitSynced(ctx context.Context) error {
	for {
		c.mu.Lock()
		done := c.connected && len(c.r.Pending()) == 0
		c.mu.Unlock()
		if done {
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(10 * time.Millisecond):
		}
	}
}

func (c *Client) loop(ctx context.Context) {
	backoff := 200 * time.Millisecond
	for ctx.Err() == nil {
		reached, err := c.session(ctx)
		if ctx.Err() != nil {
			return
		}
		c.logf("sync: disconnected: %v (retrying in %v)", err, backoff)
		if reached {
			backoff = 200 * time.Millisecond
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(backoff):
		}
		if backoff *= 2; backoff > 5*time.Second {
			backoff = 5 * time.Second
		}
	}
}

// session runs one connection to completion. reached reports whether the
// handshake finished (the first ack arrived), which resets the backoff.
func (c *Client) session(ctx context.Context) (reached bool, err error) {
	conn, _, err := websocket.Dial(ctx, c.url, nil)
	if err != nil {
		return false, err
	}
	defer conn.CloseNow()
	conn.SetReadLimit(16 << 20)

	// 1. hello with everything we hold.
	c.mu.Lock()
	hello := message{Type: "hello", ReplicaID: c.r.id, VV: c.r.VersionVector()}
	c.mu.Unlock()
	if err := writeMsg(ctx, conn, hello); err != nil {
		return false, err
	}

	sctx, stop := context.WithCancel(ctx)
	defer stop()
	sent := 0         // our ops with seq below this were already sent on this session
	var fm sync.Mutex // serializes flush: the read loop and the writer both call it

	flush := func() error {
		fm.Lock()
		defer fm.Unlock()
		c.mu.Lock()
		var batch []Op
		for _, op := range c.r.Pending() {
			if op.Seq >= sent {
				batch = append(batch, op)
			}
		}
		c.mu.Unlock()
		for i := 0; i < len(batch); i += sendChunk {
			end := min(i+sendChunk, len(batch))
			if err := writeMsg(sctx, conn, message{Type: "ops", Ops: batch[i:end]}); err != nil {
				return err
			}
			sent = batch[end-1].Seq + 1
		}
		return nil
	}

	writerErr := make(chan error, 1)
	startWriter := func() {
		go func() {
			for {
				select {
				case <-sctx.Done():
					return
				case <-c.kick:
					if err := flush(); err != nil {
						writerErr <- err
						stop()
						return
					}
				}
			}
		}()
	}

	// 2. read loop: catchup, live ops, acks.
	for {
		_, data, err := conn.Read(sctx)
		if err != nil {
			select {
			case werr := <-writerErr:
				err = werr
			default:
			}
			return reached, err
		}
		var m message
		if err := json.Unmarshal(data, &m); err != nil {
			return reached, fmt.Errorf("bad message: %w", err)
		}
		switch m.Type {
		case "catchup", "ops":
			c.mu.Lock()
			n, aerr := c.r.Apply(m.Ops)
			c.mu.Unlock()
			if aerr != nil {
				c.logf("sync: apply %s: %v", m.Type, aerr)
			}
			if n > 0 {
				c.logf("sync: %s applied %d new ops", m.Type, n)
			}
		case "ack":
			c.mu.Lock()
			aerr := c.r.Ack(m.VV)
			first := !reached
			if first {
				sent = c.r.acked // everything below this is safe at the relay
				c.connected = true
			}
			c.mu.Unlock()
			if aerr != nil {
				return reached, aerr
			}
			if first {
				reached = true
				c.logf("sync: connected (catch-up done)")
				defer func() {
					c.mu.Lock()
					c.connected = false
					c.mu.Unlock()
				}()
				startWriter()
				if err := flush(); err != nil {
					return reached, err
				}
			}
		}
	}
}

func writeMsg(ctx context.Context, conn *websocket.Conn, m message) error {
	b, err := json.Marshal(m)
	if err != nil {
		return err
	}
	wctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	return conn.Write(wctx, websocket.MessageText, b)
}
