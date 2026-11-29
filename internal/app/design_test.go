package app

import (
	"context"
	"strings"
	"sync"
	"testing"

	"github.com/akshaysangma/lgtme/internal/agent"
	"github.com/akshaysangma/lgtme/internal/bridge"
	"github.com/akshaysangma/lgtme/internal/diff"
	"github.com/akshaysangma/lgtme/internal/prompt"
)

// designHarness is a fake agent that answers a design request by calling
// report_design through the bridge handler: first with mistakes, then
// correctly.
type designHarness struct {
	app     *App
	release chan struct{} // the first answer waits for it
	mu      sync.Mutex
	asked   []string
	errs    []string // what the bridge told the agent about its mistakes
	replies []string
}

func (d *designHarness) Name() string { return "Fake Agent" }
func (d *designHarness) ID() string   { return "fake" }
func (d *designHarness) Open(ctx context.Context, spec agent.Spec) (agent.Session, error) {
	return &designSession{d: d, key: spec.Key}, nil
}

type designSession struct {
	d   *designHarness
	key string
}

func (s *designSession) ID() string   { return "design-sess" }
func (s *designSession) Close() error { return nil }
func (s *designSession) Ask(ctx context.Context, p string, on func(agent.Event)) (agent.Result, error) {
	s.d.mu.Lock()
	s.d.asked = append(s.d.asked, p)
	first := len(s.d.asked) == 1
	s.d.mu.Unlock()
	if first && s.d.release != nil {
		select {
		case <-s.d.release:
		case <-ctx.Done():
			return agent.Result{IsError: true, ErrorKind: "cancelled"}, nil
		}
	}
	if !strings.Contains(p, "mcp__lgtme__report_design") {
		on(agent.Event{Kind: agent.TextDelta, Text: "A follow-up answer."})
		return agent.Result{}, nil
	}
	h := s.d.app.Bridge()
	_, err := h.ReportDesign(ctx, s.key, bridge.DesignArgs{
		Summary: "Changes A.",
		Items: []bridge.DesignItem{
			{Kind: "class-ish", Name: "A", Change: "changed", Path: "a.go", Line: 3},
			{Kind: "function", Name: "B", Change: "added", Path: "b.go", Line: 1},
		},
	})
	if err == nil {
		return agent.Result{}, errAgent("mistakes were accepted")
	}
	s.d.mu.Lock()
	s.d.errs = append(s.d.errs, err.Error())
	s.d.mu.Unlock()
	on(agent.Event{Kind: agent.ToolStart, ToolID: "d1", ToolName: "mcp__lgtme__report_design"})
	reply, err := h.ReportDesign(ctx, s.key, bridge.DesignArgs{
		Summary: "A now returns 2.",
		Items: []bridge.DesignItem{
			{Kind: "function", Name: "A", Change: "changed", Path: "./a.go", Line: 3, Signature: "func A() int", Note: "returns 2 instead of 1"},
			{Kind: "function", Name: "A", Change: "removed", Path: "a.go", Line: 3},                 // LEFT by default for removed code
			{Kind: "other", Name: "far away", Change: "changed", Path: "a.go", Line: 50},            // not in the diff
			{Kind: "type", Name: "a", Change: "changed", Path: "a.go"},                              // no line
			{Kind: "interface", Name: "B", Change: "added", Path: "a.go", Line: 2},                  // the line doesn't name it
			{Kind: "type", Name: "(*T).A", Change: "changed", Path: "a.go", Line: 3, Side: "right"}, // the last identifier counts
		},
		Flow: []bridge.DesignStep{
			{Label: "main calls A", Path: "cmd/main.go", Line: 10}, // a file the PR doesn't change
			{Label: "A returns 2", Path: "a.go", Line: 3},
			{Label: "the caller prints it"},
			{Label: "A used to return 1", Path: "a.go", Line: 3, Side: "LEFT"},
			{Label: "outside the hunk", Path: "a.go", Line: 40},
		},
		Concerns: []string{"  A's value is a magic number (a.go:3).  ", ""},
	})
	on(agent.Event{Kind: agent.ToolEnd, ToolID: "d1", Failed: err != nil})
	if err != nil {
		return agent.Result{}, err
	}
	s.d.mu.Lock()
	s.d.replies = append(s.d.replies, reply)
	s.d.mu.Unlock()
	on(agent.Event{Kind: agent.TextDelta, Text: "A small change to A."})
	return agent.Result{}, nil
}

type errAgent string

func (e errAgent) Error() string { return string(e) }

func TestDesignRequestAndReport(t *testing.T) {
	e := newEnv(t, "someone")
	ctx := context.Background()
	dh := &designHarness{app: e.app, release: make(chan struct{})}
	e.app.cfg.Harness = dh // before any session is opened
	if v := e.view(t); v.Design != nil {
		t.Fatalf("a new PR has a design: %+v", v.Design)
	}
	events, cancel, _ := e.app.Subscribe(e.ref)
	defer cancel()
	var seen []Event
	var seenMu sync.Mutex
	go func() {
		for ev := range events {
			seenMu.Lock()
			seen = append(seen, ev)
			seenMu.Unlock()
		}
	}()

	th, err := e.app.RequestDesign(ctx, e.ref, e.head)
	if err != nil {
		t.Fatal(err)
	}
	if th.Kind != "design" || th.Anchor != nil || len(th.Messages) != 2 || th.Messages[0].Text != prompt.DesignQuestion {
		t.Fatalf("thread = %+v", th)
	}
	// Asking again while it runs returns the same thread.
	again, err := e.app.RequestDesign(ctx, e.ref, "")
	if err != nil || again.ID != th.ID {
		t.Fatalf("second request: %+v, %v", again, err)
	}
	if _, err := e.app.RequestDesign(ctx, e.ref, strings.Repeat("c", 40)); err == nil {
		t.Fatal("a request against an old head must be refused")
	}
	close(dh.release)
	waitFor(t, "the design answer", func() bool {
		got, _ := e.app.cfg.Store.Thread(ctx, th.ID)
		return got != nil && len(got.Messages) == 2 && got.Messages[1].Status == "done"
	})

	dh.mu.Lock()
	asked, errs, replies := dh.asked, dh.errs, dh.replies
	dh.mu.Unlock()
	if len(asked) != 1 || !strings.Contains(asked[0], "PR context") || !strings.Contains(asked[0], "mcp__lgtme__report_design") || strings.Contains(asked[0], prompt.DesignQuestion) {
		t.Fatalf("prompt:\n%v", asked)
	}
	if len(errs) != 1 || !strings.Contains(errs[0], `item 1 (A): kind "class-ish" isn't valid; use one of type, function, interface, flow, config, other`) || !strings.Contains(errs[0], "item 2 (B): b.go isn't one of the PR's files") || !strings.Contains(errs[0], "call report_design again") {
		t.Fatalf("errors told to the agent: %q", errs)
	}
	if len(replies) != 1 || !strings.Contains(replies[0], "6 items, 5 flow steps, 1 concern") {
		t.Fatalf("reply to the agent: %q", replies)
	}
	for _, want := range []string{
		"item 3 (far away) at a.go:50: RIGHT line 50 isn't in the diff",
		"item 4 (a) at a.go:0: no line given",
		`item 5 (B) at a.go:2: RIGHT line 2 doesn't contain "B"`,
		"flow step 1 at cmd/main.go:10: the PR doesn't change this file",
		"flow step 5 at a.go:40: RIGHT line 40 isn't in the diff",
		"call report_design again with the corrected line",
	} {
		if !strings.Contains(replies[0], want) {
			t.Errorf("reply to the agent lacks %q:\n%s", want, replies[0])
		}
	}
	for _, unwanted := range []string{"item 1 ", "item 2 ", "item 6 ", "flow step 2 ", "flow step 3 ", "flow step 4 "} {
		if strings.Contains(replies[0], unwanted) {
			t.Errorf("reply lists an anchored entry (%q):\n%s", unwanted, replies[0])
		}
	}

	v := e.view(t)
	d := v.Design
	if d == nil {
		t.Fatal("no design in the view")
	}
	if d.HeadSHA != e.head || d.Outdated || d.ThreadID != th.ID || d.Summary != "A now returns 2." || d.CreatedAt.IsZero() {
		t.Fatalf("design = %+v", d)
	}
	want := []struct {
		kind, change, side string
		line               int
		unanchored         bool
	}{
		{"function", "changed", "RIGHT", 3, false},
		{"function", "removed", "LEFT", 3, false},
		{"other", "changed", "RIGHT", 50, true},
		{"type", "changed", "RIGHT", 0, true},
		{"interface", "added", "RIGHT", 2, true},
		{"type", "changed", "RIGHT", 3, false},
	}
	if len(d.Items) != len(want) {
		t.Fatalf("items = %+v", d.Items)
	}
	for i, w := range want {
		it := d.Items[i]
		if it.Kind != w.kind || it.Change != w.change || it.Path != "a.go" || it.Side != w.side || it.Line != w.line || it.Unanchored != w.unanchored {
			t.Errorf("item %d = %+v, want %+v", i, it, w)
		}
	}
	if d.Items[0].Signature != "func A() int" || d.Items[0].Note != "returns 2 instead of 1" {
		t.Errorf("item 0 = %+v", d.Items[0])
	}
	f := d.Flow
	if len(f) != 5 || !f[0].Unanchored || f[0].Path != "cmd/main.go" || f[1].Unanchored || f[1].Side != "RIGHT" || f[1].Line != 3 ||
		f[2].Path != "" || f[2].Unanchored || f[3].Unanchored || f[3].Side != "LEFT" || !f[4].Unanchored {
		t.Errorf("flow = %+v", f)
	}
	if len(d.Concerns) != 1 || d.Concerns[0] != "A's value is a magic number (a.go:3)." {
		t.Errorf("concerns = %q", d.Concerns)
	}
	seenMu.Lock()
	var upserted *DesignReport
	for _, ev := range seen {
		if ev.Type == "design.upserted" {
			upserted = ev.Data.(*DesignReport)
		}
	}
	seenMu.Unlock()
	if upserted == nil || upserted.ThreadID != th.ID || len(upserted.Items) != 6 {
		t.Fatalf("design.upserted = %+v", upserted)
	}

	// A follow-up in the design thread is an ordinary question.
	if _, err := e.app.Ask(ctx, th.ID, "Why 2?"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "the follow-up", func() bool {
		dh.mu.Lock()
		defer dh.mu.Unlock()
		return len(dh.asked) == 2
	})
	dh.mu.Lock()
	if p := dh.asked[1]; strings.Contains(p, "report_design") || !strings.Contains(p, "Why 2?") {
		t.Errorf("follow-up prompt:\n%s", p)
	}
	dh.mu.Unlock()

	// New commits: the report is kept and shown as outdated.
	e.ghHead.Store(strings.Repeat("b", 40))
	if _, err := e.app.load(ctx, e.ref, true); err != nil {
		t.Fatal(err)
	}
	if d := e.view(t).Design; d == nil || !d.Outdated || d.HeadSHA != e.head {
		t.Fatalf("after new commits: %+v", d)
	}
	// Refreshing starts a new design thread once the old one is done.
	waitFor(t, "follow-up done", func() bool {
		got, _ := e.app.cfg.Store.Thread(ctx, th.ID)
		return len(got.Messages) == 4 && got.Messages[3].Status == "done"
	})
	th2, err := e.app.RequestDesign(ctx, e.ref, strings.Repeat("b", 40))
	if err != nil || th2.ID == th.ID || th2.Kind != "design" {
		t.Fatalf("refresh: %+v, %v", th2, err)
	}
	_ = e.app.Stop(ctx, th2.ID)
}

func TestBuildDesign(t *testing.T) {
	files := []diff.File{
		{Path: "new/name.go", PrevPath: "old/name.go", Status: "renamed", Hunks: []diff.Hunk{{Lines: []diff.Line{
			{Kind: diff.Ctx, Old: 1, New: 1, Text: "package x"},
			{Kind: diff.Add, New: 2, Text: "func F() {}"},
		}}}},
		{Path: "big.json", Status: "modified", TooLarge: true},
	}
	ok := bridge.DesignItem{Kind: "function", Name: "F", Change: "added", Path: "/wt/o/r/1/old/name.go", Line: 2}
	body, unanchored, err := buildDesign(files, bridge.DesignArgs{Summary: " s ", Items: []bridge.DesignItem{ok,
		{Kind: "config", Name: "big", Change: "changed", Path: "big.json", Line: 4}}}, "/wt/o/r/1")
	if err != nil {
		t.Fatal(err)
	}
	if body.Summary != "s" || body.Items[0].Path != "new/name.go" || body.Items[0].Side != "RIGHT" || body.Items[0].Unanchored {
		t.Fatalf("item 0 = %+v (%q)", body.Items[0], body.Summary)
	}
	if !body.Items[1].Unanchored || len(unanchored) != 1 || !strings.Contains(unanchored[0], "item 2 (big) at big.json:4: RIGHT line 4 isn't in the diff") {
		t.Fatalf("item 1 = %+v, unanchored %q", body.Items[1], unanchored)
	}
	if body.Flow == nil || body.Concerns == nil {
		t.Error("flow and concerns must be empty lists, not null")
	}

	many := make([]bridge.DesignItem, maxDesignItems+1)
	for i := range many {
		many[i] = ok
	}
	for name, args := range map[string]bridge.DesignArgs{
		"no summary":    {Items: []bridge.DesignItem{ok}},
		"no items":      {Summary: "s"},
		"too many":      {Summary: "s", Items: many},
		"bad side":      {Summary: "s", Items: []bridge.DesignItem{{Kind: "type", Name: "T", Change: "added", Path: "new/name.go", Line: 2, Side: "UP"}}},
		"no name":       {Summary: "s", Items: []bridge.DesignItem{{Kind: "type", Change: "added", Path: "new/name.go", Line: 2}}},
		"no path":       {Summary: "s", Items: []bridge.DesignItem{{Kind: "type", Name: "T", Change: "added"}}},
		"escaping step": {Summary: "s", Items: []bridge.DesignItem{ok}, Flow: []bridge.DesignStep{{Label: "x", Path: "../etc/passwd"}}},
		"empty step":    {Summary: "s", Items: []bridge.DesignItem{ok}, Flow: []bridge.DesignStep{{Path: "a.go"}}},
		"step side":     {Summary: "s", Items: []bridge.DesignItem{ok}, Flow: []bridge.DesignStep{{Label: "x", Path: "new/name.go", Line: 2, Side: "UP"}}},
		"alias kind":    {Summary: "s", Items: []bridge.DesignItem{{Kind: "method", Name: "F", Change: "added", Path: "new/name.go", Line: 2}}},
		"alias change":  {Summary: "s", Items: []bridge.DesignItem{{Kind: "function", Name: "F", Change: "new", Path: "new/name.go", Line: 2}}},
	} {
		if _, _, err := buildDesign(files, args, "/wt/o/r/1"); err == nil || !strings.Contains(err.Error(), "call report_design again") {
			t.Errorf("%s: err = %v", name, err)
		}
	}
	if _, _, err := buildDesign(files, bridge.DesignArgs{Summary: "s", Items: []bridge.DesignItem{{Kind: "struct", Name: "F", Change: "modified", Path: "new/name.go", Line: 2}}}, ""); err == nil ||
		!strings.Contains(err.Error(), `kind "struct" isn't valid; use one of type, function, interface, flow, config, other`) ||
		!strings.Contains(err.Error(), `change "modified" isn't valid; use one of added, changed, removed`) {
		t.Errorf("invalid kind and change: %v", err)
	}
	// Long text is clipped, not refused.
	long := strings.Repeat("é", 2000)
	body, _, err = buildDesign(files, bridge.DesignArgs{Summary: "s", Items: []bridge.DesignItem{{Kind: "type", Name: "T", Change: "added", Path: "new/name.go", Line: 2, Note: long}}}, "")
	if err != nil || len([]rune(body.Items[0].Note)) != 1000 || !strings.HasSuffix(body.Items[0].Note, "…") {
		t.Fatalf("clipped note: %d runes, %v", len([]rune(body.Items[0].Note)), err)
	}
}

// A line in the diff that doesn't contain the item's name stays where the
// agent put it, marked unanchored. The line must contain one of the name's
// identifiers as a whole word, after a trailing "( … )" qualifier is dropped.
func TestBuildDesignChecksTheLineNamesTheItem(t *testing.T) {
	src := []string{"package fetch", "", "// RetryingClient wraps a client.", "type RetryingClient struct {", "\thttp *http.Client", "}", "",
		"// Do sends req.", "func (c *RetryingClient) Do(req *http.Request) error {", "\treturn nil", "}",
		"type Client struct {", "\tHTTP *RetryingClient", "}", "func main() {", "}"}
	h := diff.Hunk{}
	for i, l := range src {
		h.Lines = append(h.Lines, diff.Line{Kind: diff.Add, New: i + 1, Text: l})
	}
	files := []diff.File{{Path: "retry.go", Status: "added", Hunks: []diff.Hunk{h}}}
	cases := []struct {
		name       string
		line       int
		unanchored bool
	}{
		{"RetryingClient", 4, false},
		{"RetryingClient", 5, true},                 // one off: not moved
		{"(*RetryingClient).Do", 9, false},          // the last identifier, Do
		{"(*RetryingClient).Do", 4, false},          // another identifier of the name, RetryingClient
		{"Retrying", 4, true},                       // only part of a word
		{"main (cmd/sync)", 15, false},              // the qualifier is dropped: main
		{"main (cmd/sync)", 14, true},               // ... so "sync" or "cmd" elsewhere doesn't count
		{"Do (retry.go)", 9, false},                 // Do, not "go"
		{"Client.HTTP type change", 13, false},      // HTTP
		{"Client.HTTP type change", 12, false},      // Client
		{"(retry.go)", 9, true},                     // only a qualifier: its words are looked for
		{"http.DefaultClient.Do in sync", 9, false}, // Do
		{"Missing", 10, true},
	}
	var items []bridge.DesignItem
	for _, c := range cases {
		items = append(items, bridge.DesignItem{Kind: "type", Name: c.name, Change: "added", Path: "retry.go", Line: c.line})
	}
	body, unanchored, err := buildDesign(files, bridge.DesignArgs{Summary: "s", Items: items}, "")
	if err != nil {
		t.Fatal(err)
	}
	n := 0
	for i, c := range cases {
		it := body.Items[i]
		if it.Line != c.line || it.Unanchored != c.unanchored {
			t.Errorf("%q at line %d: line %d, unanchored %v; want unanchored %v", c.name, c.line, it.Line, it.Unanchored, c.unanchored)
		}
		if c.unanchored {
			n++
		}
	}
	if len(unanchored) != n || !strings.Contains(unanchored[0], `item 2 (RetryingClient) at retry.go:5: RIGHT line 5 doesn't contain "RetryingClient"`) ||
		!strings.Contains(strings.Join(unanchored, "\n"), `item 7 (main (cmd/sync)) at retry.go:14: RIGHT line 14 doesn't contain "main"`) {
		t.Fatalf("unanchored = %q", unanchored)
	}
}
