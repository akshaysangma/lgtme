package github

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestParsePRInput(t *testing.T) {
	ok := map[string]PRRef{
		"acme/payments#482":                                    {Owner: "acme", Repo: "payments", Number: 482},
		"  acme/payments#482\n":                                {Owner: "acme", Repo: "payments", Number: 482},
		"acme/payments/pull/482":                               {Owner: "acme", Repo: "payments", Number: 482},
		"https://github.com/acme/payments/pull/482":            {Owner: "acme", Repo: "payments", Number: 482},
		"https://github.com/acme/payments/pull/482/files":      {Owner: "acme", Repo: "payments", Number: 482},
		"https://github.com/Acme/Pay.ments/pull/7/commits/abc": {Owner: "Acme", Repo: "Pay.ments", Number: 7},
		"https://github.com/acme/payments/pull/482#discussion": {Owner: "acme", Repo: "payments", Number: 482},
		"https://github.com/acme/payments/pull/482?w=1":        {Owner: "acme", Repo: "payments", Number: 482},
		"http://www.github.com/acme/payments/pull/9":           {Owner: "acme", Repo: "payments", Number: 9},
		"github.com/acme/payments/pull/9":                      {Owner: "acme", Repo: "payments", Number: 9},
		"<https://github.com/acme/payments/pull/9>":            {Owner: "acme", Repo: "payments", Number: 9},
		"a.b/c-d#1": {Owner: "a.b", Repo: "c-d", Number: 1},
	}
	for in, want := range ok {
		got, err := ParsePRInput(in)
		if err != nil || got != want {
			t.Errorf("ParsePRInput(%q) = %+v, %v; want %+v", in, got, err, want)
		}
	}
	for _, in := range []string{
		"", "acme/payments", "acme/payments#0", "acme/payments#-1", "../etc#1", "acme/..#1",
		"https://github.com/acme/payments/issues/4", "https://evil.example/acme/payments/pull/4",
		"https://github.com.evil.example/acme/payments/pull/4", "https://github.com/acme/payments/pull/12abc",
		"acme/payments#4 extra", "a/b/c#1", "./x#1",
	} {
		if r, err := ParsePRInput(in); err == nil {
			t.Errorf("ParsePRInput(%q) = %+v, want an error", in, r)
		}
	}
}

func TestHomeLists(t *testing.T) {
	var vars map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Query     string         `json:"query"`
			Variables map[string]any `json:"variables"`
		}
		json.NewDecoder(r.Body).Decode(&req)
		vars = req.Variables
		if !strings.Contains(req.Query, "requested: search(query: $a") || strings.Contains(req.Query, "statusCheckRollup") {
			t.Errorf("query: %s", req.Query)
		}
		pr := func(owner string, n int, updated string, draft bool) string {
			return fmt.Sprintf(`{"number":%d,"title":"PR %d","url":"https://github.com/%s/r/pull/%d","isDraft":%t,"updatedAt":%q,"author":{"login":"a%d"},"repository":{"name":"r","owner":{"login":%q}}}`,
				n, n, owner, n, draft, updated, n, owner)
		}
		fmt.Fprintf(w, `{"data":{"viewer":{"login":"me"},
			"requested":{"nodes":[%s,%s,{}]},
			"direct":{"nodes":[%s]},
			"mine":{"nodes":[%s]}}}`,
			pr("o", 1, "2026-11-20T10:00:00Z", false), pr("o", 2, "2026-11-28T10:00:00Z", false),
			pr("O", 1, "2026-11-20T10:00:00Z", false),
			pr("me", 3, "2026-11-27T10:00:00Z", true))
	}))
	defer srv.Close()

	h, err := NewWithBaseURL("tok", srv.URL).HomeLists(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	a, b, c := HomeQueries()
	if vars["a"] != a || vars["b"] != b || vars["c"] != c {
		t.Errorf("variables %v", vars)
	}
	for q, want := range map[string]string{a: "review-requested:@me", b: "user-review-requested:@me", c: "author:@me"} {
		if !strings.HasPrefix(q, "is:open is:pr archived:false sort:updated-desc ") || !strings.HasSuffix(q, " "+want) {
			t.Errorf("query %q, want the open-PR search for %s", q, want)
		}
	}
	if h.Viewer != "me" || len(h.Mine) != 1 || !h.Mine[0].IsDraft || h.Mine[0].Author != "a3" {
		t.Errorf("lists %+v", h)
	}
	// Merged without duplicates (owner case differs), newest first; #2 came only through a team.
	if len(h.Requested) != 2 || h.Requested[0].Number != 2 || !h.Requested[0].ViaTeam || h.Requested[1].Number != 1 || h.Requested[1].ViaTeam {
		t.Errorf("requested %+v", h.Requested)
	}
}

func TestProblem(t *testing.T) {
	cases := map[string]error{
		ProblemAuth:      &APIError{Status: 401, Message: "Bad credentials"},
		ProblemRateLimit: &APIError{Status: 403, Message: "API rate limit exceeded for user ID 1."},
		ProblemOther:     &APIError{Status: 403, Message: "Resource not accessible by integration"},
		ProblemOffline:   context.DeadlineExceeded,
	}
	cases[ProblemRateLimit+"/gql"] = &GraphQLError{Errors: []GraphQLErrorItem{{Type: "RATE_LIMITED", Message: "API rate limit exceeded"}}}
	cases[ProblemRateLimit+"/429"] = fmt.Errorf("wrapped: %w", &APIError{Status: 429})
	for want, err := range cases {
		want, _, _ = strings.Cut(want, "/")
		if got := Problem(err); got != want {
			t.Errorf("Problem(%v) = %s, want %s", err, got, want)
		}
	}
	// A request to a closed port is "offline".
	srv := httptest.NewServer(http.NotFoundHandler())
	srv.Close()
	_, err := NewWithBaseURL("tok", srv.URL).HomeLists(context.Background())
	if got := Problem(err); got != ProblemOffline {
		t.Errorf("unreachable: %v → %s", err, got)
	}
	if Problem(errors.New("x")) != ProblemOther {
		t.Error("plain error")
	}
}
