package app

import (
	"context"
	"slices"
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
			{Kind: "func", Name: "A (old)", Change: "removed", Path: "a.go", Line: 3},                     // LEFT by default for removed code
			{Kind: "other", Name: "far away", Change: "changed", Path: "a.go", Line: 50},                  // not in the diff
			{Kind: "type", Name: "the package", Change: "changed", Path: "a.go"},                          // no line: the file
			{Kind: "interface", Name: "wrong side", Change: "added", Path: "a.go", Line: 3, Side: "LEFT"}, // old line 3 is a deletion: fine
		},
		Flow: []bridge.DesignStep{
			{Label: "main calls A", Path: "cmd/main.go", Line: 10}, // a file the PR doesn't change
			{Label: "A returns 2", Path: "a.go", Line: 3},
			{Label: "the caller prints it"},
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
	if len(errs) != 1 || !strings.Contains(errs[0], `item 1 (A): kind "class-ish"`) || !strings.Contains(errs[0], "item 2 (B): b.go isn't one of the PR's files") || !strings.Contains(errs[0], "call report_design again") {
		t.Fatalf("errors told to the agent: %q", errs)
	}
	if len(replies) != 1 || !strings.Contains(replies[0], "5 items, 3 flow steps, 1 concern") || !strings.Contains(replies[0], "far away (a.go:50 RIGHT)") || !strings.Contains(replies[0], "the package (a.go)") {
		t.Fatalf("reply to the agent: %q", replies)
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
		fileLevel, loose   bool
	}{
		{"function", "changed", "RIGHT", 3, false, false},
		{"function", "removed", "LEFT", 3, false, false},
		{"other", "changed", "RIGHT", 50, false, true},
		{"type", "changed", "", 0, true, true},
		{"interface", "added", "LEFT", 3, false, false},
	}
	if len(d.Items) != len(want) {
		t.Fatalf("items = %+v", d.Items)
	}
	for i, w := range want {
		it := d.Items[i]
		if it.Kind != w.kind || it.Change != w.change || it.Anchor.Path != "a.go" || it.Anchor.Side != w.side || it.Anchor.Line != w.line || it.Anchor.FileLevel != w.fileLevel || it.Unanchored != w.loose {
			t.Errorf("item %d = %+v, want %+v", i, it, w)
		}
	}
	if d.Items[0].Signature != "func A() int" || d.Items[0].Note != "returns 2 instead of 1" {
		t.Errorf("item 0 = %+v", d.Items[0])
	}
	if len(d.Flow) != 3 || !d.Flow[0].Unanchored || d.Flow[0].Anchor.Path != "cmd/main.go" || d.Flow[1].Unanchored || d.Flow[1].Anchor.Line != 3 || d.Flow[2].Anchor != nil {
		t.Errorf("flow = %+v", d.Flow)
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
	if upserted == nil || upserted.ThreadID != th.ID || len(upserted.Items) != 5 {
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
	ok := bridge.DesignItem{Kind: "Method", Name: "F", Change: "New", Path: "/wt/o/r/1/old/name.go", Line: 2}
	body, notes, err := buildDesign(files, bridge.DesignArgs{Summary: " s ", Items: []bridge.DesignItem{ok,
		{Kind: "config", Name: "big", Change: "modified", Path: "big.json", Line: 4}}}, "/wt/o/r/1")
	if err != nil {
		t.Fatal(err)
	}
	if body.Summary != "s" || body.Items[0].Kind != "function" || body.Items[0].Change != "added" || body.Items[0].Anchor.Path != "new/name.go" || body.Items[0].Unanchored {
		t.Fatalf("item 0 = %+v (%q)", body.Items[0], body.Summary)
	}
	if !body.Items[1].Unanchored || len(notes.loose) != 1 || len(notes.moved) != 0 || body.Items[1].Change != "changed" {
		t.Fatalf("item 1 = %+v, notes %+v", body.Items[1], notes)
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
	} {
		if _, _, err := buildDesign(files, args, "/wt/o/r/1"); err == nil || !strings.Contains(err.Error(), "call report_design again") {
			t.Errorf("%s: err = %v", name, err)
		}
	}
	// Long text is clipped, not refused.
	long := strings.Repeat("é", 2000)
	body, _, err = buildDesign(files, bridge.DesignArgs{Summary: "s", Items: []bridge.DesignItem{{Kind: "type", Name: "T", Change: "added", Path: "new/name.go", Line: 2, Note: long}}}, "")
	if err != nil || len([]rune(body.Items[0].Note)) != 1000 || !strings.HasSuffix(body.Items[0].Note, "…") {
		t.Fatalf("clipped note: %d runes, %v", len([]rune(body.Items[0].Note)), err)
	}
}

// Agents counting diff lines are often off by a line or two: an item is moved
// to the nearby line that names it, preferring code over comments.
func TestBuildDesignSnapsToTheNamingLine(t *testing.T) {
	src := []string{"package fetch", "", "// RetryingClient wraps a client.", "type RetryingClient struct {", "\thttp *http.Client", "}", "",
		"// Do sends req.", "func (c *RetryingClient) Do(req *http.Request) error {", "\treturn nil", "}"}
	h := diff.Hunk{}
	for i, l := range src {
		h.Lines = append(h.Lines, diff.Line{Kind: diff.Add, New: i + 1, Text: l})
	}
	files := []diff.File{{Path: "retry.go", Status: "added", Hunks: []diff.Hunk{h}}}
	item := func(name string, line int) bridge.DesignItem {
		return bridge.DesignItem{Kind: "type", Name: name, Change: "added", Path: "retry.go", Line: line}
	}
	body, notes, err := buildDesign(files, bridge.DesignArgs{Summary: "s", Items: []bridge.DesignItem{
		item("RetryingClient", 5),       // one below: back to 4, not the comment at 3
		item("RetryingClient", 2),       // the code line (4) wins over the nearer comment (3)
		item("(*RetryingClient).Do", 8), // the comment names Do too, but the code line is preferred
		item("RetryingClient", 4),       // already right
		item("the retry loop", 10),      // a description: left alone
		item("Missing", 6),              // nothing nearby names it: left alone
		item("Do (retry.go)", 10),       // a trailing qualifier is ignored
	}}, "")
	if err != nil {
		t.Fatal(err)
	}
	var got []int
	for _, it := range body.Items {
		got = append(got, it.Anchor.Line)
	}
	if want := []int{4, 4, 9, 4, 10, 6, 9}; !slices.Equal(got, want) {
		t.Fatalf("lines = %v, want %v", got, want)
	}
	if len(notes.moved) != 4 || !strings.Contains(notes.moved[0], "RetryingClient (retry.go:5 → 4)") {
		t.Fatalf("moved = %q", notes.moved)
	}
}
