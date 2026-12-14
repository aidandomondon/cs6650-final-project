// Package protocol defines the wire protocol sent between replicas and the
// relay over WebSocket.
//
// Message flow:
// Replica -> Relay: `hello` {replicaId, vv} on connect or reconnect
// Relay -> Replica: `catchup` {ops} with operations missing from the replica
// Both ways: `ops` {ops} to exchange new operations
// Relay -> Replica: `ack` {vv} with the highest contiguous stored count per replica
package protocol

import (
	"encoding/json"
	"fmt"
)

// Message types.
const (
	TypeHello   = "hello"
	TypeCatchup = "catchup"
	TypeOps     = "ops"
	TypeAck     = "ack"
)

// Op is one stroke operation. (ReplicaID, Seq) is its globally unique ID.
type Op struct {
	ReplicaID string   `json:"r"` // replica that created the stroke
	Seq       int      `json:"s"` // per-replica sequence number
	Lamport   int      `json:"l"` // Lamport timestamp; draw order is (Lamport, ReplicaID)
	Pixels    [][2]int `json:"p"` // [[x,y], ...] pixels the stroke fills
}

// Key returns the op's unique ID (ReplicaID:Seq).
func (o Op) Key() string { return fmt.Sprintf("%s:%d", o.ReplicaID, o.Seq) }

// VersionVector maps replica ID -> number of contiguous ops held from that
// replica. vv["A"] == 3 means ops A:0, A:1, A:2 are held. It is
// the next sequence number expected from that replica. Missing keys mean 0.
type VersionVector map[string]int

// Copy returns an independent copy.
func (vv VersionVector) Copy() VersionVector {
	out := make(VersionVector, len(vv))
	for k, v := range vv {
		out[k] = v
	}
	return out
}

type Message struct {
	Type      string        `json:"type"`
	ReplicaID string        `json:"replicaId,omitempty"`
	VV        VersionVector `json:"vv,omitempty"`
	Ops       []Op          `json:"ops,omitempty"`
	Done      bool          `json:"done,omitempty"` // Done marks the last chunk of a catch-up.
}

func Hello(replicaID string, vv VersionVector) Message {
	return Message{Type: TypeHello, ReplicaID: replicaID, VV: vv}
}

func Catchup(ops []Op, done bool) Message {
	return Message{Type: TypeCatchup, Ops: ops, Done: done}
}

func Ops(ops []Op) Message { return Message{Type: TypeOps, Ops: ops} }

func Ack(vv VersionVector) Message { return Message{Type: TypeAck, VV: vv} }

// serializes a message to JSON.
func Encode(m Message) ([]byte, error) { return json.Marshal(m) }

// Decode parses and validates a message.
func Decode(data []byte) (Message, error) {
	var m Message
	if err := json.Unmarshal(data, &m); err != nil {
		return m, fmt.Errorf("decode message: %w", err)
	}
	return m, m.Validate()
}

// Validate checks the fields required by each message type.
func (m Message) Validate() error {
	switch m.Type {
	case TypeHello:
		if m.ReplicaID == "" {
			return fmt.Errorf("hello: missing replicaId")
		}
	case TypeOps, TypeCatchup:
		for _, op := range m.Ops {
			if op.ReplicaID == "" || op.Seq < 0 {
				return fmt.Errorf("%s: invalid op %q", m.Type, op.Key())
			}
		}
	case TypeAck:
	default:
		return fmt.Errorf("unknown message type %q", m.Type)
	}
	return nil
}
