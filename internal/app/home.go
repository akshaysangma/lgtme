package app

import (
	"context"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/akshaysangma/lgtme/internal/github"
	"github.com/akshaysangma/lgtme/internal/store"
)

const (
	// homeFresh is how long GitHub's lists are reused without asking again.
	homeFresh = 60 * time.Second
	// homeMinGap: a forced refresh sooner than this after the last one reuses it.
	homeMinGap  = 5 * time.Second
	homeTimeout = 20 * time.Second
	recentLimit = 30
)

// HomeProblem says why GitHub's lists couldn't be refreshed.
type HomeProblem struct {
	Code    string `json:"code"` // github.Problem* kinds
	Message string `json:"message"`
}

// HomeLists are the home page's GitHub lists.
type HomeLists struct {
	Viewer    string             `json:"viewer"`
	Requested []github.PRSummary `json:"requested"`
	Mine      []github.PRSummary `json:"mine"`
	FetchedAt time.Time          `json:"fetchedAt"`
	// Stale: older than a minute; ask again with refresh to update them.
	Stale bool `json:"stale,omitempty"`
	// Error: the last refresh failed, so these are the earlier results.
	Error *HomeProblem `json:"error,omitempty"`
}

// githubProblem explains a GitHub failure in words the user can act on.
func githubProblem(err error) *Error {
	switch github.Problem(err) {
	case github.ProblemAuth:
		return &Error{Status: http.StatusBadGateway, Code: github.ProblemAuth, Msg: "GitHub didn't accept LGTMe's token. Run `gh auth login` (or update GH_TOKEN), then restart LGTMe."}
	case github.ProblemRateLimit:
		return &Error{Status: http.StatusTooManyRequests, Code: github.ProblemRateLimit, Msg: "GitHub's API rate limit is used up for now. It resets within the hour; try again in a few minutes."}
	case github.ProblemOffline:
		return &Error{Status: http.StatusBadGateway, Code: github.ProblemOffline, Msg: "Couldn't reach GitHub. Check your connection and try again."}
	}
	return &Error{Status: http.StatusBadGateway, Code: github.ProblemOther, Msg: "GitHub returned an error: " + err.Error()}
}

// Home returns GitHub's lists for the home page. Earlier results are returned
// at once (marked Stale after a minute) unless refresh is set; then GitHub is
// asked, and if that fails the earlier results come back with Error set.
// Without earlier results a failure is an *Error.
func (a *App) Home(ctx context.Context, refresh bool) (*HomeLists, error) {
	a.homeMu.Lock()
	cached := a.home
	a.homeMu.Unlock()
	if cached != nil && (!refresh || time.Since(cached.FetchedAt) < homeMinGap) {
		return a.homeCopy(cached, nil), nil
	}
	started := time.Now()
	a.homeFetch.Lock() // one GitHub search at a time; others wait for its result
	defer a.homeFetch.Unlock()
	a.homeMu.Lock()
	cached = a.home
	a.homeMu.Unlock()
	if cached != nil && !cached.FetchedAt.Before(started) {
		return a.homeCopy(cached, nil), nil
	}
	fctx, cancel := context.WithTimeout(ctx, homeTimeout)
	defer cancel()
	lists, err := a.cfg.GitHub.HomeLists(fctx)
	if err != nil {
		p := githubProblem(err)
		a.log.Warn("home: GitHub lists", "err", err, "problem", p.Code)
		if cached != nil {
			return a.homeCopy(cached, &HomeProblem{Code: p.Code, Message: p.Msg}), nil
		}
		return nil, p
	}
	h := &HomeLists{Viewer: lists.Viewer, Requested: lists.Requested, Mine: lists.Mine, FetchedAt: time.Now()}
	a.homeMu.Lock()
	a.home = h
	a.homeMu.Unlock()
	return a.homeCopy(h, nil), nil
}

func (a *App) homeCopy(h *HomeLists, problem *HomeProblem) *HomeLists {
	c := *h
	c.Stale = time.Since(h.FetchedAt) >= homeFresh
	c.Error = problem
	return &c
}

// RecentPR is a PR opened in LGTMe before, for the home page.
type RecentPR struct {
	Owner    string    `json:"owner"`
	Repo     string    `json:"repo"`
	Number   int       `json:"number"`
	Title    string    `json:"title"` // "" until the PR is opened again (PRs from before the home page)
	URL      string    `json:"url"`
	Author   string    `json:"author"`
	IsDraft  bool      `json:"isDraft"`
	State    string    `json:"state"` // OPEN, CLOSED, MERGED or ""
	OpenedAt time.Time `json:"openedAt"`
	Drafts   int       `json:"drafts"`  // unsubmitted drafts
	Threads  int       `json:"threads"` // AI threads
}

// Recent lists the PRs opened in LGTMe, most recent first.
func (a *App) Recent(ctx context.Context) ([]RecentPR, error) {
	rs, err := a.cfg.Store.RecentPRs(ctx, recentLimit)
	if err != nil {
		return nil, err
	}
	out := make([]RecentPR, 0, len(rs))
	for _, r := range rs {
		parts := strings.Split(r.PRKey, "/")
		if len(parts) != 3 {
			continue
		}
		n, err := strconv.Atoi(parts[2])
		if err != nil {
			continue
		}
		out = append(out, RecentPR{Owner: parts[0], Repo: parts[1], Number: n, Title: r.Title, URL: r.URL, Author: r.Author,
			IsDraft: r.IsDraft, State: r.State, OpenedAt: r.OpenedAt, Drafts: r.Drafts, Threads: r.Threads})
	}
	return out, nil
}

// touchRecent records that the user opened a PR.
func (a *App) touchRecent(ctx context.Context, key string, m *github.PR) {
	if err := a.cfg.Store.TouchRecentPR(ctx, store.RecentPR{PRKey: key, Title: m.Title, Author: m.Author, URL: m.URL, IsDraft: m.IsDraft, State: m.State}); err != nil {
		a.log.Warn("recent PRs", "pr", key, "err", err)
	}
}

// Opened is the PR a paste resolved to.
type Opened struct {
	Owner  string `json:"owner"`
	Repo   string `json:"repo"`
	Number int    `json:"number"`
	Title  string `json:"title"`
}

// Open loads a PR the way opening its page does (from GitHub, starting its
// checkout in the background), so the home page can say at once if it
// doesn't exist and the review page then opens from the loaded copy.
func (a *App) Open(ctx context.Context, ref github.PRRef) (*Opened, error) {
	ps, err := a.load(ctx, ref, false)
	if err != nil {
		return nil, err
	}
	ps.mu.Lock()
	title := ps.meta.Title
	ps.mu.Unlock()
	return &Opened{Owner: ref.Owner, Repo: ref.Repo, Number: ref.Number, Title: title}, nil
}
