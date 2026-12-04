package replica

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"
)

// fakeRelay follows the real relay's handshake and forwarding rules
// (hello -> catchup chunks -> ack -> ops/ack, broadcast to others) with an
// in-memory store. It never interprets strokes.
type fakeRelay struct {
	mu      sync.Mutex
	ops     map[string]Op
	next    map[string]int
	clients map[*websocket.Conn]string
	srv     *httptest.Server
}

func newFakeRelay(t *testing.T) *fakeRelay {
	f := &fakeRelay{ops: map[string]Op{}, next: map[string]int{}, clients: map[*websocket.Conn]string{}}
	f.srv = httptest.NewServer(http.HandlerFunc(f.serve))
	t.Cleanup(f.srv.Close)
	return f
}

func (f *fakeRelay) url() string { return "ws" + strings.TrimPrefix(f.srv.URL, "http") }

func (f *fakeRelay) send(ctx context.Context, c *websocket.Conn, m message) {
	b, _ := json.Marshal(m)
	c.Write(ctx, websocket.MessageText, b)
}

func (f *fakeRelay) serve(w http.ResponseWriter, r *http.Request) {
	conn, err := websocket.Accept(w, r, nil)
	if err != nil {
		return
	}
	defer conn.CloseNow()
	ctx := r.Context()
	_, data, err := conn.Read(ctx)
	var hello message
	if err != nil || json.Unmarshal(data, &hello) != nil || hello.Type != "hello" {
		return
	}

	f.mu.Lock()
	f.clients[conn] = hello.ReplicaID
	var missing []Op
	for _, op := range f.ops {
		if op.Seq >= hello.VV[op.ReplicaID] {
			missing = append(missing, op)
		}
	}
	own := f.next[hello.ReplicaID]
	f.mu.Unlock()
	defer func() { f.mu.Lock(); delete(f.clients, conn); f.mu.Unlock() }()

	f.send(ctx, conn, message{Type: "catchup", Ops: missing, Done: true})
	f.send(ctx, conn, message{Type: "ack", VV: map[string]int{hello.ReplicaID: own}})

	for {
		_, data, err := conn.Read(ctx)
		if err != nil {
			return
		}
		var m message
		if json.Unmarshal(data, &m) != nil || m.Type != "ops" {
			continue
		}
		f.mu.Lock()
		var fresh []Op
		ack := map[string]int{}
		for _, op := range m.Ops {
			if _, ok := f.ops[op.Key()]; !ok {
				f.ops[op.Key()] = op
				fresh = append(fresh, op)
			}
		}
		for _, op := range m.Ops {
			for {
				if _, ok := f.ops[Op{ReplicaID: op.ReplicaID, Seq: f.next[op.ReplicaID]}.Key()]; !ok {
					break
				}
				f.next[op.ReplicaID]++
			}
			ack[op.ReplicaID] = f.next[op.ReplicaID]
		}
		var others []*websocket.Conn
		for c := range f.clients {
			if c != conn {
				others = append(others, c)
			}
		}
		f.mu.Unlock()
		f.send(ctx, conn, message{Type: "ack", VV: ack})
		if len(fresh) > 0 {
			for _, c := range others {
				f.send(ctx, c, message{Type: "ops", Ops: fresh})
			}
		}
	}
}

func newClient(t *testing.T, id, url string) *Client {
	t.Helper()
	r, err := Open(id, filepath.Join(t.TempDir(), id+".log"))
	if err != nil {
		t.Fatal(err)
	}
	c := NewClient(r, url, t.Logf)
	t.Cleanup(func() { c.Close() })
	return c
}

func eventually(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for: %s", what)
}

func drawN(t *testing.T, c *Client, from, n int) {
	t.Helper()
	for i := from; i < from+n; i++ {
		if _, err := c.Draw([][2]int{{i, i}}); err != nil {
			t.Fatal(err)
		}
	}
}

func TestOfflineEditsFlushOnConnect(t *testing.T) {
	relay := newFakeRelay(t)
	a := newClient(t, "a", relay.url())
	drawN(t, a, 0, 5) // offline: nothing connected yet
	if got := len(a.Pending()); got != 5 {
		t.Fatalf("pending=%d, want 5", got)
	}
	a.Connect()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := a.WaitSynced(ctx); err != nil {
		t.Fatalf("never synced: %v (pending=%d)", err, len(a.Pending()))
	}
	relay.mu.Lock()
	defer relay.mu.Unlock()
	if len(relay.ops) != 5 || relay.next["a"] != 5 {
		t.Fatalf("relay holds %d ops, next=%d, want 5/5", len(relay.ops), relay.next["a"])
	}
}

func TestPartitionThenReconnectConverges(t *testing.T) {
	relay := newFakeRelay(t)
	a := newClient(t, "a", relay.url())
	b := newClient(t, "b", relay.url())
	a.Connect()
	b.Connect()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	a.WaitSynced(ctx)
	b.WaitSynced(ctx)

	drawN(t, a, 0, 3)
	eventually(t, "b receives a's live ops", func() bool { return b.Status().Ops == 3 })

	a.Disconnect() // a goes offline; b keeps drawing, a keeps drawing
	drawN(t, a, 10, 4)
	drawN(t, b, 20, 5)
	if a.Hash() == b.Hash() {
		t.Fatal("replicas should differ during the partition")
	}

	a.Connect() // heal
	eventually(t, "a and b converge", func() bool {
		return a.Status().Ops == 12 && b.Status().Ops == 12 && a.Hash() == b.Hash() && len(a.Pending()) == 0
	})
}

func TestRestartWithUnackedOpsResendsThem(t *testing.T) {
	relay := newFakeRelay(t)
	dir := t.TempDir()
	path := filepath.Join(dir, "a.log")

	r, _ := Open("a", path)
	c := NewClient(r, relay.url(), t.Logf)
	drawN(t, c, 0, 3) // never connected: all pending
	c.Close()         // "crash" before any ack

	r2, err := Open("a", path)
	if err != nil {
		t.Fatal(err)
	}
	c2 := NewClient(r2, relay.url(), t.Logf)
	t.Cleanup(func() { c2.Close() })
	drawN(t, c2, 3, 1) // seq must continue at 3, not restart at 0
	c2.Connect()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := c2.WaitSynced(ctx); err != nil {
		t.Fatal(err)
	}
	relay.mu.Lock()
	defer relay.mu.Unlock()
	if len(relay.ops) != 4 || relay.next["a"] != 4 {
		t.Fatalf("relay holds %d ops next=%d, want 4/4", len(relay.ops), relay.next["a"])
	}
}

func TestRetriesUntilRelayIsReachable(t *testing.T) {
	relay := newFakeRelay(t)
	url := relay.url()
	relay.srv.Close() // relay down

	a := newClient(t, "a", url)
	drawN(t, a, 0, 2)
	a.Connect()
	time.Sleep(300 * time.Millisecond)
	if a.Connected() {
		t.Fatal("should not be connected to a dead relay")
	}
	if len(a.Pending()) != 2 {
		t.Fatalf("pending=%d, want 2 (edits must survive an outage)", len(a.Pending()))
	}
}
