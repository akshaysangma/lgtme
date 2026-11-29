package update

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/akshaysangma/lgtme/internal/buildinfo"
)

const (
	checkInterval = 24 * time.Hour
	checkBudget   = 3 * time.Second
)

type checkCache struct {
	CheckedAt time.Time `json:"checked_at"`
	Latest    string    `json:"latest"`
	Channel   Channel   `json:"channel"`
}

// backgroundCheck is the testable core of StartBackgroundCheck.
type backgroundCheck struct {
	current    string
	cachePath  string
	now        func() time.Time
	newUpdater func(context.Context) *Updater
}

// StartBackgroundCheck starts a once-per-24h update check and returns a
// function that waits for it (never longer than ~3 s after the start) and
// returns a one-line notice, or "" if there is nothing to say. Errors are
// silent. It is disabled for non-release builds (e.g. "dev") and when
// LGTME_NO_UPDATE_CHECK=1. newUpdater is called in the background, so it may
// do slow work like resolving a token.
func StartBackgroundCheck(ctx context.Context, current string, newUpdater func(context.Context) *Updater) func() string {
	none := func() string { return "" }
	if os.Getenv("LGTME_NO_UPDATE_CHECK") == "1" {
		return none
	}
	if _, err := ParseVersion(current); err != nil {
		return none
	}
	dir, err := os.UserCacheDir()
	if err != nil {
		return none
	}
	c := &backgroundCheck{
		current:    current,
		cachePath:  filepath.Join(dir, buildinfo.AppName, "update-check.json"),
		now:        time.Now,
		newUpdater: newUpdater,
	}
	return c.start(ctx, checkBudget)
}

func (c *backgroundCheck) start(ctx context.Context, budget time.Duration) func() string {
	ctx, cancel := context.WithTimeout(ctx, budget)
	done := make(chan string, 1)
	go func() {
		defer func() {
			if recover() != nil {
				done <- ""
			}
		}()
		done <- c.run(ctx)
	}()
	return func() string {
		defer cancel()
		select {
		case s := <-done:
			return s
		case <-ctx.Done():
			// The worker's requests are cancelled with ctx, so it finishes
			// promptly; wait for it so it never writes the cache after
			// the caller has moved on.
			select {
			case <-done:
			case <-time.After(time.Second):
			}
			return ""
		}
	}
}

func (c *backgroundCheck) run(ctx context.Context) string {
	cur, err := ParseVersion(c.current)
	if err != nil {
		return ""
	}
	channel := DefaultChannel(c.current)
	cache := c.load()
	now := c.now()
	if cache == nil || cache.Channel != channel || now.Sub(cache.CheckedAt) >= checkInterval || cache.CheckedAt.After(now) {
		latest := ""
		if cache != nil && cache.Channel == channel {
			latest = cache.Latest
		}
		u := c.newUpdater(ctx)
		if u != nil {
			if rel, err := u.Latest(ctx, channel); err == nil {
				latest = rel.TagName
			}
		}
		// Record the attempt even on failure so offline runs don't retry
		// on every command.
		cache = &checkCache{CheckedAt: now, Latest: latest, Channel: channel}
		c.save(cache)
	}
	latest, err := ParseVersion(cache.Latest)
	if err != nil || latest.Compare(cur) <= 0 {
		return ""
	}
	return fmt.Sprintf("Update available: %s (you have %s). Run: %s update", latest, cur, buildinfo.AppName)
}

func (c *backgroundCheck) load() *checkCache {
	data, err := os.ReadFile(c.cachePath)
	if err != nil {
		return nil
	}
	var cc checkCache
	if json.Unmarshal(data, &cc) != nil {
		return nil
	}
	return &cc
}

func (c *backgroundCheck) save(cc *checkCache) {
	data, err := json.Marshal(cc)
	if err != nil {
		return
	}
	if os.MkdirAll(filepath.Dir(c.cachePath), 0o700) != nil {
		return
	}
	tmp := c.cachePath + ".tmp"
	if os.WriteFile(tmp, data, 0o600) != nil {
		return
	}
	if os.Rename(tmp, c.cachePath) != nil {
		os.Remove(tmp)
	}
}
