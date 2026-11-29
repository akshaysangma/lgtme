package codexapp

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// fakeServer writes an executable shell script standing in for `codex`.
func fakeServer(t *testing.T, script string) string {
	t.Helper()
	bin := filepath.Join(t.TempDir(), "codex")
	if err := os.WriteFile(bin, []byte("#!/bin/sh\n"+script), 0o700); err != nil { // #nosec G306 -- test fake, must be executable
		t.Fatal(err)
	}
	return bin
}

func start(t *testing.T, script string, opts Options) *Conn {
	t.Helper()
	opts.Binary = fakeServer(t, script)
	if opts.StopGrace == 0 {
		opts.StopGrace = time.Second
	}
	c, err := Start(opts)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = c.Close() })
	return c
}

func ctx(t *testing.T) context.Context {
	c, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	t.Cleanup(cancel)
	return c
}

func TestCallNotifyAndServerRequest(t *testing.T) {
	out := filepath.Join(t.TempDir(), "out")
	// Answer the first request, send a notification and a server request,
	// then record what the client sends back.
	script := `read line
echo "$line" > ` + out + `.1
echo '{"method":"note/one","params":{"n":1}}'
echo '{"id":1,"result":{"ok":true}}'
echo '{"id":"srv-1","method":"ask/me","params":{"q":"?"}}'
read reply
echo "$reply" > ` + out + `.2
read note
echo "$note" > ` + out + `.3
cat > /dev/null
`
	var observed []string
	c := start(t, script, Options{
		Handler: func(_ context.Context, req Request) (any, *RPCError) {
			if req.Method != "ask/me" || string(req.ID) != `"srv-1"` {
				t.Errorf("request = %+v", req)
			}
			return map[string]string{"answer": "42"}, nil
		},
		Observe: func(n Notification) { observed = append(observed, n.Method) },
	})
	var res struct{ OK bool }
	if err := c.Call(ctx(t), "do/it", map[string]int{"x": 1}, &res); err != nil || !res.OK {
		t.Fatalf("Call = %+v, %v", res, err)
	}
	n, ok := c.Pop()
	if !ok || n.Method != "note/one" || string(n.Params) != `{"n":1}` {
		t.Fatalf("Pop = %+v, %v", n, ok)
	}
	if len(observed) != 1 {
		t.Errorf("observed = %v", observed)
	}
	// The handler answers on its own goroutine: wait for its reply before
	// sending anything else.
	waitFile(t, out+".2")
	if err := c.Notify("done", nil); err != nil {
		t.Fatal(err)
	}
	waitFile(t, out+".3")
	for f, want := range map[string]string{
		".1": `{"id":1,"method":"do/it","params":{"x":1}}`,
		".2": `{"id":"srv-1","result":{"answer":"42"}}`,
		".3": `{"method":"done"}`,
	} {
		b, _ := os.ReadFile(out + f) // #nosec G304 -- test temp file
		if got := strings.TrimSpace(string(b)); got != want {
			t.Errorf("line %s = %s, want %s", f, got, want)
		}
	}
}

func waitFile(t *testing.T, path string) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if b, err := os.ReadFile(path); err == nil && len(b) > 0 { // #nosec G304 -- test temp file
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("%s was never written", path)
}

func TestErrorResponse(t *testing.T) {
	c := start(t, `read line
echo '{"id":1,"error":{"code":-32600,"message":"no rollout found for thread id x"}}'
cat > /dev/null
`, Options{})
	err := c.Call(ctx(t), "thread/resume", nil, nil)
	var rerr *RPCError
	if !errors.As(err, &rerr) || rerr.Code != CodeInvalidRequest || !strings.Contains(rerr.Message, "no rollout") {
		t.Fatalf("err = %v", err)
	}
}

// An error answering no request (id null) is logged once, not per line, and
// doesn't disturb the connection.
func TestStrayErrorsLoggedOnce(t *testing.T) {
	var logs strings.Builder
	var mu sync.Mutex
	log := slog.New(slog.NewTextHandler(writerFunc(func(p []byte) (int, error) {
		mu.Lock()
		defer mu.Unlock()
		return logs.Write(p)
	}), nil))
	c := start(t, `read line
i=0
while [ $i -lt 20 ]; do echo '{"error":{"code":-32601,"message":"unknown method initialized"},"id":null}'; i=$((i+1)); done
echo 'not json'
echo '{}'
echo '{"id":1,"result":{}}'
cat > /dev/null
`, Options{Logger: log})
	if err := c.Call(ctx(t), "x", nil, nil); err != nil {
		t.Fatal(err)
	}
	if c.Err() != nil {
		t.Errorf("Err = %v", c.Err())
	}
	mu.Lock()
	defer mu.Unlock()
	if n := strings.Count(logs.String(), "level=WARN msg=\"codex reported a protocol error"); n != 1 {
		t.Errorf("%d protocol warnings, want 1:\n%s", n, logs.String())
	}
	if strings.Contains(logs.String(), "without method or id") {
		t.Errorf("later protocol errors logged as warnings:\n%s", logs.String())
	}
}

type writerFunc func([]byte) (int, error)

func (f writerFunc) Write(p []byte) (int, error) { return f(p) }

func TestUnhandledRequestGetsError(t *testing.T) {
	out := filepath.Join(t.TempDir(), "out")
	start(t, `echo '{"id":7,"method":"item/tool/call","params":{}}'
read reply
echo "$reply" > `+out+`
cat > /dev/null
`, Options{})
	waitFile(t, out)
	b, _ := os.ReadFile(out) // #nosec G304 -- test temp file
	var m message
	if err := json.Unmarshal(b, &m); err != nil || m.Error == nil || m.Error.Code != CodeMethodNotFound || string(m.ID) != "7" {
		t.Fatalf("reply = %s (%v)", b, err)
	}
}

func TestCrash(t *testing.T) {
	c := start(t, `read line
echo "fatal: something broke" >&2
exit 3
`, Options{})
	err := c.Call(ctx(t), "initialize", nil, nil)
	if !errors.Is(err, ErrClosed) || !strings.Contains(err.Error(), "something broke") {
		t.Fatalf("err = %v", err)
	}
	select {
	case <-c.Done():
	case <-time.After(5 * time.Second):
		t.Fatal("Done not closed")
	}
	if err := c.Notify("x", nil); !errors.Is(err, ErrClosed) {
		t.Errorf("Notify after exit = %v", err)
	}
}

// The reader keeps reading (so responses arrive) even when nobody pops
// notifications.
func TestReaderNeverBlocks(t *testing.T) {
	c := start(t, `read line
i=0
while [ $i -lt 3000 ]; do echo '{"method":"spam","params":{"padding":"xxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxx"}}'; i=$((i+1)); done
echo '{"id":1,"result":{}}'
cat > /dev/null
`, Options{})
	if err := c.Call(ctx(t), "x", nil, nil); err != nil {
		t.Fatal(err)
	}
	n := 0
	for {
		if _, ok := c.Pop(); !ok {
			break
		}
		n++
	}
	if n != 3000 {
		t.Errorf("popped %d notifications, want 3000", n)
	}
}

func TestCallContextCancelled(t *testing.T) {
	c := start(t, `cat > /dev/null`, Options{})
	cctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	if err := c.Call(cctx, "x", nil, nil); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("err = %v", err)
	}
}

func TestCloseKillsStubbornProcess(t *testing.T) {
	c := start(t, `trap '' TERM
while :; do sleep 1; done
`, Options{StopGrace: 200 * time.Millisecond})
	begin := time.Now()
	if err := c.Close(); err != nil {
		t.Fatal(err)
	}
	if time.Since(begin) > 5*time.Second {
		t.Errorf("Close took %s", time.Since(begin))
	}
	if !errors.Is(c.Err(), ErrClosed) {
		t.Errorf("Err = %v", c.Err())
	}
}

func TestNotFound(t *testing.T) {
	_, err := Start(Options{Binary: filepath.Join(t.TempDir(), "nope")})
	if !errors.Is(err, ErrNotFound) {
		t.Fatalf("err = %v", err)
	}
}

func TestAgentEnv(t *testing.T) {
	env := AgentEnv([]string{
		"PATH=/bin", "HOME=/h", "GH_TOKEN=x", "GITHUB_TOKEN=x", "LGTME_PORT=1", "SSH_AUTH_SOCK=/s",
		"OPENAI_API_KEY=k", "CODEX_HOME=/c", "AZURE_OPENAI_API_KEY=a", "AWS_PROFILE=p", "STRIPE_SECRET=s",
	})
	got := strings.Join(env, " ")
	for _, want := range []string{"PATH=/bin", "HOME=/h", "OPENAI_API_KEY=k", "CODEX_HOME=/c", "AZURE_OPENAI_API_KEY=a", "AWS_PROFILE=p"} {
		if !strings.Contains(got, want) {
			t.Errorf("env lacks %s: %s", want, got)
		}
	}
	for _, bad := range []string{"GH_TOKEN", "GITHUB_TOKEN", "LGTME_PORT", "SSH_AUTH_SOCK", "STRIPE_SECRET"} {
		if strings.Contains(got, bad+"=") {
			t.Errorf("env keeps %s: %s", bad, got)
		}
	}
}
