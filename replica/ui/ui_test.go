package ui

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/aidandomondon/cs6650-final-project/replica"
)

func newServer(t *testing.T, relayURL string) (*httptest.Server, *replica.Client) {
	t.Helper()
	r, err := replica.Open("alice", filepath.Join(t.TempDir(), "alice.log"))
	if err != nil {
		t.Fatal(err)
	}
	c := replica.NewClient(r, relayURL, nil)
	t.Cleanup(func() { c.Close() })
	srv := httptest.NewServer(Handler(c))
	t.Cleanup(srv.Close)
	return srv, c
}

func post(t *testing.T, url, body string, hdr map[string]string) *http.Response {
	t.Helper()
	req, _ := http.NewRequest("POST", url, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	for k, v := range hdr {
		req.Header.Set(k, v)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { resp.Body.Close() })
	return resp
}

func getState(t *testing.T, srv *httptest.Server) stateJSON {
	t.Helper()
	resp, err := http.Get(srv.URL + "/api/state")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var s stateJSON
	if err := json.NewDecoder(resp.Body).Decode(&s); err != nil {
		t.Fatal(err)
	}
	return s
}

func TestServesPage(t *testing.T) {
	srv, _ := newServer(t, "")
	resp, err := http.Get(srv.URL + "/")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 || !strings.HasPrefix(resp.Header.Get("Content-Type"), "text/html") {
		t.Fatalf("status=%d type=%q", resp.StatusCode, resp.Header.Get("Content-Type"))
	}
}

func TestDrawThenState(t *testing.T) {
	srv, _ := newServer(t, "")
	if r := post(t, srv.URL+"/api/draw", `{"pixels":[[1,1],[2,2],[3,3]]}`, nil); r.StatusCode != 200 {
		t.Fatalf("draw status %d", r.StatusCode)
	}
	s := getState(t, srv)
	if s.ID != "alice" || s.Ops != 1 || s.Pending != 1 || len(s.Pixels) != 3 || s.Hash == "" {
		t.Fatalf("unexpected state: %+v", s)
	}
	if s.Connected || s.HasRelay {
		t.Fatalf("no relay configured, got connected=%v hasRelay=%v", s.Connected, s.HasRelay)
	}
}

func TestDrawRejectsBadInput(t *testing.T) {
	srv, _ := newServer(t, "")
	for name, body := range map[string]string{
		"empty":   `{"pixels":[]}`,
		"garbage": `not json`,
		"missing": `{}`,
	} {
		if r := post(t, srv.URL+"/api/draw", body, nil); r.StatusCode != http.StatusBadRequest {
			t.Errorf("%s: status %d, want 400", name, r.StatusCode)
		}
	}
	if s := getState(t, srv); s.Ops != 0 {
		t.Fatalf("bad requests created %d ops", s.Ops)
	}
}

func TestConnectWithoutRelayIsAnError(t *testing.T) {
	srv, _ := newServer(t, "")
	if r := post(t, srv.URL+"/api/connect", "", nil); r.StatusCode != http.StatusBadRequest {
		t.Fatalf("status %d, want 400", r.StatusCode)
	}
}

func TestCrossOriginPostIsRefused(t *testing.T) {
	srv, _ := newServer(t, "")
	r := post(t, srv.URL+"/api/draw", `{"pixels":[[1,1]]}`, map[string]string{"Origin": "https://evil.example"})
	if r.StatusCode != http.StatusForbidden {
		t.Fatalf("status %d, want 403", r.StatusCode)
	}
	same := post(t, srv.URL+"/api/draw", `{"pixels":[[1,1]]}`, map[string]string{"Origin": srv.URL})
	if same.StatusCode != 200 {
		t.Fatalf("same-origin status %d, want 200", same.StatusCode)
	}
	if s := getState(t, srv); s.Ops != 1 {
		t.Fatalf("ops=%d, want 1 (only the same-origin draw)", s.Ops)
	}
}
