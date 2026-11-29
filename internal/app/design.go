package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/akshaysangma/lgtme/internal/bridge"
	"github.com/akshaysangma/lgtme/internal/diff"
	"github.com/akshaysangma/lgtme/internal/github"
	"github.com/akshaysangma/lgtme/internal/prompt"
	"github.com/akshaysangma/lgtme/internal/store"
)

// The design view: the agent's overview of a PR's program design (new and
// changed types, signatures, the call flow it touches), reported through the
// report_design tool and shown above the diff.

// DesignItem is one declaration in the overview.
type DesignItem struct {
	Kind      string       `json:"kind"`   // type | function | interface | flow | config | other
	Name      string       `json:"name"`   // as written in the code
	Change    string       `json:"change"` // added | changed | removed
	Signature string       `json:"signature,omitempty"`
	Note      string       `json:"note,omitempty"`
	Anchor    store.Anchor `json:"anchor"` // the declaration's line; file-level if no line was given
	// Unanchored: the line isn't in the PR's diff, so the item links to its file.
	Unanchored bool `json:"unanchored,omitempty"`
}

// DesignStep is one step of the call flow.
type DesignStep struct {
	Label  string        `json:"label"`
	Anchor *store.Anchor `json:"anchor,omitempty"` // nil when no place was given
	// Unanchored: the place isn't in the PR's diff (it may be in a file the PR
	// doesn't change).
	Unanchored bool `json:"unanchored,omitempty"`
}

// designBody is what gets stored; the rest of DesignReport comes from the row.
type designBody struct {
	Summary  string       `json:"summary"`
	Items    []DesignItem `json:"items"`
	Flow     []DesignStep `json:"flow"`
	Concerns []string     `json:"concerns"`
}

// DesignReport is a PR's design overview as the UI gets it (PRView.design and
// the design.upserted event).
type DesignReport struct {
	HeadSHA   string       `json:"headSha"`            // the head it describes
	ThreadID  int64        `json:"threadId,omitempty"` // the thread it was reported in
	CreatedAt time.Time    `json:"createdAt"`
	Summary   string       `json:"summary"`
	Items     []DesignItem `json:"items"`
	Flow      []DesignStep `json:"flow"`
	Concerns  []string     `json:"concerns"`
	Outdated  bool         `json:"outdated"` // the PR has a newer head
}

const (
	maxDesignItems    = 100
	maxDesignSteps    = 40
	maxDesignConcerns = 12
	maxDesignProblems = 10
)

var (
	designKinds = map[string]string{
		"type": "type", "struct": "type", "class": "type", "enum": "type",
		"function": "function", "func": "function", "method": "function",
		"interface": "interface", "trait": "interface", "protocol": "interface",
		"flow": "flow", "config": "config", "schema": "config", "other": "other",
	}
	designChanges = map[string]string{
		"added": "added", "new": "added",
		"changed": "changed", "modified": "changed",
		"removed": "removed", "deleted": "removed",
	}
)

// RequestDesign asks the PR's agent for a design overview in a new thread
// (kind "design"), so the user can ask follow-ups there. If a request is
// still running, its thread is returned instead of starting another.
func (a *App) RequestDesign(ctx context.Context, ref github.PRRef, seenHead string) (*store.Thread, error) {
	ps, err := a.loaded(ctx, ref, seenHead)
	if err != nil {
		return nil, err
	}
	threads, err := a.cfg.Store.Threads(ctx, ps.key)
	if err != nil {
		return nil, err
	}
	for i := len(threads) - 1; i >= 0; i-- {
		if threads[i].Kind != "design" {
			continue
		}
		if designRunning(&threads[i]) {
			return &threads[i], nil
		}
		break
	}
	t, err := a.cfg.Store.CreateThread(ctx, ps.key, "design", nil)
	if err != nil {
		return nil, err
	}
	ps.hub.publish("thread.upserted", t)
	if _, err := a.askWith(ctx, ps, t, prompt.DesignQuestion, prompt.DesignRequest()); err != nil {
		return nil, err
	}
	return a.cfg.Store.Thread(ctx, t.ID)
}

// designRunning reports whether a design thread's request (its first
// answer) is still queued or being answered.
func designRunning(t *store.Thread) bool {
	for _, m := range t.Messages {
		if m.Role == "agent" {
			return m.Status == "queued" || m.Status == "streaming"
		}
	}
	return false
}

// design returns the PR's latest design overview, or nil.
func (a *App) design(ctx context.Context, ps *prState) (*DesignReport, error) {
	ps.mu.Lock()
	head := ""
	if ps.meta != nil {
		head = ps.meta.HeadSHA
	}
	ps.mu.Unlock()
	rec, err := a.cfg.Store.DesignReport(ctx, ps.key, head)
	if errors.Is(err, store.ErrNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var body designBody
	if err := json.Unmarshal([]byte(rec.JSON), &body); err != nil {
		return nil, err
	}
	return designReport(rec, body, head), nil
}

func designReport(rec *store.DesignReport, b designBody, head string) *DesignReport {
	return &DesignReport{HeadSHA: rec.HeadSHA, ThreadID: rec.ThreadID, CreatedAt: rec.CreatedAt,
		Summary: b.Summary, Items: b.Items, Flow: b.Flow, Concerns: b.Concerns, Outdated: head != "" && rec.HeadSHA != head}
}

func (h bridgeHandler) ReportDesign(ctx context.Context, session string, args bridge.DesignArgs) (string, error) {
	a := h.a
	ps, err := a.byKey(session)
	if err != nil {
		return "", err
	}
	ps.mu.Lock()
	files, head, wt := ps.files, ps.meta.HeadSHA, ""
	if ps.checkout != nil {
		wt = ps.checkout.Dir
	}
	var threadID int64
	if ps.current != nil {
		threadID = ps.current.threadID
	}
	ps.mu.Unlock()

	body, notes, err := buildDesign(files, args, wt)
	if err != nil {
		return "", err
	}
	b, err := json.Marshal(body)
	if err != nil {
		return "", err
	}
	rec, err := a.cfg.Store.PutDesignReport(ctx, store.DesignReport{PRKey: ps.key, HeadSHA: head, ThreadID: threadID, JSON: string(b)})
	if err != nil {
		return "", err
	}
	ps.hub.publish("design.upserted", designReport(rec, body, head))

	var out strings.Builder
	fmt.Fprintf(&out, "Recorded the design overview: %s, %s, %s. The user reads it in LGTMe's Design panel; reply in a sentence or two rather than repeating it.",
		plural(len(body.Items), "item"), plural(len(body.Flow), "flow step"), plural(len(body.Concerns), "concern"))
	if len(notes.moved) > 0 {
		fmt.Fprintf(&out, "\nMoved to the line that names them: %s. Take line numbers from pr_file or Read, which number every line.", strings.Join(notes.moved, "; "))
	}
	if len(notes.loose) > 0 {
		fmt.Fprintf(&out, "\nThese items aren't anchored to lines in the PR's diff, so they link to their file: %s. If they should point at changed lines, call report_design again with corrected lines (see pr_diff).", strings.Join(notes.loose, "; "))
	}
	return out.String(), nil
}

func plural(n int, what string) string {
	if n == 1 {
		return "1 " + what
	}
	return fmt.Sprintf("%d %ss", n, what)
}

// designNotes tells the agent what LGTMe adjusted in its overview.
type designNotes struct {
	moved []string // items moved to the nearby line that names them
	loose []string // items whose line isn't in the diff
}

// snapDistance is how far (in lines) an item may be moved to the line that
// names it: agents counting lines in a diff are often off by one or two.
const snapDistance = 5

var (
	identRE     = regexp.MustCompile(`[\pL_][\pL\pN_]*`)
	qualifierRE = regexp.MustCompile(`\s+\([^()]*\)\s*$`)
)

// snap returns the line of f nearest to line (within snapDistance, on the
// same side, in the diff) whose text names the item, preferring code over
// comments, or line itself if it already names it or no nearby line does.
// Only names written as code (no spaces, e.g. (*Client).Do) are looked for;
// a description such as "the retry loop" is left where the agent put it.
func snap(f *diff.File, side diff.Side, line int, name string) int {
	name = qualifierRE.ReplaceAllString(name, "") // "main (cmd/sync)" names main
	ids := identRE.FindAllString(name, -1)
	if f == nil || len(ids) == 0 || strings.ContainsAny(name, " \t") {
		return line
	}
	word := regexp.MustCompile(`(^|[^\pL\pN_])` + regexp.QuoteMeta(ids[len(ids)-1]) + `($|[^\pL\pN_])`)
	names := func(n int, code bool) bool {
		t, ok := f.LineText(side, n)
		if !ok || !word.MatchString(t) {
			return false
		}
		t = strings.TrimSpace(t)
		comment := strings.HasPrefix(t, "//") || strings.HasPrefix(t, "#") || strings.HasPrefix(t, "/*") || strings.HasPrefix(t, "*") || strings.HasPrefix(t, "--")
		return !code || !comment
	}
	for _, code := range []bool{true, false} {
		if names(line, code) {
			return line
		}
		for d := 1; d <= snapDistance; d++ {
			for _, n := range []int{line - d, line + d} {
				if n > 0 && names(n, code) {
					return n
				}
			}
		}
	}
	return line
}

// buildDesign checks the agent's overview against the PR's files. Problems
// the agent must fix (unknown kinds, files the PR doesn't change) are
// returned together as one error, so it can correct them in one go. Lines
// outside the diff are kept but marked unanchored, and a line next to the
// one naming the item is moved there; notes lists both for the agent.
func buildDesign(files []diff.File, args bridge.DesignArgs, worktree string) (designBody, designNotes, error) {
	var problems []string
	var notes designNotes
	bad := func(format string, a ...any) { problems = append(problems, fmt.Sprintf(format, a...)) }
	byPath := map[string]string{} // path or previous path → path
	fileOf := map[string]*diff.File{}
	for i, f := range files {
		fileOf[f.Path] = &files[i]
		byPath[f.Path] = f.Path
		if f.PrevPath != "" {
			if _, ok := byPath[f.PrevPath]; !ok {
				byPath[f.PrevPath] = f.Path
			}
		}
	}

	body := designBody{Summary: clip(args.Summary, 4000), Items: []DesignItem{}, Flow: []DesignStep{}, Concerns: []string{}}
	if body.Summary == "" {
		bad("summary is empty: describe the shape of the change in two to four sentences")
	}
	switch {
	case len(args.Items) == 0:
		bad("items is empty: list the new, changed and removed types, interfaces and functions")
	case len(args.Items) > maxDesignItems:
		bad("too many items (%d); keep the %d that matter most to the design", len(args.Items), maxDesignItems)
		args.Items = args.Items[:maxDesignItems]
	}
	for i, it := range args.Items {
		name := clip(it.Name, 200)
		label := fmt.Sprintf("item %d", i+1)
		if name != "" {
			label += " (" + name + ")"
		}
		kind, ok := designKinds[strings.ToLower(strings.TrimSpace(it.Kind))]
		if !ok {
			bad("%s: kind %q must be type, function, interface, flow, config or other", label, it.Kind)
		}
		change, ok := designChanges[strings.ToLower(strings.TrimSpace(it.Change))]
		if !ok {
			bad("%s: change %q must be added, changed or removed", label, it.Change)
		}
		if name == "" {
			bad("%s: name is empty", label)
		}
		path, ok := byPath[repoPath(it.Path, worktree)]
		if !ok {
			if strings.TrimSpace(it.Path) == "" {
				bad("%s: path is empty", label)
			} else {
				bad("%s: %s isn't one of the PR's files; items must be declarations in files the PR changes (put other code in flow)", label, it.Path)
			}
		}
		side := diff.Side(strings.ToUpper(strings.TrimSpace(it.Side)))
		switch {
		case side == "" && change == "removed":
			side = diff.Left
		case side == "":
			side = diff.Right
		case side != diff.Left && side != diff.Right:
			bad("%s: side %q must be RIGHT or LEFT", label, it.Side)
		}
		if it.Line < 0 {
			bad("%s: line %d isn't a line number", label, it.Line)
		}
		item := DesignItem{Kind: kind, Name: name, Change: change, Signature: clip(it.Signature, 600), Note: clip(it.Note, 1000)}
		switch {
		case it.Line <= 0:
			item.Anchor = store.Anchor{Path: path, FileLevel: true}
			item.Unanchored = true
		default:
			item.Anchor = store.Anchor{Path: path, Side: string(side), Line: it.Line}
			item.Unanchored = ok && diff.Validate(files, toDiffAnchor(item.Anchor), "") != nil
			if ok && !item.Unanchored {
				if n := snap(fileOf[path], side, it.Line, name); n != it.Line {
					item.Anchor.Line = n
					notes.moved = append(notes.moved, fmt.Sprintf("%s (%s:%d → %d)", name, path, it.Line, n))
				}
			}
		}
		if ok && item.Unanchored {
			where := path
			if it.Line > 0 {
				where = fmt.Sprintf("%s:%d %s", path, it.Line, side)
			}
			notes.loose = append(notes.loose, fmt.Sprintf("%s (%s)", name, where))
		}
		body.Items = append(body.Items, item)
	}

	if len(args.Flow) > maxDesignSteps {
		bad("the flow has %d steps; keep it to %d", len(args.Flow), maxDesignSteps)
		args.Flow = args.Flow[:maxDesignSteps]
	}
	for i, st := range args.Flow {
		step := DesignStep{Label: clip(st.Label, 300)}
		if step.Label == "" {
			bad("flow step %d: label is empty", i+1)
		}
		if st.Line < 0 {
			bad("flow step %d: line %d isn't a line number", i+1, st.Line)
		}
		if raw := strings.TrimSpace(st.Path); raw != "" {
			p := repoPath(raw, worktree)
			if !filepath.IsLocal(p) {
				bad("flow step %d: path %q must be relative to the repository root", i+1, st.Path)
			}
			if mapped, ok := byPath[p]; ok {
				p = mapped
			}
			an := store.Anchor{Path: p, Side: string(diff.Right), Line: max(st.Line, 0)}
			if an.Line == 0 {
				an.Side, an.FileLevel = "", true
			}
			step.Anchor = &an
			step.Unanchored = an.FileLevel || diff.Validate(files, toDiffAnchor(an), "") != nil
		}
		body.Flow = append(body.Flow, step)
	}

	for _, c := range args.Concerns {
		if c = clip(c, 1000); c != "" {
			body.Concerns = append(body.Concerns, c)
		}
	}
	if len(body.Concerns) > maxDesignConcerns {
		bad("%d concerns; keep the %d most important", len(body.Concerns), maxDesignConcerns)
	}

	if len(problems) > 0 {
		more := ""
		if len(problems) > maxDesignProblems {
			more = fmt.Sprintf("\n- … and %d more", len(problems)-maxDesignProblems)
			problems = problems[:maxDesignProblems]
		}
		return designBody{}, designNotes{}, fmt.Errorf("the design overview wasn't recorded. Fix these and call report_design again:\n- %s%s", strings.Join(problems, "\n- "), more)
	}
	return body, notes, nil
}

// repoPath turns what the agent sent into a repository-relative path: no
// "./", and absolute paths inside the PR checkout made relative.
func repoPath(p, worktree string) string {
	p = strings.TrimSpace(p)
	if worktree != "" {
		if rel, ok := strings.CutPrefix(p, strings.TrimSuffix(worktree, "/")+"/"); ok {
			p = rel
		}
	}
	if p == "" {
		return ""
	}
	return filepath.ToSlash(filepath.Clean(p))
}

// clip trims s and cuts it to at most n runes.
func clip(s string, n int) string {
	s = strings.TrimSpace(s)
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	r := []rune(s)
	return strings.TrimSpace(string(r[:n-1])) + "…"
}
