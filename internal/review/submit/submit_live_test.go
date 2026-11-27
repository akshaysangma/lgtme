//go:build live

// The live test posts a real COMMENT review to the sandbox PR
// akshaysangma/lgtme-sandbox#1 (the viewer's own PR, so COMMENT only).
// Run with: go test -tags live -run TestLiveSubmit -v ./internal/review/submit/
package submit

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/akshaysangma/lgtme/internal/diff"
	"github.com/akshaysangma/lgtme/internal/github"
)

func TestLiveSubmit(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	tok, _, err := github.ResolveToken(ctx)
	if err != nil {
		t.Skip(err)
	}
	gh := github.New(tok)
	ref := github.PRRef{Owner: "akshaysangma", Repo: "lgtme-sandbox", Number: 1}

	pr, err := gh.GetPR(ctx, ref)
	if err != nil {
		t.Fatal(err)
	}
	if pr.NodeID == "" || pr.HeadSHA == "" {
		t.Fatalf("PR without node id or head: %+v", pr)
	}
	files, err := gh.PRFiles(ctx, ref)
	if err != nil {
		t.Fatal(err)
	}

	const path = "internal/fetch/retry.go"
	good := diff.Anchor{Path: path, Side: diff.Right, Line: 9}
	bad := diff.Anchor{Path: path, Side: diff.Right, Line: 200} // past the end of the file
	var f *diff.File
	for i := range files {
		if files[i].Path == path {
			f = &files[i]
		}
	}
	if f == nil {
		t.Fatalf("%s not among the PR's files", path)
	}
	text, _ := f.LineText(good.Side, good.Line)
	if err := diff.Validate(files, good, text); err != nil {
		t.Fatalf("the good anchor doesn't validate: %v", err)
	}
	var ae *diff.AnchorError
	if err := diff.Validate(files, bad, ""); !errors.As(err, &ae) {
		t.Fatalf("the bad anchor validates locally: %v", err)
	}

	run := time.Now().UTC().Format("20060102T150405")
	base := time.Now().Unix() * 10
	req := Request{
		PR:       ref,
		PRNodeID: pr.NodeID,
		Event:    "COMMENT",
		Body:     "LGTMe live test " + run + ": review submission.",
		Drafts: []Draft{
			{ID: base + 1, Anchor: good, Body: "LGTMe live test " + run + ": single-line comment.", CommitSHA: pr.HeadSHA},
			{ID: base + 2, Anchor: bad, Body: "LGTMe live test " + run + ": this anchor is past the end of the file.", CommitSHA: pr.HeadSHA},
		},
		ExpectedHead: pr.HeadSHA,
		OwnPR:        true,
	}
	j := &journal{}
	res, err := Submit(ctx, gh, req, j)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("review URL: %s", res.URL)
	t.Logf("result: %+v", res)

	if !strings.HasPrefix(res.URL, "https://github.com/akshaysangma/lgtme-sandbox/pull/1#pullrequestreview-") {
		t.Errorf("URL %q", res.URL)
	}
	if res.State != "COMMENTED" || res.BodyNotes != 1 || len(res.Items) != 2 {
		t.Fatalf("Result %+v", res)
	}
	if it := res.Items[0]; !it.Inline || it.ThreadID == "" || it.Error != "" {
		t.Errorf("good draft: %+v", it)
	}
	if it := res.Items[1]; it.Inline || it.ThreadID != "" {
		t.Errorf("bad draft: %+v", it)
	}
	if len(j.started) != 1 || len(j.items) != 2 {
		t.Errorf("journal %+v", j)
	}

	var out struct {
		Node struct {
			State    string `json:"state"`
			Body     string `json:"body"`
			BodyHTML string `json:"bodyHTML"`
			Comments struct {
				Nodes []struct {
					Path string `json:"path"`
					Body string `json:"body"`
				} `json:"nodes"`
			} `json:"comments"`
		} `json:"node"`
	}
	err = gh.GraphQL(ctx, `query($id: ID!) { node(id: $id) { ... on PullRequestReview {
  state body bodyHTML comments(first: 10) { nodes { path body } } } } }`, map[string]any{"id": res.ReviewID}, &out)
	if err != nil {
		t.Fatal(err)
	}
	rev := out.Node
	if !strings.Contains(rev.Body, NotesHeading) || !strings.Contains(rev.Body, "`internal/fetch/retry.go:L200`") ||
		!strings.Contains(rev.Body, "past the end of the file") {
		t.Errorf("the bad anchor isn't in the review body:\n%s", rev.Body)
	}
	if strings.Contains(rev.BodyHTML, "lgtme:draft") {
		t.Errorf("a marker is visible in the rendered body")
	}
	var inline int
	for _, c := range rev.Comments.Nodes {
		if strings.Contains(c.Body, marker(base+1)) {
			inline++
		}
		if strings.Contains(c.Body, marker(base+2)) {
			t.Errorf("the bad anchor was posted inline: %+v", c)
		}
	}
	if inline != 1 {
		t.Errorf("found the good draft's thread %d times in the review", inline)
	}
}
