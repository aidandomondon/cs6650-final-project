package replica

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"sync"
)

// ErrInUse means another process already has this replica's log open.
// Two processes sharing one log (or one replica ID) would write overlapping
// records and reuse stroke IDs, so the second one must refuse to start.
var ErrInUse = errors.New("replica log is already in use by another process")

// record is one line of the on-disk log: either an op this replica has
// applied (its own or a remote one) or the relay's ack of our own ops.
type record struct {
	T  string `json:"t"`            // "op" or "ack"
	Op *Op    `json:"op,omitempty"` // for T == "op"
	N  int    `json:"n,omitempty"`  // for T == "ack": relay holds our ops with seq < N
}

// log is an append-only, fsynced JSON-lines file. Each record is written in a
// single append-mode write ending in '\n', so a crash can only leave a torn
// final line, which openLog discards. A lock held for the life of the log
// keeps a second process from opening it.
type log struct {
	f    *os.File
	lock *fileLock
	once sync.Once
}

// openLog takes the log's lock, opens (creating if needed) the log at path and
// returns every intact record in it. A torn final line (no trailing newline)
// is truncated away. The lock is released by the operating system if the
// process dies, so a crash never leaves a stale lock behind.
func openLog(path string) (*log, []record, error) {
	lock, err := lockFile(path + ".lock")
	if err != nil {
		if errors.Is(err, ErrInUse) {
			return nil, nil, fmt.Errorf("%w: %s", ErrInUse, path)
		}
		return nil, nil, err
	}
	fail := func(err error) (*log, []record, error) {
		lock.unlock()
		return nil, nil, err
	}

	data, err := os.ReadFile(path)
	if err != nil && !os.IsNotExist(err) {
		return fail(err)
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
			return fail(fmt.Errorf("corrupt log %s at byte %d (%v): move the file aside and restart; "+
				"the replica will rebuild from the relay", path, valid, err))
		}
		recs = append(recs, r)
		valid += i + 1
		rest = rest[i+1:]
	}

	// Drop a torn tail before opening in append mode (append-only handles
	// cannot truncate on Windows).
	if valid < len(data) {
		if err := os.Truncate(path, int64(valid)); err != nil {
			return fail(err)
		}
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		return fail(err)
	}
	return &log{f: f, lock: lock}, recs, nil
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

// close closes the file and releases the lock. It is safe to call twice.
func (l *log) close() error {
	var err error
	l.once.Do(func() {
		err = l.f.Close()
		l.lock.unlock()
	})
	return err
}
