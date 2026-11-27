package github

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
)

func TestGraphQLErrorKeepsPartialData(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/graphql" || r.Header.Get("Authorization") != "Bearer tok" {
			t.Errorf("request %s %s, auth %q", r.Method, r.URL.Path, r.Header.Get("Authorization"))
		}
		fmt.Fprint(w, `{"data":{"viewer":{"login":"octo"},"repository":null},
			"errors":[{"type":"NOT_FOUND","path":["repository"],"message":"Could not resolve to a Repository with the name 'x/y'."},
			          {"type":"FORBIDDEN","path":["a",0,"b"],"message":"nope"}]}`)
	}))
	defer srv.Close()

	var out struct {
		Viewer struct {
			Login string `json:"login"`
		} `json:"viewer"`
		Repository *struct{} `json:"repository"`
	}
	err := NewWithBaseURL("tok", srv.URL+"/").GraphQL(context.Background(), "query { x }", nil, &out)
	var gqlErr *GraphQLError
	if !errors.As(err, &gqlErr) {
		t.Fatalf("err = %v (%T), want *GraphQLError", err, err)
	}
	if out.Viewer.Login != "octo" {
		t.Errorf("partial data not decoded: %+v", out)
	}
	if len(gqlErr.Errors) != 2 || gqlErr.Errors[0].Type != "NOT_FOUND" || gqlErr.Errors[1].Path[1] != float64(0) {
		t.Errorf("errors = %+v", gqlErr.Errors)
	}
	if !gqlErr.HasType("FORBIDDEN") || gqlErr.HasType("UNPROCESSABLE") {
		t.Error("HasType")
	}
	if want := "github graphql: Could not resolve to a Repository with the name 'x/y'. (NOT_FOUND); nope (FORBIDDEN)"; err.Error() != want {
		t.Errorf("Error() = %q, want %q", err.Error(), want)
	}
}

func TestGraphQLNullDataWithErrors(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `{"data":{"submitPullRequestReview":null},"errors":[{"type":"UNPROCESSABLE","path":["submitPullRequestReview"],"message":"Can not approve your own pull request"}]}`)
	}))
	defer srv.Close()
	var out struct {
		Submit *struct{} `json:"submitPullRequestReview"`
	}
	err := NewWithBaseURL("tok", srv.URL).Mutate(context.Background(), "mutation { x }", nil, &out)
	var gqlErr *GraphQLError
	if !errors.As(err, &gqlErr) || !gqlErr.HasType("UNPROCESSABLE") {
		t.Fatalf("err = %v", err)
	}
}

// Reads are retried on 5xx; mutations never are.
func TestRetrySemantics(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if calls.Add(1) == 1 {
			w.WriteHeader(http.StatusBadGateway)
			return
		}
		fmt.Fprint(w, `{"data":{"ok":true}}`)
	}))
	defer srv.Close()
	c := NewWithBaseURL("tok", srv.URL)
	var out map[string]any

	if err := c.GraphQL(context.Background(), "query { ok }", nil, &out); err != nil || out["ok"] != true {
		t.Fatalf("GraphQL = %v, %v", out, err)
	}
	if n := calls.Load(); n != 2 {
		t.Errorf("GraphQL made %d requests, want 2 (one retry)", n)
	}

	calls.Store(0)
	err := c.Mutate(context.Background(), "mutation { ok }", nil, &out)
	var apiErr *APIError
	if !errors.As(err, &apiErr) || apiErr.Status != http.StatusBadGateway {
		t.Fatalf("Mutate err = %v, want a 502 APIError", err)
	}
	if n := calls.Load(); n != 1 {
		t.Errorf("Mutate made %d requests, want 1 (never retried)", n)
	}
}

func TestGetPRNodeID(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Query string `json:"query"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		if !strings.Contains(req.Query, " id number ") {
			t.Errorf("query doesn't ask for the PR id: %s", req.Query)
		}
		fmt.Fprint(w, `{"data":{"repository":{"pullRequest":{"id":"PR_kw1","number":1,"headRefOid":"abc",
			"repository":{"name":"r","owner":{"login":"o"}}}}}}`)
	}))
	defer srv.Close()
	pr, err := NewWithBaseURL("tok", srv.URL).GetPR(context.Background(), PRRef{Owner: "o", Repo: "r", Number: 1})
	if err != nil {
		t.Fatal(err)
	}
	if pr.NodeID != "PR_kw1" || pr.HeadSHA != "abc" || pr.Key() != "o/r/1" {
		t.Errorf("PR = %+v", pr)
	}
}

func TestPRFiles(t *testing.T) {
	const total = 150
	var pages []int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/repos/o/r/pulls/7/files" || r.URL.Query().Get("per_page") != "100" {
			t.Errorf("unexpected request %s", r.URL)
		}
		page, _ := strconv.Atoi(r.URL.Query().Get("page"))
		pages = append(pages, page)
		var files []map[string]any
		for i := (page - 1) * 100; i < min(page*100, total); i++ {
			f := map[string]any{"filename": fmt.Sprintf("f%03d.go", i), "status": "modified", "additions": 1, "deletions": 1,
				"patch": "@@ -1 +1 @@\n-a\n+b"}
			switch i {
			case 0: // binary: no patch, no lines
				f = map[string]any{"filename": "logo.png", "status": "added", "additions": 0, "deletions": 0}
			case 1: // too large: no patch but lines changed
				f = map[string]any{"filename": "big.json", "status": "modified", "additions": 5000, "deletions": 10}
			case 2: // pure rename
				f = map[string]any{"filename": "new/name.go", "previous_filename": "old/name.go", "status": "renamed", "additions": 0, "deletions": 0}
			case 3: // rename with changes
				f["filename"], f["previous_filename"], f["status"] = "b.go", "a.go", "renamed"
			}
			files = append(files, f)
		}
		_ = json.NewEncoder(w).Encode(files)
	}))
	defer srv.Close()

	files, err := NewWithBaseURL("tok", srv.URL).PRFiles(context.Background(), PRRef{Owner: "o", Repo: "r", Number: 7})
	if err != nil {
		t.Fatal(err)
	}
	if len(files) != total || fmt.Sprint(pages) != "[1 2]" {
		t.Fatalf("%d files from pages %v", len(files), pages)
	}
	check := func(i int, path string, binary, tooLarge bool, hunks int) {
		t.Helper()
		f := files[i]
		if f.Path != path || f.Binary != binary || f.TooLarge != tooLarge || len(f.Hunks) != hunks || f.Hunks == nil {
			t.Errorf("file %d = %+v", i, f)
		}
	}
	check(0, "logo.png", true, false, 0)
	check(1, "big.json", false, true, 0)
	check(2, "new/name.go", false, false, 0)
	check(3, "b.go", false, false, 1)
	check(149, "f149.go", false, false, 1)
	if files[2].PrevPath != "old/name.go" || files[3].PrevPath != "a.go" {
		t.Errorf("prev paths: %q %q", files[2].PrevPath, files[3].PrevPath)
	}
	if text, ok := files[3].LineText("RIGHT", 1); !ok || text != "b" {
		t.Errorf("LineText = %q, %v", text, ok)
	}
}

func TestPRFilesBadPatch(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `[{"filename":"x.go","status":"modified","additions":1,"deletions":0,"patch":"not a patch"}]`)
	}))
	defer srv.Close()
	// One unparseable patch marks that file unrenderable; the PR still loads.
	files, err := NewWithBaseURL("tok", srv.URL).PRFiles(context.Background(), PRRef{Owner: "o", Repo: "r", Number: 1})
	if err != nil || len(files) != 1 || !files[0].TooLarge || files[0].ParseError == "" {
		t.Errorf("files = %+v, err = %v", files, err)
	}
}

func TestPRFilesStopsAt3000(t *testing.T) {
	var calls int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		files := make([]map[string]any, 100)
		for i := range files {
			files[i] = map[string]any{"filename": fmt.Sprintf("p%d-%d", calls, i), "status": "modified", "additions": 1, "patch": "@@ -0,0 +1 @@\n+x"}
		}
		_ = json.NewEncoder(w).Encode(files)
	}))
	defer srv.Close()
	files, err := NewWithBaseURL("tok", srv.URL).PRFiles(context.Background(), PRRef{Owner: "o", Repo: "r", Number: 1})
	if err != nil {
		t.Fatal(err)
	}
	if len(files) != 3000 || calls != 30 {
		t.Errorf("%d files in %d requests, want 3000 in 30", len(files), calls)
	}
}
