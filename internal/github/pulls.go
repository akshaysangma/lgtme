package github

import (
	"context"
	"fmt"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// PRRef identifies a pull request.
type PRRef struct {
	Owner  string `json:"owner"`
	Repo   string `json:"repo"`
	Number int    `json:"number"`
}

func (r PRRef) String() string { return fmt.Sprintf("%s/%s#%d", r.Owner, r.Repo, r.Number) }

// Key is a filesystem- and URL-safe identifier.
func (r PRRef) Key() string { return fmt.Sprintf("%s/%s/%d", r.Owner, r.Repo, r.Number) }

var (
	refShort = regexp.MustCompile(`^([\w.-]+)/([\w.-]+)#(\d+)$`)
	refURL   = regexp.MustCompile(`^https://github\.com/([\w.-]+)/([\w.-]+)/pull/(\d+)`)
)

// ParsePRRef accepts "owner/repo#123" or a github.com pull request URL.
func ParsePRRef(s string) (PRRef, error) {
	s = strings.TrimSpace(s)
	m := refShort.FindStringSubmatch(s)
	if m == nil {
		m = refURL.FindStringSubmatch(s)
	}
	if m == nil {
		return PRRef{}, fmt.Errorf("invalid PR reference %q (want owner/repo#123 or a PR URL)", s)
	}
	return refFrom(s, m[1], m[2], m[3])
}

func refFrom(s, owner, repo, num string) (PRRef, error) {
	for _, part := range []string{owner, repo} {
		if strings.Trim(part, ".") == "" {
			return PRRef{}, fmt.Errorf("invalid PR reference %q: owner and repo can't be only dots", s)
		}
	}
	n, err := strconv.Atoi(num)
	if err != nil || n <= 0 {
		return PRRef{}, fmt.Errorf("invalid PR number in %q", s)
	}
	return PRRef{Owner: owner, Repo: repo, Number: n}, nil
}

// CheckState is a normalized CI state.
type CheckState string

const (
	CheckSuccess CheckState = "success"
	CheckFailure CheckState = "failure"
	CheckPending CheckState = "pending"
	CheckNone    CheckState = "none"
)

func normalizeRollup(s string) CheckState {
	switch s {
	case "SUCCESS":
		return CheckSuccess
	case "FAILURE", "ERROR":
		return CheckFailure
	case "PENDING", "EXPECTED":
		return CheckPending
	}
	return CheckNone
}

type Check struct {
	Name    string     `json:"name"`
	State   CheckState `json:"state"`
	Detail  string     `json:"detail"` // raw status/conclusion
	URL     string     `json:"url"`
	IsCheck bool       `json:"is_check_run"`
}

type Reviewer struct {
	Login string `json:"login"`
	State string `json:"state"` // APPROVED, CHANGES_REQUESTED, COMMENTED, DISMISSED, PENDING(requested)
}

// PR is the dashboard/summary view of a pull request.
type PR struct {
	PRRef
	NodeID         string     `json:"node_id"` // GraphQL id, needed by mutations
	Title          string     `json:"title"`
	URL            string     `json:"url"`
	Author         string     `json:"author"`
	IsDraft        bool       `json:"is_draft"`
	State          string     `json:"state"`
	UpdatedAt      time.Time  `json:"updated_at"`
	ReviewDecision string     `json:"review_decision"` // APPROVED, CHANGES_REQUESTED, REVIEW_REQUIRED or ""
	CI             CheckState `json:"ci"`
	Checks         []Check    `json:"checks,omitempty"`
	Reviewers      []Reviewer `json:"reviewers"`
	Mergeable      string     `json:"mergeable"`
	Additions      int        `json:"additions"`
	Deletions      int        `json:"deletions"`
	ChangedFiles   int        `json:"changed_files"`
	HeadSHA        string     `json:"head_sha"`
	HeadRef        string     `json:"head_ref"`
	BaseRef        string     `json:"base_ref"`
	Body           string     `json:"body,omitempty"`
}

const prFields = `
  id number title url isDraft state updatedAt body
  additions deletions changedFiles mergeable reviewDecision
  headRefOid headRefName baseRefName
  author { login }
  repository { name owner { login } }
  latestOpinionatedReviews(first: 30) { nodes { state author { login } } }
  reviewRequests(first: 30) { nodes { requestedReviewer {
    ... on User { login }
    ... on Team { slug }
    ... on Bot { login }
  } } }
  commits(last: 1) { nodes { commit { statusCheckRollup {
    state
    contexts(first: 100) { nodes {
      __typename
      ... on CheckRun { name status conclusion detailsUrl }
      ... on StatusContext { context state targetUrl }
    } }
  } } } }
`

type gqlPR struct {
	ID             string    `json:"id"`
	Number         int       `json:"number"`
	Title          string    `json:"title"`
	URL            string    `json:"url"`
	IsDraft        bool      `json:"isDraft"`
	State          string    `json:"state"`
	UpdatedAt      time.Time `json:"updatedAt"`
	Body           string    `json:"body"`
	Additions      int       `json:"additions"`
	Deletions      int       `json:"deletions"`
	ChangedFiles   int       `json:"changedFiles"`
	Mergeable      string    `json:"mergeable"`
	ReviewDecision string    `json:"reviewDecision"`
	HeadRefOid     string    `json:"headRefOid"`
	HeadRefName    string    `json:"headRefName"`
	BaseRefName    string    `json:"baseRefName"`
	Author         *struct {
		Login string `json:"login"`
	} `json:"author"`
	Repository struct {
		Name  string `json:"name"`
		Owner struct {
			Login string `json:"login"`
		} `json:"owner"`
	} `json:"repository"`
	LatestOpinionatedReviews struct {
		Nodes []struct {
			State  string `json:"state"`
			Author *struct {
				Login string `json:"login"`
			} `json:"author"`
		} `json:"nodes"`
	} `json:"latestOpinionatedReviews"`
	ReviewRequests struct {
		Nodes []struct {
			RequestedReviewer *struct {
				Login string `json:"login"`
				Slug  string `json:"slug"`
			} `json:"requestedReviewer"`
		} `json:"nodes"`
	} `json:"reviewRequests"`
	Commits struct {
		Nodes []struct {
			Commit struct {
				StatusCheckRollup *struct {
					State    string `json:"state"`
					Contexts struct {
						Nodes []struct {
							Typename   string `json:"__typename"`
							Name       string `json:"name"`
							Status     string `json:"status"`
							Conclusion string `json:"conclusion"`
							DetailsURL string `json:"detailsUrl"`
							Context    string `json:"context"`
							State      string `json:"state"`
							TargetURL  string `json:"targetUrl"`
						} `json:"nodes"`
					} `json:"contexts"`
				} `json:"statusCheckRollup"`
			} `json:"commit"`
		} `json:"nodes"`
	} `json:"commits"`
}

func (g gqlPR) toPR() PR {
	pr := PR{
		PRRef:          PRRef{Owner: g.Repository.Owner.Login, Repo: g.Repository.Name, Number: g.Number},
		NodeID:         g.ID,
		Title:          g.Title,
		URL:            g.URL,
		IsDraft:        g.IsDraft,
		State:          g.State,
		UpdatedAt:      g.UpdatedAt,
		Body:           g.Body,
		Additions:      g.Additions,
		Deletions:      g.Deletions,
		ChangedFiles:   g.ChangedFiles,
		Mergeable:      g.Mergeable,
		ReviewDecision: g.ReviewDecision,
		HeadSHA:        g.HeadRefOid,
		HeadRef:        g.HeadRefName,
		BaseRef:        g.BaseRefName,
		CI:             CheckNone,
		Reviewers:      []Reviewer{},
	}
	if g.Author != nil {
		pr.Author = g.Author.Login
	}
	for _, r := range g.LatestOpinionatedReviews.Nodes {
		if r.Author != nil {
			pr.Reviewers = append(pr.Reviewers, Reviewer{Login: r.Author.Login, State: r.State})
		}
	}
	for _, r := range g.ReviewRequests.Nodes {
		if r.RequestedReviewer == nil {
			continue
		}
		name := r.RequestedReviewer.Login
		if name == "" && r.RequestedReviewer.Slug != "" {
			name = "team:" + r.RequestedReviewer.Slug
		}
		if name != "" {
			pr.Reviewers = append(pr.Reviewers, Reviewer{Login: name, State: "PENDING"})
		}
	}
	if len(g.Commits.Nodes) > 0 {
		if roll := g.Commits.Nodes[0].Commit.StatusCheckRollup; roll != nil {
			pr.CI = normalizeRollup(roll.State)
			for _, n := range roll.Contexts.Nodes {
				if n.Typename == "CheckRun" {
					st := CheckPending
					if n.Status == "COMPLETED" {
						switch n.Conclusion {
						case "SUCCESS", "NEUTRAL", "SKIPPED":
							st = CheckSuccess
						default:
							st = CheckFailure
						}
					}
					detail := strings.ToLower(n.Status)
					if n.Conclusion != "" {
						detail = strings.ToLower(n.Conclusion)
					}
					pr.Checks = append(pr.Checks, Check{Name: n.Name, State: st, Detail: detail, URL: n.DetailsURL, IsCheck: true})
				} else {
					pr.Checks = append(pr.Checks, Check{Name: n.Context, State: normalizeRollup(n.State), Detail: strings.ToLower(n.State), URL: n.TargetURL})
				}
			}
		}
	}
	return pr
}

// Dashboard is the set of PR lists shown on the home screen.
type Dashboard struct {
	Viewer          string `json:"viewer"`
	ReviewRequested []PR   `json:"review_requested"`
	Mine            []PR   `json:"mine"`
	Reviewed        []PR   `json:"reviewed"`
}

func (c *Client) Dashboard(ctx context.Context) (*Dashboard, error) {
	q := `query($a: String!, $b: String!, $c: String!) {
  viewer { login }
  requested: search(query: $a, type: ISSUE, first: 50) { nodes { ... on PullRequest {` + prFields + `} } }
  mine:      search(query: $b, type: ISSUE, first: 50) { nodes { ... on PullRequest {` + prFields + `} } }
  reviewed:  search(query: $c, type: ISSUE, first: 30) { nodes { ... on PullRequest {` + prFields + `} } }
}`
	const base = "is:pr is:open archived:false sort:updated-desc "
	vars := map[string]any{
		"a": base + "review-requested:@me",
		"b": base + "author:@me",
		"c": base + "reviewed-by:@me -author:@me",
	}
	var out struct {
		Viewer    struct{ Login string }  `json:"viewer"`
		Requested struct{ Nodes []gqlPR } `json:"requested"`
		Mine      struct{ Nodes []gqlPR } `json:"mine"`
		Reviewed  struct{ Nodes []gqlPR } `json:"reviewed"`
	}
	if err := c.GraphQL(ctx, q, vars, &out); err != nil {
		return nil, err
	}
	conv := func(ns []gqlPR) []PR {
		prs := make([]PR, 0, len(ns))
		for _, n := range ns {
			if n.Number != 0 {
				prs = append(prs, n.toPR())
			}
		}
		return prs
	}
	d := &Dashboard{Viewer: out.Viewer.Login, ReviewRequested: conv(out.Requested.Nodes), Mine: conv(out.Mine.Nodes)}
	// "Reviewed" excludes PRs already shown as review-requested (re-requests).
	seen := map[string]bool{}
	for _, p := range d.ReviewRequested {
		seen[p.Key()] = true
	}
	for _, p := range conv(out.Reviewed.Nodes) {
		if !seen[p.Key()] {
			d.Reviewed = append(d.Reviewed, p)
		}
	}
	return d, nil
}

// GetPR fetches a single pull request with checks and reviewers.
func (c *Client) GetPR(ctx context.Context, ref PRRef) (*PR, error) {
	q := `query($o: String!, $r: String!, $n: Int!) { repository(owner: $o, name: $r) { pullRequest(number: $n) {` + prFields + `} } }`
	var out struct {
		Repository *struct {
			PullRequest *gqlPR `json:"pullRequest"`
		} `json:"repository"`
	}
	if err := c.GraphQL(ctx, q, map[string]any{"o": ref.Owner, "r": ref.Repo, "n": ref.Number}, &out); err != nil {
		return nil, err
	}
	if out.Repository == nil || out.Repository.PullRequest == nil {
		return nil, fmt.Errorf("%s not found", ref)
	}
	pr := out.Repository.PullRequest.toPR()
	return &pr, nil
}

// ReviewComment is one inline comment of a review. Lines refer to the diff
// side: RIGHT = new file line numbers, LEFT = old file line numbers.
type ReviewComment struct {
	Path      string `json:"path"`
	Body      string `json:"body"`
	Line      int    `json:"line"`
	Side      string `json:"side"`
	StartLine int    `json:"start_line,omitempty"`
	StartSide string `json:"start_side,omitempty"`
}

type CreateReviewRequest struct {
	CommitID string          `json:"commit_id"`
	Body     string          `json:"body,omitempty"`
	Event    string          `json:"event"` // COMMENT, APPROVE, REQUEST_CHANGES
	Comments []ReviewComment `json:"comments,omitempty"`
}

type Review struct {
	ID      int64  `json:"id"`
	HTMLURL string `json:"html_url"`
	State   string `json:"state"`
}

// CreateReview submits a review with all comments at once. Never retried.
func (c *Client) CreateReview(ctx context.Context, ref PRRef, req CreateReviewRequest) (*Review, error) {
	var out Review
	path := fmt.Sprintf("/repos/%s/%s/pulls/%d/reviews", url.PathEscape(ref.Owner), url.PathEscape(ref.Repo), ref.Number)
	if err := c.do(ctx, "POST", path, req, &out, false); err != nil {
		return nil, err
	}
	return &out, nil
}
