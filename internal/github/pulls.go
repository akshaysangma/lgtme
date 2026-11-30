package github

import (
	"context"
	"fmt"
	"regexp"
	"strconv"
	"strings"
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

// PR is what LGTMe reads of a pull request.
type PR struct {
	PRRef
	NodeID  string `json:"node_id"` // GraphQL id, needed by mutations
	Title   string `json:"title"`
	URL     string `json:"url"`
	Author  string `json:"author"`
	IsDraft bool   `json:"is_draft"`
	State   string `json:"state"`
	HeadSHA string `json:"head_sha"`
	HeadRef string `json:"head_ref"`
	BaseRef string `json:"base_ref"`
	Body    string `json:"body,omitempty"`
}

const prFields = `
  id number title url isDraft state body
  headRefOid headRefName baseRefName
  author { login }
  repository { name owner { login } }
`

type gqlPR struct {
	ID          string `json:"id"`
	Number      int    `json:"number"`
	Title       string `json:"title"`
	URL         string `json:"url"`
	IsDraft     bool   `json:"isDraft"`
	State       string `json:"state"`
	Body        string `json:"body"`
	HeadRefOid  string `json:"headRefOid"`
	HeadRefName string `json:"headRefName"`
	BaseRefName string `json:"baseRefName"`
	Author      *struct {
		Login string `json:"login"`
	} `json:"author"`
	Repository struct {
		Name  string `json:"name"`
		Owner struct {
			Login string `json:"login"`
		} `json:"owner"`
	} `json:"repository"`
}

func (g gqlPR) toPR() PR {
	pr := PR{
		PRRef:   PRRef{Owner: g.Repository.Owner.Login, Repo: g.Repository.Name, Number: g.Number},
		NodeID:  g.ID,
		Title:   g.Title,
		URL:     g.URL,
		IsDraft: g.IsDraft,
		State:   g.State,
		Body:    g.Body,
		HeadSHA: g.HeadRefOid,
		HeadRef: g.HeadRefName,
		BaseRef: g.BaseRefName,
	}
	if g.Author != nil {
		pr.Author = g.Author.Login
	}
	return pr
}

// GetPR fetches a single pull request.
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
