package relay

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/aidandomondon/cs6650-final-project/sync/protocol"
	"github.com/aidandomondon/cs6650-final-project/sync/store"
)

func startRelay(t *testing.T) (url string, hub *Hub) {
	t.Helper()
	opts := DefaultOptions()
	opts.CatchupChunk = 100 // force multiple chunks in tests
	hub = New(store.NewMemory(), slog.New(slog.NewTextHandler(io.Discard, nil)), opts)
	srv := httptest.NewServer(http.HandlerFunc(hub.ServeWS))
	t.Cleanup(srv.Close)
	return "ws" + strings.TrimPrefix(srv.URL, "http"), hub
}

// testClient is a bare-bones replica that speaks the protocol by hand.
type testClient struct {
	t    *testing.T
	conn *websocket.Conn
}

func (c *testClient) send(m protocol.Message) {
	c.t.Helper()
	b, _ := protocol.Encode(m)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if err := c.conn.Write(ctx, websocket.MessageText, b); err != nil {
		c.t.Fatalf("write: %v", err)
	}
}

func (c *testClient) recv() protocol.Message {
	c.t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	_, b, err := c.conn.Read(ctx)
	if err != nil {
		c.t.Fatalf("read: %v", err)
	}
	m, err := protocol.Decode(b)
	if err != nil {
		c.t.Fatalf("decode: %v", err)
	}
	return m
}

func (c *testClient) expect(typ string) protocol.Message {
	c.t.Helper()
	m := c.recv()
	if m.Type != typ {
		c.t.Fatalf("got %s message, want %s: %+v", m.Type, typ, m)
	}
	return m
}

// connect dials, sends hello, and returns the client plus everything it
// received during catch-up and the post-catch-up ack.
func connect(t *testing.T, url, id string, vv protocol.VersionVector) (*testClient, []protocol.Op, protocol.VersionVector) {
	t.Helper()
	conn, _, err := websocket.Dial(context.Background(), url+"/ws", nil)
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	conn.SetReadLimit(8 << 20)
	t.Cleanup(func() { conn.CloseNow() })
	c := &testClient{t, conn}
	c.send(protocol.Hello(id, vv))
	// Live ops may be interleaved with catch-up chunks; collect both, deduped.
	seen := map[string]bool{}
	var ops []protocol.Op
	for {
		m := c.recv()
		if m.Type != protocol.TypeCatchup && m.Type != protocol.TypeOps {
			t.Fatalf("during catch-up got %s, want catchup or ops", m.Type)
		}
		for _, op := range m.Ops {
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

func mkOps(r string, from, to int) []protocol.Op {
	var ops []protocol.Op
	for i := from; i < to; i++ {
		ops = append(ops, protocol.Op{ReplicaID: r, Seq: i, Lamport: i + 1, Pixels: [][2]int{{i, i}}})
	}
	return ops
}

func TestLiveForwarding(t *testing.T) {
	url, _ := startRelay(t)
	a, _, _ := connect(t, url, "A", nil)
	b, _, _ := connect(t, url, "B", nil)

	a.send(protocol.Ops(mkOps("A", 0, 2)))

	if ack := a.expect(protocol.TypeAck); ack.VV["A"] != 2 {
		t.Errorf("ack = %v, want A:2", ack.VV)
	}
	got := b.expect(protocol.TypeOps)
	if len(got.Ops) != 2 || got.Ops[1].Key() != "A:1" {
		t.Errorf("B received %+v", got.Ops)
	}
}

func TestCatchupOnReconnect(t *testing.T) {
	url, _ := startRelay(t)
	a, _, _ := connect(t, url, "A", nil)
	a.send(protocol.Ops(mkOps("A", 0, 1000))) // 1,000 offline ops replayed at once
	a.expect(protocol.TypeAck)

	// A brand-new replica gets everything, in several chunks.
	_, ops, _ := connect(t, url, "B", nil)
	if len(ops) != 1000 {
		t.Fatalf("catch-up from empty = %d ops, want 1000", len(ops))
	}
	// A replica that was nearly up to date gets only what it lacks.
	_, ops, _ = connect(t, url, "C", protocol.VersionVector{"A": 990})
	if len(ops) != 10 || ops[0].Key() != "A:990" {
		t.Fatalf("catch-up from A:990 = %d ops starting %v", len(ops), ops)
	}
}

func TestHelloAckTellsReplicaWhatToResend(t *testing.T) {
	url, _ := startRelay(t)
	a, _, _ := connect(t, url, "A", nil)
	a.send(protocol.Ops(mkOps("A", 0, 3)))
	a.expect(protocol.TypeAck)
	a.conn.Close(websocket.StatusNormalClosure, "")

	// A drew A:3 and A:4 offline. On reconnect the ack says the relay holds 3,
	// so A knows to resend from seq 3.
	_, _, ack := connect(t, url, "A", protocol.VersionVector{"A": 5})
	if ack["A"] != 3 {
		t.Errorf("reconnect ack = %v, want A:3", ack)
	}
}

func TestDuplicatesNotRebroadcast(t *testing.T) {
	url, _ := startRelay(t)
	a, _, _ := connect(t, url, "A", nil)
	b, _, _ := connect(t, url, "B", nil)

	a.send(protocol.Ops(mkOps("A", 0, 1)))
	a.send(protocol.Ops(mkOps("A", 0, 1))) // resend, e.g. ack was lost
	a.send(protocol.Ops(mkOps("A", 1, 2)))

	if got := b.expect(protocol.TypeOps); got.Ops[0].Key() != "A:0" {
		t.Fatalf("first forward = %v", got.Ops)
	}
	if got := b.expect(protocol.TypeOps); got.Ops[0].Key() != "A:1" {
		t.Fatalf("second forward = %v, want A:1 (duplicate A:0 should be skipped)", got.Ops)
	}
	// The duplicate still gets acked, so the sender can stop resending.
	for i := 0; i < 3; i++ {
		a.expect(protocol.TypeAck)
	}
}

func TestSenderDoesNotReceiveOwnOps(t *testing.T) {
	url, _ := startRelay(t)
	a, _, _ := connect(t, url, "A", nil)
	a.send(protocol.Ops(mkOps("A", 0, 1)))
	a.expect(protocol.TypeAck)

	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	if _, b, err := a.conn.Read(ctx); err == nil {
		t.Errorf("sender got unexpected message %s", b)
	}
}

func TestFirstMessageMustBeHello(t *testing.T) {
	url, _ := startRelay(t)
	conn, _, err := websocket.Dial(context.Background(), url+"/ws", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.CloseNow()
	c := &testClient{t, conn}
	c.send(protocol.Ops(mkOps("A", 0, 1)))

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	_, _, err = conn.Read(ctx)
	if websocket.CloseStatus(err) != websocket.StatusPolicyViolation {
		t.Errorf("err = %v, want policy-violation close", err)
	}
}

func TestStats(t *testing.T) {
	url, hub := startRelay(t)
	connect(t, url, "A", nil)
	connect(t, url, "B", nil)
	if s := hub.Stats(); s.Connected != 2 {
		t.Errorf("stats = %+v", s)
	}
}
