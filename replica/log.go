package replica

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
)

// record is one line of the on-disk log: either an op this replica has
// applied (its own or a remote one) or the relay's ack of our own ops.
type record struct {
	T  string `json:"t"`            // "op" or "ack"
	Op *Op    `json:"op,omitempty"` // for T == "op"
	N  int    `json:"n,omitempty"`  // for T == "ack": relay holds our ops with seq < N
}

// log is an append-only, fsynced JSON-lines file. Each record is written in a
// single write ending in '\n', so a crash can only leave a torn final line,
// which openLog discards.
type log struct {
	f *os.File
}

// openLog opens (creating if needed) the log at path and returns every intact
// record in it. A torn final line (no trailing newline) is truncated away.
func openLog(path string) (*log, []record, error) {
	data, err := os.ReadFile(path)
	if err != nil && !os.IsNotExist(err) {
		return nil, nil, err
	}

	var recs []record
	valid := 0 // byte length of the intact prefix
	rest := data
	for len(rest) > 0 {
		i := bytes.IndexByte(rest, '\n')
		if i < 0 {
			break // torn tail: no newline, so the write never completed
		}
		var r record
		if err := json.Unmarshal(rest[:i], &r); err != nil {
			return nil, nil, fmt.Errorf("corrupt log %s at byte %d: %w", path, valid, err)
		}
		recs = append(recs, r)
		valid += i + 1
		rest = rest[i+1:]
	}

	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o644)
	if err != nil {
		return nil, nil, err
	}
	if err := f.Truncate(int64(valid)); err != nil {
		f.Close()
		return nil, nil, err
	}
	if _, err := f.Seek(int64(valid), 0); err != nil {
		f.Close()
		return nil, nil, err
	}
	return &log{f: f}, recs, nil
}

// append durably writes one record. It returns only after fsync succeeds.
func (l *log) append(r record) error {
	b, err := json.Marshal(r)
	if err != nil {
		return err
	}
	b = append(b, '\n')
	if _, err := l.f.Write(b); err != nil {
		return err
	}
	return l.f.Sync()
}

func (l *log) close() error { return l.f.Close() }
