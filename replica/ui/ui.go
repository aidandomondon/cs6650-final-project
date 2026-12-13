// Package ui serves a tiny local web page for one replica: a canvas to draw on,
// plus the replica's link state and hash. The browser only ever talks to its
// own replica process; the replica's Client talks to the relay. So offline
// mode, the op log and sync all behave exactly as in the CLI.
package ui

import (
	_ "embed"
	"encoding/json"
	"net/http"
	"net/url"
	"sort"

	"github.com/aidandomondon/cs6650-final-project/replica"
)

//go:embed index.html
var page []byte

const (
	maxPixelsPerStroke = 20000
	maxBody            = 1 << 20
)

// Handler returns the HTTP handler for one replica.
func Handler(c Replica) http.Handler {
	s := &server{c: c}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /{$}", s.index)
	mux.HandleFunc("GET /api/state", s.state)
	mux.HandleFunc("POST /api/draw", s.guard(s.draw))
	mux.HandleFunc("POST /api/connect", s.guard(s.connect))
	mux.HandleFunc("POST /api/disconnect", s.guard(s.disconnect))
	return mux
}

// Replica is the part of replica.Client the UI needs.
type Replica interface {
	Draw(pixels [][2]int) (replica.Op, error)
	Pixels() map[[2]int]struct{}
	Connect()
	Disconnect()
	Connected() bool
	HasRelay() bool
	Status() replica.Status
}

type server struct{ c Replica }

func (s *server) index(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.Write(page)
}

type stateJSON struct {
	ID        string   `json:"id"`
	Connected bool     `json:"connected"`
	HasRelay  bool     `json:"hasRelay"`
	Ops       int      `json:"ops"`
	Pending   int      `json:"pending"`
	Acked     int      `json:"acked"`
	Hash      string   `json:"hash"`
	Pixels    [][2]int `json:"pixels"`
}

func (s *server) state(w http.ResponseWriter, r *http.Request) {
	st := s.c.Status()
	px := make([][2]int, 0)
	for p := range s.c.Pixels() {
		px = append(px, p)
	}
	sort.Slice(px, func(i, j int) bool {
		if px[i][0] != px[j][0] {
			return px[i][0] < px[j][0]
		}
		return px[i][1] < px[j][1]
	})
	writeJSON(w, http.StatusOK, stateJSON{
		ID: st.ID, Connected: s.c.Connected(), HasRelay: s.c.HasRelay(),
		Ops: st.Ops, Pending: st.Pending, Acked: st.Acked, Hash: st.Hash, Pixels: px,
	})
}

func (s *server) draw(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Pixels [][2]int `json:"pixels"`
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxBody)
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		http.Error(w, "bad json", http.StatusBadRequest)
		return
	}
	if len(body.Pixels) == 0 || len(body.Pixels) > maxPixelsPerStroke {
		http.Error(w, "stroke must have 1.."+"20000 pixels", http.StatusBadRequest)
		return
	}
	op, err := s.c.Draw(body.Pixels)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"id": op.Key(), "lamport": op.Lamport})
}

func (s *server) connect(w http.ResponseWriter, r *http.Request) {
	if !s.c.HasRelay() {
		http.Error(w, "no relay configured; start the replica with -relay", http.StatusBadRequest)
		return
	}
	s.c.Connect()
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *server) disconnect(w http.ResponseWriter, r *http.Request) {
	s.c.Disconnect()
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

// guard rejects cross-site POSTs. The server listens on localhost, but any
// web page you visit could still make your browser POST to it, so a request
// that carries an Origin header must come from this same host.
func (s *server) guard(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if o := r.Header.Get("Origin"); o != "" {
			u, err := url.Parse(o)
			if err != nil || u.Host != r.Host {
				http.Error(w, "cross-origin request refused", http.StatusForbidden)
				return
			}
		}
		next(w, r)
	}
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	json.NewEncoder(w).Encode(v)
}
