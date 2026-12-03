// Package relay is the store-and-forward server. It keeps every op in a
// store.Store and forwards new ops to all connected replicas. It never looks
// inside a stroke or makes a merge decision. replicas do all merging.
package relay

import (
	"context"
	"log/slog"
	"net/http"
	"sync"
	"time"

	"github.com/coder/websocket"

	"github.com/aidandomondon/cs6650-final-project/sync/protocol"
	"github.com/aidandomondon/cs6650-final-project/sync/store"
)

type Options struct {
	SendBuffer      int           
	CatchupChunk    int           // max ops per catchup message
	HelloTimeout    time.Duration // a client must send hello within this time
	WriteTimeout    time.Duration // max time to write one message
	PingInterval    time.Duration // keepalive; must be shorter than the ALB idle timeout
	MaxMessageBytes int64         // largest message accepted from a client
}

func DefaultOptions() Options {
	return Options{
		SendBuffer:      1024,
		CatchupChunk:    500,
		HelloTimeout:    10 * time.Second,
		WriteTimeout:    5 * time.Second,
		PingInterval:    20 * time.Second,
		MaxMessageBytes: 8 << 20, // 8 MiB: room for a big offline replay
	}
}

// Hub tracks connected clients and routes messages between them.
type Hub struct {
	store store.Store
	log   *slog.Logger
	opts  Options

	mu      sync.Mutex
	clients map[*client]struct{}
}

func New(st store.Store, log *slog.Logger, opts Options) *Hub {
	return &Hub{store: st, log: log, opts: opts, clients: map[*client]struct{}{}}
}

// client is one WebSocket connection. Outgoing messages go through the send
// channel, so exactly one goroutine (writeLoop) writes to the connection.
type client struct {
	id     string
	remote string
	conn   *websocket.Conn
	send   chan []byte
	cancel context.CancelFunc // disconnects the client
}


// ServeWS handles a replica connection for its entire lifetime.
//
// The connection follows this initial handshake:
//   1. The replica sends hello{replicaId, vv}.
//   2. The relay sends zero or more catchup{ops, done=false} messages,
//      followed by a final catchup{ops, done=true} message.
//   3. The relay sends ack{vv: {replicaId: n}}, where n is the number
//      of the replica's own operations currently held by the relay.
//   4. Both sides exchange ops and ack messages until the connection closes.
//
// Live operation broadcasts may be interleaved with catchup messages,
// including arriving before the catchup completes. As a result, an operation
// may appear in both a live broadcast and a catchup message. Replicas must
// apply operations from both sources identically. Applying operations is
// idempotent, so duplicate delivery is safe.
func (h *Hub) ServeWS(w http.ResponseWriter, r *http.Request) {
	conn, err := websocket.Accept(w, r, &websocket.AcceptOptions{
		InsecureSkipVerify: true, 
	})
	if err != nil {
		h.log.Warn("ws accept failed", "remote", r.RemoteAddr, "err", err)
		return
	}
	conn.SetReadLimit(h.opts.MaxMessageBytes)
	defer conn.CloseNow()

	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()
	c := &client{remote: r.RemoteAddr, conn: conn, send: make(chan []byte, h.opts.SendBuffer), cancel: cancel}

	// 1. The first message must be hello.
	hctx, hcancel := context.WithTimeout(ctx, h.opts.HelloTimeout)
	hello, err := readMessage(hctx, conn)
	hcancel()
	if err != nil || hello.Type != protocol.TypeHello {
		h.log.Warn("bad hello", "remote", c.remote, "type", hello.Type, "err", err)
		conn.Close(websocket.StatusPolicyViolation, "first message must be hello")
		return
	}
	c.id = hello.ReplicaID
	connectedAt := time.Now()
	h.log.Info("connect", "replica", c.id, "remote", c.remote, "vv", hello.VV)

	// 2. Register BEFORE computing the catch-up. 
	h.register(c)
	defer func() {
		h.unregister(c)
		h.log.Info("disconnect", "replica", c.id, "remote", c.remote,
			"connected_ms", time.Since(connectedAt).Milliseconds())
	}()
	go h.writeLoop(ctx, c)

	// 3. Catch-up, then tell the replica which of its own ops we hold, so
	// it can resend anything that never got acked.
	if err := h.sendCatchup(ctx, c, hello.VV); err != nil {
		h.log.Error("catchup failed", "replica", c.id, "err", err)
		return
	}
	vv := h.store.VersionVector()
	if !h.enqueue(ctx, c, protocol.Ack(protocol.VersionVector{c.id: vv[c.id]})) {
		return
	}

	// 4. Read loop.
	for {
		m, err := readMessage(ctx, conn)
		if err != nil {
			if websocket.CloseStatus(err) == -1 && ctx.Err() == nil {
				h.log.Warn("read failed", "replica", c.id, "err", err)
			}
			return
		}
		switch m.Type {
		case protocol.TypeOps:
			h.handleOps(ctx, c, m.Ops)
		default:
			h.log.Warn("unexpected message", "replica", c.id, "type", m.Type)
		}
	}
}

func (h *Hub) sendCatchup(ctx context.Context, c *client, vv protocol.VersionVector) error {
	start := time.Now()
	ops, err := h.store.Since(ctx, vv)
	if err != nil {
		return err
	}
	chunks := 0
	for i := 0; i < len(ops) || i == 0; i += h.opts.CatchupChunk {
		end := min(i+h.opts.CatchupChunk, len(ops))
		if !h.enqueue(ctx, c, protocol.Catchup(ops[i:end], end == len(ops))) {
			return ctx.Err()
		}
		chunks++
	}
	h.log.Info("catchup", "replica", c.id, "client_vv", vv, "ops", len(ops),
		"chunks", chunks, "duration_ms", time.Since(start).Milliseconds())
	return nil
}

func (h *Hub) handleOps(ctx context.Context, c *client, ops []protocol.Op) {
	start := time.Now()
	fresh, err := h.store.Append(ctx, ops)
	if err != nil {
		// No ack: the replica keeps the ops queued and resends on reconnect.
		h.log.Error("store append failed", "replica", c.id, "ops", len(ops), "err", err)
		return
	}
	stored := time.Since(start)

	// Ack only the replicas this batch touched, to keep acks small.
	all := h.store.VersionVector()
	ack := protocol.VersionVector{}
	for _, op := range ops {
		ack[op.ReplicaID] = all[op.ReplicaID]
	}
	h.enqueue(ctx, c, protocol.Ack(ack))

	recipients := 0
	if len(fresh) > 0 {
		recipients = h.broadcast(c, protocol.Ops(fresh))
	}
	h.log.Info("ops", "replica", c.id, "received", len(ops), "new", len(fresh),
		"recipients", recipients, "store_ms", stored.Milliseconds(),
		"forward_us", (time.Since(start) - stored).Microseconds())
}

// broadcast queues m for every client except the sender. A client whose
// queue is full is disconnected rather than allowed to stall everyone else;
// it will reconnect and recover through catch-up.
func (h *Hub) broadcast(from *client, m protocol.Message) int {
	b, err := protocol.Encode(m)
	if err != nil {
		h.log.Error("encode failed", "err", err)
		return 0
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	n := 0
	for c := range h.clients {
		if c == from {
			continue
		}
		select {
		case c.send <- b:
			n++
		default:
			h.log.Warn("slow client dropped", "replica", c.id, "remote", c.remote)
			c.cancel()
		}
	}
	return n
}

// enqueue queues a message for one client, waiting if its queue is full.
func (h *Hub) enqueue(ctx context.Context, c *client, m protocol.Message) bool {
	b, err := protocol.Encode(m)
	if err != nil {
		h.log.Error("encode failed", "err", err)
		return false
	}
	select {
	case c.send <- b:
		return true
	case <-ctx.Done():
		return false
	}
}

// writeLoop is the only goroutine that writes to c.conn.
func (h *Hub) writeLoop(ctx context.Context, c *client) {
	defer c.cancel()
	ping := time.NewTicker(h.opts.PingInterval)
	defer ping.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case b := <-c.send:
			wctx, cancel := context.WithTimeout(ctx, h.opts.WriteTimeout)
			err := c.conn.Write(wctx, websocket.MessageText, b)
			cancel()
			if err != nil {
				return
			}
		case <-ping.C:
			pctx, cancel := context.WithTimeout(ctx, h.opts.WriteTimeout)
			err := c.conn.Ping(pctx)
			cancel()
			if err != nil {
				return
			}
		}
	}
}

func (h *Hub) register(c *client) {
	h.mu.Lock()
	h.clients[c] = struct{}{}
	n := len(h.clients)
	h.mu.Unlock()
	h.log.Info("clients", "connected", n)
}

func (h *Hub) unregister(c *client) {
	h.mu.Lock()
	delete(h.clients, c)
	n := len(h.clients)
	h.mu.Unlock()
	h.log.Info("clients", "connected", n)
}

// Stats is a snapshot for the /stats endpoint.
type Stats struct {
	Connected     int                    `json:"connected"`
	Replicas      []string               `json:"replicas"`
	VersionVector protocol.VersionVector `json:"vv"`
}

func (h *Hub) Stats() Stats {
	h.mu.Lock()
	defer h.mu.Unlock()
	s := Stats{Connected: len(h.clients), Replicas: []string{}, VersionVector: h.store.VersionVector()}
	for c := range h.clients {
		s.Replicas = append(s.Replicas, c.id)
	}
	return s
}

// Shutdown disconnects every client, e.g. on SIGTERM during an ECS deploy.
// Clients reconnect to the new task and catch up from the store.
func (h *Hub) Shutdown() {
	h.mu.Lock()
	defer h.mu.Unlock()
	for c := range h.clients {
		go c.conn.Close(websocket.StatusGoingAway, "relay shutting down")
	}
}

func readMessage(ctx context.Context, conn *websocket.Conn) (protocol.Message, error) {
	_, data, err := conn.Read(ctx)
	if err != nil {
		return protocol.Message{}, err
	}
	return protocol.Decode(data)
}