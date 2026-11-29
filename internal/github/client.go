// Package github is a small GitHub API client for lgtme.
package github

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"strings"
	"time"
)

// ResolveToken finds a GitHub token without storing one itself:
// LGTME_GITHUB_TOKEN, GH_TOKEN, GITHUB_TOKEN, then `gh auth token`.
func ResolveToken(ctx context.Context) (token, source string, err error) {
	for _, k := range []string{"LGTME_GITHUB_TOKEN", "GH_TOKEN", "GITHUB_TOKEN"} {
		if v := strings.TrimSpace(os.Getenv(k)); v != "" {
			return v, "env:" + k, nil
		}
	}
	gh, lookErr := exec.LookPath("gh")
	if lookErr != nil {
		return "", "", errors.New("no GitHub token: install the GitHub CLI and run `gh auth login`, or set GH_TOKEN")
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	// #nosec G204 -- gh path comes from exec.LookPath and the arguments are constants.
	out, err := exec.CommandContext(ctx, gh, "auth", "token", "--hostname", "github.com").Output()
	if err != nil {
		return "", "", errors.New("no GitHub token: run `gh auth login` (or set GH_TOKEN)")
	}
	return strings.TrimSpace(string(out)), "gh", nil
}

type Client struct {
	token   string
	baseURL string
	http    *http.Client
}

func New(token string) *Client {
	return NewWithBaseURL(token, "https://api.github.com")
}

// NewWithBaseURL returns a client for another API root, such as a test
// server. GraphQL requests go to baseURL + "/graphql".
func NewWithBaseURL(token, baseURL string) *Client {
	return &Client{
		token:   token,
		baseURL: strings.TrimRight(baseURL, "/"),
		http:    &http.Client{Timeout: 30 * time.Second},
	}
}

func (c *Client) Token() string { return c.token }

// APIError is a non-2xx response from GitHub.
type APIError struct {
	Status  int
	Message string
	Errors  json.RawMessage
}

func (e *APIError) Error() string {
	msg := fmt.Sprintf("github: %d %s", e.Status, e.Message)
	if len(e.Errors) > 0 && string(e.Errors) != "null" {
		msg += ": " + string(e.Errors)
	}
	return msg
}

// do sends a request. Idempotent requests are retried on 5xx and network
// errors; non-idempotent ones (e.g. creating a review) are never retried so a
// review can't be submitted twice.
func (c *Client) do(ctx context.Context, method, path string, body any, out any, idempotent bool) error {
	var payload []byte
	if body != nil {
		var err error
		if payload, err = json.Marshal(body); err != nil {
			return err
		}
	}
	attempts := 1
	if idempotent {
		attempts = 3
	}
	var lastErr error
	for i := range attempts {
		if i > 0 {
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(time.Duration(i*i) * 500 * time.Millisecond):
			}
		}
		req, err := http.NewRequestWithContext(ctx, method, c.baseURL+path, bytes.NewReader(payload))
		if err != nil {
			return err
		}
		req.Header.Set("Authorization", "Bearer "+c.token)
		req.Header.Set("Accept", "application/vnd.github+json")
		req.Header.Set("X-GitHub-Api-Version", "2022-11-28")
		req.Header.Set("User-Agent", "lgtme")
		if body != nil {
			req.Header.Set("Content-Type", "application/json")
		}
		resp, err := c.http.Do(req)
		if err != nil {
			lastErr = err
			continue
		}
		data, err := io.ReadAll(io.LimitReader(resp.Body, 64<<20))
		resp.Body.Close()
		if err != nil {
			lastErr = err
			continue
		}
		if resp.StatusCode >= 500 {
			lastErr = &APIError{Status: resp.StatusCode, Message: http.StatusText(resp.StatusCode)}
			continue
		}
		if resp.StatusCode >= 300 {
			apiErr := &APIError{Status: resp.StatusCode}
			var e struct {
				Message string          `json:"message"`
				Errors  json.RawMessage `json:"errors"`
			}
			if json.Unmarshal(data, &e) == nil {
				apiErr.Message, apiErr.Errors = e.Message, e.Errors
			}
			return apiErr
		}
		if out != nil && len(data) > 0 {
			return json.Unmarshal(data, out)
		}
		return nil
	}
	return lastErr
}

// GraphQLError is the `errors` list of a GraphQL response. Type is GitHub's
// error class (e.g. UNPROCESSABLE, NOT_FOUND, FORBIDDEN, RATE_LIMITED) and
// Path the response field it belongs to.
type GraphQLError struct {
	Errors []GraphQLErrorItem
}

type GraphQLErrorItem struct {
	Type    string `json:"type"`
	Message string `json:"message"`
	Path    []any  `json:"path"`
}

func (e *GraphQLError) Error() string {
	msgs := make([]string, len(e.Errors))
	for i, it := range e.Errors {
		msgs[i] = it.Message
		if it.Type != "" {
			msgs[i] += " (" + it.Type + ")"
		}
	}
	return "github graphql: " + strings.Join(msgs, "; ")
}

// HasType reports whether any of the errors has the given type.
func (e *GraphQLError) HasType(typ string) bool {
	for _, it := range e.Errors {
		if it.Type == typ {
			return true
		}
	}
	return false
}

// GraphQL runs a read-only query; transient failures are retried.
//
// When the response has `errors`, the error is a *GraphQLError and any
// partial `data` has still been decoded into out.
func (c *Client) GraphQL(ctx context.Context, query string, vars map[string]any, out any) error {
	return c.graphql(ctx, query, vars, out, true)
}

// Mutate runs a GraphQL mutation. It is never retried, so a timeout can't
// cause a duplicate write; callers reconcile instead. Errors and partial
// data are reported as for GraphQL.
func (c *Client) Mutate(ctx context.Context, query string, vars map[string]any, out any) error {
	return c.graphql(ctx, query, vars, out, false)
}

func (c *Client) graphql(ctx context.Context, query string, vars map[string]any, out any, retry bool) error {
	var resp struct {
		Data   json.RawMessage    `json:"data"`
		Errors []GraphQLErrorItem `json:"errors"`
	}
	if err := c.do(ctx, http.MethodPost, "/graphql", map[string]any{"query": query, "variables": vars}, &resp, retry); err != nil {
		return err
	}
	var decodeErr error
	if len(resp.Data) > 0 && string(resp.Data) != "null" && out != nil {
		decodeErr = json.Unmarshal(resp.Data, out)
	}
	if len(resp.Errors) > 0 {
		return &GraphQLError{Errors: resp.Errors}
	}
	if decodeErr != nil {
		return fmt.Errorf("github graphql: decoding data: %w", decodeErr)
	}
	if len(resp.Data) == 0 || string(resp.Data) == "null" {
		return errors.New("github graphql: response has no data")
	}
	return nil
}

// Viewer returns the authenticated user's login.
func (c *Client) Viewer(ctx context.Context) (string, error) {
	var out struct {
		Viewer struct {
			Login string `json:"login"`
		} `json:"viewer"`
	}
	if err := c.GraphQL(ctx, `query { viewer { login } }`, nil, &out); err != nil {
		return "", err
	}
	return out.Viewer.Login, nil
}
