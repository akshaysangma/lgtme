package httpapi

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"testing/fstest"
)

func newServer(t *testing.T) (*Server, http.Handler) {
	t.Helper()
	s := &Server{Static: fstest.MapFS{"index.html": {Data: []byte("<html>ui</html>")}}, CLIToken: "cli-secret"}
	ln, err := s.Listen(0)
	if err != nil {
		t.Fatal(err)
	}
	ln.Close()
	return s, s.Handler()
}

func do(h http.Handler, s *Server, method, path, body string, hdr map[string]string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, path, strings.NewReader(body))
	r.Host = "127.0.0.1:" + strconv.Itoa(s.Port())
	for k, v := range hdr {
		r.Header.Set(k, v)
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}

func TestGuard(t *testing.T) {
	s, h := newServer(t)
	cases := []struct {
		name string
		host string
		hdr  map[string]string
		want int
	}{
		{"ok", "", nil, http.StatusOK},
		{"localhost", "localhost:" + strconv.Itoa(s.Port()), nil, http.StatusOK},
		{"dns rebinding", "evil.example:" + strconv.Itoa(s.Port()), nil, http.StatusForbidden},
		{"wrong port", "127.0.0.1:1", nil, http.StatusForbidden},
		{"cross-site", "", map[string]string{"Sec-Fetch-Site": "cross-site"}, http.StatusForbidden},
		{"same-site other port", "", map[string]string{"Sec-Fetch-Site": "same-site"}, http.StatusForbidden},
		{"foreign origin", "", map[string]string{"Origin": "http://evil.example"}, http.StatusForbidden},
		{"same origin", "", map[string]string{"Sec-Fetch-Site": "same-origin", "Origin": "http://127.0.0.1:" + strconv.Itoa(s.Port())}, http.StatusOK},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			r := httptest.NewRequest(http.MethodGet, "/", nil)
			r.Host = "127.0.0.1:" + strconv.Itoa(s.Port())
			if c.host != "" {
				r.Host = c.host
			}
			for k, v := range c.hdr {
				r.Header.Set(k, v)
			}
			w := httptest.NewRecorder()
			h.ServeHTTP(w, r)
			if w.Code != c.want {
				t.Fatalf("status = %d, want %d", w.Code, c.want)
			}
			if c.want == http.StatusOK && !strings.Contains(w.Header().Get("Content-Security-Policy"), "frame-ancestors 'none'") {
				t.Fatal("missing CSP")
			}
		})
	}
}

func TestKeyExchange(t *testing.T) {
	s, h := newServer(t)
	// The API needs a token.
	if w := do(h, s, http.MethodGet, "/api/prs/o/r/1", "", nil); w.Code != http.StatusUnauthorized {
		t.Fatalf("no token: %d", w.Code)
	}
	if w := do(h, s, http.MethodGet, "/api/prs/o/r/1", "", map[string]string{tokenHeader: "guess"}); w.Code != http.StatusUnauthorized {
		t.Fatalf("bad token: %d", w.Code)
	}
	if w := do(h, s, http.MethodPost, "/api/prs/o/r/1/design", `{}`, nil); w.Code != http.StatusUnauthorized {
		t.Fatalf("design without a token: %d", w.Code)
	}
	if w := do(h, s, http.MethodPut, "/api/prs/o/r/1/model", `{"model":"haiku"}`, nil); w.Code != http.StatusUnauthorized {
		t.Fatalf("model without a token: %d", w.Code)
	}
	if w := do(h, s, http.MethodPost, "/api/prs/o/r/1/terminal", ``, nil); w.Code != http.StatusUnauthorized {
		t.Fatalf("terminal without a token: %d", w.Code)
	}
	// Only the CLI (holding the CLI token) can get a browser key.
	if w := do(h, s, http.MethodPost, "/api/cli/key", `{}`, map[string]string{"X-LGTMe-CLI-Token": "nope"}); w.Code != http.StatusUnauthorized {
		t.Fatalf("bad cli token: %d", w.Code)
	}
	key := s.IssueKey()
	w := do(h, s, http.MethodPost, "/api/session", `{"key":"`+key+`"}`, nil)
	if w.Code != http.StatusOK {
		t.Fatalf("exchange: %d %s", w.Code, w.Body)
	}
	var out struct{ Token string }
	json.NewDecoder(w.Body).Decode(&out)
	if !s.validToken(out.Token) {
		t.Fatal("token not valid")
	}
	// Keys are single-use.
	if w := do(h, s, http.MethodPost, "/api/session", `{"key":"`+key+`"}`, nil); w.Code != http.StatusUnauthorized {
		t.Fatalf("key reused: %d", w.Code)
	}
	// Unknown JSON fields and oversized bodies are refused.
	if w := do(h, s, http.MethodPost, "/api/session", `{"key":"x","extra":1}`, nil); w.Code != http.StatusBadRequest {
		t.Fatalf("unknown field: %d", w.Code)
	}
	big := `{"key":"` + strings.Repeat("a", 2<<20) + `"}`
	if w := do(h, s, http.MethodPost, "/api/session", big, nil); w.Code != http.StatusRequestEntityTooLarge && w.Code != http.StatusBadRequest {
		t.Fatalf("big body: %d", w.Code)
	}
}

// session returns a valid token, as the browser gets it.
func session(t *testing.T, s *Server, h http.Handler) map[string]string {
	t.Helper()
	w := do(h, s, http.MethodPost, "/api/session", `{"key":"`+s.IssueKey()+`"}`, nil)
	var out struct{ Token string }
	if err := json.NewDecoder(w.Body).Decode(&out); err != nil || out.Token == "" {
		t.Fatalf("session: %d %s", w.Code, w.Body)
	}
	return map[string]string{tokenHeader: out.Token}
}

func TestHomeNeedsToken(t *testing.T) {
	s, h := newServer(t)
	for _, c := range []struct{ method, path, body string }{
		{http.MethodGet, "/api/home/prs", ""},
		{http.MethodGet, "/api/home/prs?refresh=1", ""},
		{http.MethodGet, "/api/home/recent", ""},
		{http.MethodPost, "/api/open", `{"input":"o/r#1"}`},
	} {
		if w := do(h, s, c.method, c.path, c.body, nil); w.Code != http.StatusUnauthorized {
			t.Errorf("%s %s without a token: %d", c.method, c.path, w.Code)
		}
		if w := do(h, s, c.method, c.path, c.body, map[string]string{tokenHeader: "guess"}); w.Code != http.StatusUnauthorized {
			t.Errorf("%s %s with a wrong token: %d", c.method, c.path, w.Code)
		}
	}
}

func TestOpenRejectsBadInput(t *testing.T) {
	s, h := newServer(t)
	tok := session(t, s, h)
	for _, in := range []string{"", "acme/payments", "https://github.com/acme/payments/issues/4", "https://evil.example/a/b/pull/1"} {
		body, _ := json.Marshal(map[string]string{"input": in})
		w := do(h, s, http.MethodPost, "/api/open", string(body), tok)
		var e struct{ Code, Error string }
		json.NewDecoder(w.Body).Decode(&e)
		if w.Code != http.StatusBadRequest || e.Code != "bad_pr" || !strings.Contains(e.Error, "isn't a pull request") {
			t.Errorf("open %q: %d %+v", in, w.Code, e)
		}
	}
	if w := do(h, s, http.MethodPost, "/api/open", `{"input":"o/r#1","x":1}`, tok); w.Code != http.StatusBadRequest {
		t.Errorf("unknown field: %d", w.Code)
	}
}
