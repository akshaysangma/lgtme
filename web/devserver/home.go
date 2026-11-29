//go:build devserver || e2e

package devserver

import (
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/akshaysangma/lgtme/internal/github"
)

// Home page wire types (docs/design/thin-slice.md).

type PRSummary struct {
	Owner     string    `json:"owner"`
	Repo      string    `json:"repo"`
	Number    int       `json:"number"`
	Title     string    `json:"title"`
	URL       string    `json:"url"`
	Author    string    `json:"author"`
	IsDraft   bool      `json:"isDraft"`
	UpdatedAt time.Time `json:"updatedAt"`
	ViaTeam   bool      `json:"viaTeam,omitempty"`
}

type HomeProblem struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

type HomeLists struct {
	Viewer    string       `json:"viewer"`
	Requested []PRSummary  `json:"requested"`
	Mine      []PRSummary  `json:"mine"`
	FetchedAt time.Time    `json:"fetchedAt"`
	Stale     bool         `json:"stale,omitempty"`
	Error     *HomeProblem `json:"error,omitempty"`
}

type RecentPR struct {
	Owner    string    `json:"owner"`
	Repo     string    `json:"repo"`
	Number   int       `json:"number"`
	Title    string    `json:"title"`
	URL      string    `json:"url"`
	Author   string    `json:"author"`
	IsDraft  bool      `json:"isDraft"`
	State    string    `json:"state"`
	OpenedAt time.Time `json:"openedAt"`
	Drafts   int       `json:"drafts"`
	Threads  int       `json:"threads"`
}

// homeState is the fake's home page data.
type homeState struct {
	requested, mine []PRSummary
	extra           map[string]PRSummary // PRs only in Recent
	states          map[string]string    // OPEN, MERGED, CLOSED by PR key
	opened          map[string]time.Time // PR key → when it was last viewed
	cache           *HomeLists
	fetches         int
	err             *apiErr // GitHub failing
}

func (s *Server) initHome() {
	now := time.Now()
	pr := func(owner, repo string, n int, title, author string, ago time.Duration) PRSummary {
		return PRSummary{Owner: owner, Repo: repo, Number: n, Title: title, Author: author, UpdatedAt: now.Add(-ago),
			URL: fmt.Sprintf("https://github.com/%s/%s/pull/%d", owner, repo, n)}
	}
	h := &s.home
	h.requested = []PRSummary{
		pr("acme", "payments", 482, "Add retrying HTTP client for upstream fetches", "priya-k", 25*time.Minute),
		pr("acme", "web", 1290, "Checkout: show saved cards first", "dmitri-v", 3*time.Hour),
		pr("acme", "infra", 77, "Terraform: split the staging VPC", "sam-o", 26*time.Hour),
		pr("acme", "payments", 476, "Export the ledger to Parquet for the finance team", "lin-w", 4*24*time.Hour),
	}
	h.requested[1].ViaTeam = true
	h.requested[2].IsDraft = true
	h.mine = []PRSummary{
		pr("acme", "payments", 479, "Idempotency keys for refund requests", "you", 2*time.Hour),
		pr("acme", "web", 1302, "Dark mode for the receipt page", "you", 6*24*time.Hour),
	}
	h.mine[1].IsDraft = true
	merged := pr("acme", "payments", 455, "Retry budget per upstream", "priya-k", 9*24*time.Hour)
	h.extra = map[string]PRSummary{prKey("acme", "payments", 455): merged}
	h.states = map[string]string{prKey("acme", "payments", 455): "MERGED"}
	h.opened = map[string]time.Time{
		prKey("acme", "payments", 482): now.Add(-70 * time.Minute),
		prKey("acme", "payments", 479): now.Add(-26 * time.Hour),
		prKey("acme", "payments", 455): now.Add(-9 * 24 * time.Hour),
	}
	// Every listed PR opens (with the fixture diff).
	for _, p := range slices.Concat(h.requested, h.mine, []PRSummary{merged}) {
		k := prKey(p.Owner, p.Repo, p.Number)
		if _, ok := s.prs[k]; !ok {
			s.prs[k] = &PRInfo{Owner: p.Owner, Repo: p.Repo, Number: p.Number, Title: p.Title, URL: p.URL, Author: p.Author,
				BaseRef: "main", HeadRef: "feature", HeadSha: "1f2e3d4c5b6a79881f2e3d4c5b6a79881f2e3d4c", IsOwn: p.Author == "you", Body: "A fixture PR."}
		}
	}
	th := &Thread{ID: s.id("t"), Kind: "pr", pr: prKey("acme", "payments", 455), Messages: []*Message{}}
	s.threads[th.ID] = th
	s.threadOrder = append(s.threadOrder, th.ID)
}

// SetHomeError makes GitHub's home lists fail with a problem code
// (rate_limited, offline, github_auth); "" makes them work again.
func (s *Server) SetHomeError(code string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	switch code {
	case "":
		s.home.err = nil
	case "rate_limited":
		s.home.err = &apiErr{status: http.StatusTooManyRequests, code: code, msg: "GitHub's API rate limit is used up for now. It resets within the hour; try again in a few minutes."}
	case "github_auth":
		s.home.err = &apiErr{status: http.StatusBadGateway, code: code, msg: "GitHub didn't accept LGTMe's token. Run `gh auth login` (or update GH_TOKEN), then restart LGTMe."}
	default:
		s.home.err = &apiErr{status: http.StatusBadGateway, code: code, msg: "Couldn't reach GitHub. Check your connection and try again."}
	}
}

// AgeHome makes the lists fetched earlier more than a minute old.
func (s *Server) AgeHome() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.home.cache != nil {
		s.home.cache.FetchedAt = time.Now().Add(-5 * time.Minute)
	}
}

// HomeFetches counts how often the home lists were fetched from "GitHub".
func (s *Server) HomeFetches() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.home.fetches
}

func (s *Server) homePRs(w http.ResponseWriter, r *http.Request) (any, *apiErr) {
	s.mu.Lock()
	defer s.mu.Unlock()
	h := &s.home
	if h.cache != nil && r.URL.Query().Get("refresh") != "1" {
		c := *h.cache
		c.Stale = time.Since(c.FetchedAt) >= time.Minute
		return c, nil
	}
	h.fetches++
	if h.err != nil {
		if h.cache == nil {
			return nil, h.err
		}
		c := *h.cache
		c.Error = &HomeProblem{Code: h.err.code, Message: h.err.msg}
		return c, nil
	}
	h.cache = &HomeLists{Viewer: "you", Requested: slices.Clone(h.requested), Mine: slices.Clone(h.mine), FetchedAt: time.Now()}
	return *h.cache, nil
}

func (s *Server) recent(w http.ResponseWriter, r *http.Request) (any, *apiErr) {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := []RecentPR{}
	for k, at := range s.home.opened {
		p := s.prs[k]
		if p == nil {
			continue
		}
		rp := RecentPR{Owner: p.Owner, Repo: p.Repo, Number: p.Number, Title: p.Title, URL: p.URL, Author: p.Author, State: "OPEN", OpenedAt: at}
		if st := s.home.states[k]; st != "" {
			rp.State = st
		}
		for _, l := range [][]PRSummary{s.home.requested, s.home.mine} {
			for _, x := range l {
				if prKey(x.Owner, x.Repo, x.Number) == k {
					rp.IsDraft = x.IsDraft
				}
			}
		}
		for _, d := range s.drafts {
			if d.pr == k {
				rp.Drafts++
			}
		}
		for _, t := range s.threads {
			if t.pr == k {
				rp.Threads++
			}
		}
		out = append(out, rp)
	}
	slices.SortFunc(out, func(a, b RecentPR) int { return b.OpenedAt.Compare(a.OpenedAt) })
	return out, nil
}

func (s *Server) openPR(w http.ResponseWriter, r *http.Request) (any, *apiErr) {
	var req struct {
		Input string `json:"input"`
	}
	if e := decode(r, &req); e != nil {
		return nil, e
	}
	ref, err := github.ParsePRInput(req.Input)
	if err != nil {
		return nil, &apiErr{status: http.StatusBadRequest, code: "bad_pr", msg: err.Error()}
	}
	o, n := strings.ToLower(ref.Owner), ref.Number
	rp := strings.ToLower(ref.Repo)
	s.mu.Lock()
	defer s.mu.Unlock()
	p, ok := s.prs[prKey(o, rp, n)]
	if !ok {
		return nil, &apiErr{status: http.StatusNotFound, code: "not_found", msg: fmt.Sprintf("%s/%s#%d doesn't exist, or your GitHub login can't see it", o, rp, n)}
	}
	return map[string]any{"owner": o, "repo": rp, "number": n, "title": p.Title}, nil
}
