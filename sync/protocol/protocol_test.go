package protocol

import (
	"reflect"
	"testing"
)

func TestRoundTrip(t *testing.T) {
	msgs := []Message{
		Hello("A", VersionVector{"A": 3, "B": 5}),
		Ops([]Op{{ReplicaID: "A", Seq: 3, Lamport: 9, Pixels: [][2]int{{1, 2}, {1, 3}}}}),
		Ack(VersionVector{"A": 4}),
		Catchup([]Op{{ReplicaID: "B", Seq: 0, Lamport: 1, Pixels: [][2]int{{0, 0}}}}, true),
	}
	for _, m := range msgs {
		b, err := Encode(m)
		if err != nil {
			t.Fatal(err)
		}
		got, err := Decode(b)
		if err != nil {
			t.Fatalf("decode %s: %v", b, err)
		}
		if !reflect.DeepEqual(got, m) {
			t.Errorf("round trip mismatch:\n got  %+v\n want %+v", got, m)
		}
	}
}

func TestWireFormat(t *testing.T) {
	b, _ := Encode(Ops([]Op{{ReplicaID: "A", Seq: 3, Lamport: 9, Pixels: [][2]int{{1, 2}, {1, 3}}}}))
	want := `{"type":"ops","ops":[{"r":"A","s":3,"l":9,"p":[[1,2],[1,3]]}]}`
	if string(b) != want {
		t.Errorf("got  %s\nwant %s", b, want)
	}
}

func TestDecodeRejectsInvalid(t *testing.T) {
	for _, in := range []string{
		`not json`,
		`{"type":"bogus"}`,
		`{"type":"hello"}`,                      // missing replicaId
		`{"type":"ops","ops":[{"r":"","s":0}]}`, // missing replica
		`{"type":"ops","ops":[{"r":"A","s":-1}]}`,
	} {
		if _, err := Decode([]byte(in)); err == nil {
			t.Errorf("Decode(%s) = nil error, want error", in)
		}
	}
}
