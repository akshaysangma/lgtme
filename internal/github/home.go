package github

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"time"
)

var (
	inputURL  = regexp.MustCompile(`^(?:https?://)?(?:www\.)?github\.com/([\w.-]+)/([\w.-]+)/pulls?/(\d+)(?:[/?#].*)?$`)
	inputPath = regexp.MustCompile(`^([\w.-]+)/([\w.-]+)(?:#|/pulls?/)(\d+)$`)
)

// ParsePRInput reads a PR reference typed or pasted by a person: owner/repo#123,
// owner/repo/pull/123, or a github.com PR link with or without the scheme,
// including links to a PR's tabs (/files, /commits/…) and fragments.
func ParsePRInput(s string) (PRRef, error) {
	s = strings.TrimSpace(s)
	s = strings.Trim(s, "<>\"'`")
	m := inputURL.FindStringSubmatch(s)
	if m == nil {
		m = inputPath.FindStringSubmatch(s)
	}
	if m == nil {
		return PRRef{}, fmt.Errorf("%q isn't a pull request: paste owner/repo#123 or a link like https://github.com/owner/repo/pull/123", s)
	}
	return refFrom(s, m[1], m[2], m[3])
}

// PRSummary is one row of a PR list: enough to recognise the PR and open it.
type PRSummary struct {
	Owner     string    `json:"owner"`
	Repo      string    `json:"repo"`
	Number    int       `json:"number"`
	Title     string    `json:"title"`
	URL       string    `json:"url"`
	Author    string    `json:"author"`
	IsDraft   bool      `json:"isDraft"`
	UpdatedAt time.Time `json:"updatedAt"`
	// ViaTeam: your review was requested through a team, not from you by name.
	ViaTeam bool `json:"viaTeam,omitempty"`
}

// HomeLists are the GitHub lists on LGTMe's home page.
type HomeLists struct {
	Viewer    string
	Requested []PRSummary // open PRs waiting for your review, newest activity first
	Mine      []PRSummary // your open PRs, newest activity first
}

const homeSearch = "is:open is:pr archived:false sort:updated-desc "

// HomeQueries are the searches behind HomeLists: review requested from you
// (directly or through a team), review requested from you by name, and PRs
// you opened.
func HomeQueries() (requested, direct, mine string) {
	return homeSearch + "review-requested:@me", homeSearch + "user-review-requested:@me", homeSearch + "author:@me"
}

const summaryFields = `number title url isDraft updatedAt author { login } repository { name owner { login } }`

type gqlSummary struct {
	Number    int       `json:"number"`
	Title     string    `json:"title"`
	URL       string    `json:"url"`
	IsDraft   bool      `json:"isDraft"`
	UpdatedAt time.Time `json:"updatedAt"`
	Author    *struct {
		Login string `json:"login"`
	} `json:"author"`
	Repository struct {
		Name  string `json:"name"`
		Owner struct {
			Login string `json:"login"`
		} `json:"owner"`
	} `json:"repository"`
}

func (g gqlSummary) summary() PRSummary {
	s := PRSummary{Owner: g.Repository.Owner.Login, Repo: g.Repository.Name, Number: g.Number, Title: g.Title, URL: g.URL, IsDraft: g.IsDraft, UpdatedAt: g.UpdatedAt}
	if g.Author != nil {
		s.Author = g.Author.Login
	}
	return s
}

// HomeLists runs the home page searches in one GraphQL request. It only needs
// the read access LGTMe already uses for PRs.
func (c *Client) HomeLists(ctx context.Context) (*HomeLists, error) {
	q := `query($a: String!, $b: String!, $c: String!) {
  viewer { login }
  requested: search(query: $a, type: ISSUE, first: 50) { nodes { ... on PullRequest { ` + summaryFields + ` } } }
  direct:    search(query: $b, type: ISSUE, first: 50) { nodes { ... on PullRequest { ` + summaryFields + ` } } }
  mine:      search(query: $c, type: ISSUE, first: 50) { nodes { ... on PullRequest { ` + summaryFields + ` } } }
}`
	a, b, m := HomeQueries()
	type list struct {
		Nodes []gqlSummary `json:"nodes"`
	}
	var out struct {
		Viewer struct {
			Login string `json:"login"`
		} `json:"viewer"`
		Requested list `json:"requested"`
		Direct    list `json:"direct"`
		Mine      list `json:"mine"`
	}
	if err := c.GraphQL(ctx, q, map[string]any{"a": a, "b": b, "c": m}, &out); err != nil {
		return nil, err
	}
	conv := func(ns []gqlSummary) []PRSummary {
		prs := make([]PRSummary, 0, len(ns))
		for _, n := range ns {
			if n.Number != 0 { // a search hit that isn't a PR decodes as empty
				prs = append(prs, n.summary())
			}
		}
		return prs
	}
	key := func(p PRSummary) string { return strings.ToLower(p.Owner + "/" + p.Repo + "#" + fmt.Sprint(p.Number)) }
	direct := map[string]bool{}
	requested := conv(out.Direct.Nodes)
	for _, p := range requested {
		direct[key(p)] = true
	}
	for _, p := range conv(out.Requested.Nodes) {
		if !direct[key(p)] {
			p.ViaTeam = true
			direct[key(p)] = true
			requested = append(requested, p)
		}
	}
	slices.SortStableFunc(requested, func(x, y PRSummary) int { return y.UpdatedAt.Compare(x.UpdatedAt) })
	return &HomeLists{Viewer: out.Viewer.Login, Requested: requested, Mine: conv(out.Mine.Nodes)}, nil
}

// Problem kinds for GitHub failures, so the UI can say what to do.
const (
	ProblemAuth      = "github_auth"  // the token was refused
	ProblemRateLimit = "rate_limited" // the API rate limit is used up
	ProblemOffline   = "offline"      // GitHub couldn't be reached
	ProblemOther     = "github"       // anything else
)

// Problem classifies an error from the client.
func Problem(err error) string {
	var ae *APIError
	var ge *GraphQLError
	var ne net.Error
	switch {
	case errors.As(err, &ae) && ae.Status == http.StatusUnauthorized:
		return ProblemAuth
	case errors.As(err, &ae) && (ae.Status == http.StatusTooManyRequests ||
		ae.Status == http.StatusForbidden && strings.Contains(strings.ToLower(ae.Message), "rate limit")):
		return ProblemRateLimit
	case errors.As(err, &ge) && ge.HasType("RATE_LIMITED"):
		return ProblemRateLimit
	case errors.As(err, &ne), errors.Is(err, context.DeadlineExceeded):
		return ProblemOffline
	}
	return ProblemOther
}
