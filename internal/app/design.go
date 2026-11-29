package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"regexp"
	"slices"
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

// DesignItem is a declaration as the agent reported it (path, side and text
// normalised), and whether LGTMe could anchor it to its line.
type DesignItem struct {
	bridge.DesignItem
	// Unanchored: the line isn't in the diff or doesn't contain the name, so
	// the item links to its file instead.
	Unanchored bool `json:"unanchored,omitempty"`
}

// DesignStep is a step of the call flow, anchored by the same rule as items.
type DesignStep struct {
	bridge.DesignStep
	// Unanchored: no line, a line outside the diff, or a file the PR doesn't
	// change (then shown as plain text).
	Unanchored bool `json:"unanchored,omitempty"`
}

// DesignBody is the overview itself, as stored.
type DesignBody struct {
	Summary  string       `json:"summary"`
	Items    []DesignItem `json:"items"`
	Flow     []DesignStep `json:"flow"`
	Concerns []string     `json:"concerns"`
}

// DesignReport is a PR's design overview as the UI gets it (PRView.design and
// the design.upserted event).
type DesignReport struct {
	HeadSHA   string    `json:"headSha"`            // the head it describes
	ThreadID  int64     `json:"threadId,omitempty"` // the thread it was reported in
	CreatedAt time.Time `json:"createdAt"`
	DesignBody
	Outdated bool `json:"outdated"` // the PR has a newer head
}

const (
	maxDesignItems    = 100
	maxDesignSteps    = 40
	maxDesignConcerns = 12
	maxDesignProblems = 10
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
	var body DesignBody
	if err := json.Unmarshal([]byte(rec.JSON), &body); err != nil {
		return nil, err
	}
	return designReport(rec, body, head), nil
}

func designReport(rec *store.DesignReport, b DesignBody, head string) *DesignReport {
	return &DesignReport{HeadSHA: rec.HeadSHA, ThreadID: rec.ThreadID, CreatedAt: rec.CreatedAt, DesignBody: b, Outdated: head != "" && rec.HeadSHA != head}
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

	body, unanchored, err := buildDesign(files, args, wt)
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
	if len(unanchored) > 0 {
		fmt.Fprintf(&out, "\nNot anchored to their line, so they link to their file instead:\n- %s\n"+
			"If an item should point at its declaration, call report_design again with the corrected line (take line numbers from pr_file or Read) and its name as written on that line. "+
			"Flow steps in files the PR doesn't change are fine as they are.", strings.Join(unanchored, "\n- "))
	}
	return out.String(), nil
}

func plural(n int, what string) string {
	if n == 1 {
		return "1 " + what
	}
	return fmt.Sprintf("%d %ss", n, what)
}

var (
	identRE     = regexp.MustCompile(`[\pL_][\pL\pN_]*`)
	qualifierRE = regexp.MustCompile(`\s*\([^()]*\)\s*$`)
)

// nameIdents are the identifiers of an item's name that its line may
// contain, the last one first: "(*RetryingClient).Do" → Do, RetryingClient.
// A trailing qualifier is dropped first, so "main (cmd/sync)" → main and
// "Do (retry.go)" → Do; a name that is only a qualifier is kept as it is.
func nameIdents(name string) []string {
	if n := qualifierRE.ReplaceAllString(name, ""); identRE.MatchString(n) {
		name = n
	}
	ids := identRE.FindAllString(name, -1)
	slices.Reverse(ids)
	return ids
}

// hasWord reports whether text contains word as a whole word.
func hasWord(text, word string) bool {
	return regexp.MustCompile(`(^|[^\pL\pN_])` + regexp.QuoteMeta(word) + `($|[^\pL\pN_])`).MatchString(text)
}

// designCheck checks an overview against the PR's files.
type designCheck struct {
	files    []diff.File
	byPath   map[string]*diff.File // path, or previous path of a renamed file → file
	worktree string
}

func newDesignCheck(files []diff.File, worktree string) *designCheck {
	c := &designCheck{files: files, byPath: map[string]*diff.File{}, worktree: worktree}
	for i := range files {
		c.byPath[files[i].Path] = &files[i]
	}
	for i := range files {
		if p := files[i].PrevPath; p != "" && c.byPath[p] == nil {
			c.byPath[p] = &files[i]
		}
	}
	return c
}

// anchor is the one rule for items and flow steps. It normalises a place
// (path, side, line) and checks it against the diff. problem is a mistake
// the agent must fix (the overview is refused); why says why a valid place
// isn't anchored to its line ("" if it is). inPR is false for a file the PR
// doesn't change. name, when set, must appear on the line: any of its
// identifiers (nameIdents) as a whole word.
func (c *designCheck) anchor(rawPath, rawSide string, line int, defSide diff.Side, name string) (path string, side diff.Side, inPR bool, why, problem string) {
	path = repoPath(rawPath, c.worktree)
	switch {
	case path == "":
		return "", "", false, "", "path is empty"
	case !filepath.IsLocal(path):
		return "", "", false, "", fmt.Sprintf("path %q must be relative to the repository root", rawPath)
	}
	side = diff.Side(strings.ToUpper(strings.TrimSpace(rawSide)))
	if side == "" {
		side = defSide
	}
	if side != diff.Left && side != diff.Right {
		return "", "", false, "", fmt.Sprintf("side %q must be RIGHT or LEFT", rawSide)
	}
	if line < 0 {
		return "", "", false, "", fmt.Sprintf("line %d isn't a line number", line)
	}
	f := c.byPath[path]
	if f == nil {
		return path, side, false, "the PR doesn't change this file", ""
	}
	path = f.Path
	if line == 0 {
		return path, side, true, "no line given", ""
	}
	if diff.Validate(c.files, diff.Anchor{Path: path, Side: side, Line: line}, "") != nil {
		return path, side, true, fmt.Sprintf("%s line %d isn't in the diff", side, line), ""
	}
	if name != "" {
		ids := nameIdents(name)
		if len(ids) == 0 {
			return path, side, true, "the name has no identifier to look for on the line", ""
		}
		text, _ := f.LineText(side, line)
		if !slices.ContainsFunc(ids, func(id string) bool { return hasWord(text, id) }) {
			return path, side, true, fmt.Sprintf("%s line %d doesn't contain %q", side, line, strings.Join(ids, `" or "`)), ""
		}
	}
	return path, side, true, "", ""
}

// buildDesign checks the agent's overview against the PR's files. Mistakes
// the agent must fix (invalid kinds, files the PR doesn't change) are
// returned together as one error, so it can correct them in one go. Items
// and steps whose line can't be anchored are kept but marked unanchored;
// the second result says which and why, for the agent.
func buildDesign(files []diff.File, args bridge.DesignArgs, worktree string) (DesignBody, []string, error) {
	var problems, unanchored []string
	bad := func(format string, a ...any) { problems = append(problems, fmt.Sprintf(format, a...)) }
	c := newDesignCheck(files, worktree)

	body := DesignBody{Summary: clip(args.Summary, 4000), Items: []DesignItem{}, Flow: []DesignStep{}, Concerns: []string{}}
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
		it.Name, it.Signature, it.Note = clip(it.Name, 200), clip(it.Signature, 600), clip(it.Note, 1000)
		it.Kind, it.Change = strings.TrimSpace(it.Kind), strings.TrimSpace(it.Change)
		label := fmt.Sprintf("item %d", i+1)
		if it.Name != "" {
			label += " (" + it.Name + ")"
		}
		if !slices.Contains(bridge.DesignKinds, it.Kind) {
			bad("%s: kind %q isn't valid; use one of %s", label, it.Kind, strings.Join(bridge.DesignKinds, ", "))
		}
		if !slices.Contains(bridge.DesignChanges, it.Change) {
			bad("%s: change %q isn't valid; use one of %s", label, it.Change, strings.Join(bridge.DesignChanges, ", "))
		}
		if it.Name == "" {
			bad("%s: name is empty", label)
		}
		def := diff.Right
		if it.Change == "removed" {
			def = diff.Left
		}
		path, side, inPR, why, problem := c.anchor(it.Path, it.Side, it.Line, def, it.Name)
		switch {
		case problem != "":
			bad("%s: %s", label, problem)
		case !inPR:
			bad("%s: %s isn't one of the PR's files; items must be declarations in files the PR changes (put other code in flow)", label, it.Path)
		}
		it.Path, it.Side = path, string(side)
		if why != "" && inPR {
			unanchored = append(unanchored, fmt.Sprintf("%s at %s:%d: %s", label, path, it.Line, why))
		}
		body.Items = append(body.Items, DesignItem{DesignItem: it, Unanchored: why != ""})
	}

	if len(args.Flow) > maxDesignSteps {
		bad("the flow has %d steps; keep it to %d", len(args.Flow), maxDesignSteps)
		args.Flow = args.Flow[:maxDesignSteps]
	}
	for i, st := range args.Flow {
		st.Label = clip(st.Label, 300)
		label := fmt.Sprintf("flow step %d", i+1)
		if st.Label == "" {
			bad("%s: label is empty", label)
		}
		step := DesignStep{DesignStep: st}
		if strings.TrimSpace(st.Path) != "" || st.Line != 0 {
			path, side, _, why, problem := c.anchor(st.Path, st.Side, st.Line, diff.Right, "")
			if problem != "" {
				bad("%s: %s", label, problem)
			}
			step.Path, step.Side, step.Unanchored = path, string(side), why != ""
			if why != "" {
				unanchored = append(unanchored, fmt.Sprintf("%s at %s:%d: %s", label, path, st.Line, why))
			}
		}
		body.Flow = append(body.Flow, step)
	}

	for _, s := range args.Concerns {
		if s = clip(s, 1000); s != "" {
			body.Concerns = append(body.Concerns, s)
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
		return DesignBody{}, nil, fmt.Errorf("the design overview wasn't recorded. Fix these and call report_design again:\n- %s%s", strings.Join(problems, "\n- "), more)
	}
	return body, unanchored, nil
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
