// Package github holds webhook verification and a minimal GitHub REST client.
package github

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

// VerifySignature checks the X-Hub-Signature-256 header against the raw body.
func VerifySignature(secret string, body []byte, header string) bool {
	const prefix = "sha256="
	if !strings.HasPrefix(header, prefix) {
		return false
	}
	got, err := hex.DecodeString(header[len(prefix):])
	if err != nil {
		return false
	}
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write(body)
	return hmac.Equal(got, mac.Sum(nil))
}

// PRPayload is a pull request as GitHub sends it, in webhook events and in list calls.
type PRPayload struct {
	Number    int    `json:"number"`
	Title     string `json:"title"`
	Body      string `json:"body"`
	Draft     bool   `json:"draft"`
	State     string `json:"state"`
	Merged    bool   `json:"merged"` // absent in list responses; use MergedAt there
	CreatedAt string `json:"created_at"`
	UpdatedAt string `json:"updated_at"`
	ClosedAt  string `json:"closed_at"`
	MergedAt  string `json:"merged_at"`
	User      struct {
		Login string `json:"login"`
	} `json:"user"`
	Head struct {
		SHA string `json:"sha"`
	} `json:"head"`
	Base struct {
		Ref string `json:"ref"`
	} `json:"base"`
	RequestedReviewers []struct {
		Login string `json:"login"`
	} `json:"requested_reviewers"`
}

// ReviewerLogins lists the individually requested reviewers (teams are not included).
func (p PRPayload) ReviewerLogins() []string {
	out := make([]string, 0, len(p.RequestedReviewers))
	for _, r := range p.RequestedReviewers {
		out = append(out, r.Login)
	}
	return out
}

// PREvent is the pull_request webhook payload.
type PREvent struct {
	Action      string    `json:"action"`
	Number      int       `json:"number"`
	PullRequest PRPayload `json:"pull_request"`
	// set on review_requested / review_request_removed (absent for team requests)
	RequestedReviewer struct {
		Login string `json:"login"`
	} `json:"requested_reviewer"`
	Repository struct {
		FullName string `json:"full_name"`
	} `json:"repository"`
}

type PR struct {
	Title string `json:"title"`
	Body  string `json:"body"`
	State string `json:"state"`
	Draft bool   `json:"draft"`
	User  struct {
		Login string `json:"login"`
	} `json:"user"`
	Head struct {
		SHA string `json:"sha"`
		Ref string `json:"ref"`
	} `json:"head"`
	Base struct {
		Ref string `json:"ref"`
	} `json:"base"`
}

// TokenSource supplies the credential used for API calls about a repo ("owner/name").
type TokenSource interface {
	Token(ctx context.Context, repo string) (string, error)
}

// StaticToken is a fixed credential (personal access token); dev fallback only.
type StaticToken string

func (t StaticToken) Token(context.Context, string) (string, error) { return string(t), nil }

type Client struct {
	src  TokenSource
	base string
	http *http.Client
}

func NewClient(src TokenSource) *Client {
	return &Client{src: src, base: DefaultBase, http: &http.Client{Timeout: 30 * time.Second}}
}

const DefaultBase = "https://api.github.com"

func (c *Client) do(ctx context.Context, repo, method, path, accept string, body any) (*http.Response, error) {
	token, err := c.src.Token(ctx, repo)
	if err != nil {
		return nil, err
	}
	var rd io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return nil, err
		}
		rd = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.base+path, rd)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Accept", accept)
	req.Header.Set("X-GitHub-Api-Version", "2022-11-28")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode >= 300 {
		defer resp.Body.Close()
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 2048))
		return nil, &APIError{Method: method, Path: path, Status: resp.StatusCode, Body: string(b)}
	}
	return resp, nil
}

// APIError is a non-2xx answer from GitHub.
type APIError struct {
	Method, Path, Body string
	Status             int
}

func (e *APIError) Error() string {
	return fmt.Sprintf("github %s %s: %d %s: %s", e.Method, e.Path, e.Status, http.StatusText(e.Status), e.Body)
}

const jsonAccept = "application/vnd.github+json"

func (c *Client) GetPR(ctx context.Context, repo string, n int) (*PR, error) {
	resp, err := c.do(ctx, repo, "GET", fmt.Sprintf("/repos/%s/pulls/%d", repo, n), jsonAccept, nil)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	var pr PR
	return &pr, json.NewDecoder(resp.Body).Decode(&pr)
}

// GetDiff returns the PR's unified diff, cut at maxBytes (truncated=true if cut).
func (c *Client) GetDiff(ctx context.Context, repo string, n, maxBytes int) (diff string, truncated bool, err error) {
	resp, err := c.do(ctx, repo, "GET", fmt.Sprintf("/repos/%s/pulls/%d", repo, n), "application/vnd.github.v3.diff", nil)
	if err != nil {
		return "", false, err
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(io.LimitReader(resp.Body, int64(maxBytes)+1))
	if err != nil {
		return "", false, err
	}
	if len(b) > maxBytes {
		return string(b[:maxBytes]), true, nil
	}
	return string(b), false, nil
}

// RequestReviewers asks GitHub to request a review from users. GitHub only accepts collaborators
// with access to the repo, and never the PR's author.
func (c *Client) RequestReviewers(ctx context.Context, repo string, n int, logins []string) error {
	resp, err := c.do(ctx, repo, "POST", fmt.Sprintf("/repos/%s/pulls/%d/requested_reviewers", repo, n), jsonAccept, map[string][]string{"reviewers": logins})
	if err != nil {
		return err
	}
	resp.Body.Close()
	return nil
}

// RemoveReviewers withdraws review requests on GitHub.
func (c *Client) RemoveReviewers(ctx context.Context, repo string, n int, logins []string) error {
	resp, err := c.do(ctx, repo, "DELETE", fmt.Sprintf("/repos/%s/pulls/%d/requested_reviewers", repo, n), jsonAccept, map[string][]string{"reviewers": logins})
	if err != nil {
		return err
	}
	resp.Body.Close()
	return nil
}

// ClosePR closes a pull request without merging it.
func (c *Client) ClosePR(ctx context.Context, repo string, n int) error {
	resp, err := c.do(ctx, repo, "PATCH", fmt.Sprintf("/repos/%s/pulls/%d", repo, n), jsonAccept, map[string]string{"state": "closed"})
	if err != nil {
		return err
	}
	resp.Body.Close()
	return nil
}

// SetStatus sets a commit status (state: pending|success|failure|error).
func (c *Client) SetStatus(ctx context.Context, repo, sha, state, contextName, desc string) error {
	if len(desc) > 140 {
		desc = desc[:137] + "..."
	}
	resp, err := c.do(ctx, repo, "POST", fmt.Sprintf("/repos/%s/statuses/%s", repo, sha), jsonAccept,
		map[string]string{"state": state, "context": contextName, "description": desc})
	if err != nil {
		return err
	}
	resp.Body.Close()
	return nil
}

// UpsertComment edits the PR comment containing marker, or creates it.
func (c *Client) UpsertComment(ctx context.Context, repo string, n int, marker, body string) error {
	resp, err := c.do(ctx, repo, "GET", fmt.Sprintf("/repos/%s/issues/%d/comments?per_page=100", repo, n), jsonAccept, nil)
	if err != nil {
		return err
	}
	var comments []struct {
		ID   int64  `json:"id"`
		Body string `json:"body"`
	}
	err = json.NewDecoder(resp.Body).Decode(&comments)
	resp.Body.Close()
	if err != nil {
		return err
	}
	for _, cm := range comments {
		if strings.Contains(cm.Body, marker) {
			r, err := c.do(ctx, repo, "PATCH", fmt.Sprintf("/repos/%s/issues/comments/%d", repo, cm.ID), jsonAccept, map[string]string{"body": body})
			if err != nil {
				return err
			}
			r.Body.Close()
			return nil
		}
	}
	r, err := c.do(ctx, repo, "POST", fmt.Sprintf("/repos/%s/issues/%d/comments", repo, n), jsonAccept, map[string]string{"body": body})
	if err != nil {
		return err
	}
	r.Body.Close()
	return nil
}

// NewClientWithBase points the client at another API host (tests, GitHub Enterprise).
func NewClientWithBase(src TokenSource, base string) *Client {
	c := NewClient(src)
	c.base = base
	return c
}

// MergePR merges a pull request. sha must be the head commit the caller approved: GitHub refuses
// (409) if the branch has moved on, so a merge can never include code nobody reviewed.
// A PR that cannot be merged (conflicts, failing required checks, branch protection) is a 405.
func (c *Client) MergePR(ctx context.Context, repo string, n int, sha, method string) error {
	resp, err := c.do(ctx, repo, "PUT", fmt.Sprintf("/repos/%s/pulls/%d/merge", repo, n), jsonAccept,
		map[string]string{"sha": sha, "merge_method": method})
	if err != nil {
		return err
	}
	resp.Body.Close()
	return nil
}

// PRFile is one file a pull request changes.
type PRFile struct {
	Filename string `json:"filename"`
	Status   string `json:"status"` // added | modified | removed | renamed | ...
}

// ListPRFiles lists the files a PR changes (GitHub caps this at 3000).
func (c *Client) ListPRFiles(ctx context.Context, repo string, n int) ([]PRFile, error) {
	var out []PRFile
	for page := 1; page <= 30; page++ {
		resp, err := c.do(ctx, repo, "GET", fmt.Sprintf("/repos/%s/pulls/%d/files?per_page=100&page=%d", repo, n, page), jsonAccept, nil)
		if err != nil {
			return nil, err
		}
		var raw []PRFile
		err = json.NewDecoder(resp.Body).Decode(&raw)
		resp.Body.Close()
		if err != nil {
			return nil, err
		}
		out = append(out, raw...)
		if len(raw) < 100 {
			break
		}
	}
	return out, nil
}

// Tarball streams the repository contents at a commit as a .tar.gz (no .git directory). The caller closes it.
// The download has no overall timeout; the context bounds it.
func (c *Client) Tarball(ctx context.Context, repo, sha string) (io.ReadCloser, error) {
	token, err := c.src.Token(ctx, repo)
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, "GET", c.base+"/repos/"+repo+"/tarball/"+sha, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Accept", jsonAccept)
	req.Header.Set("X-GitHub-Api-Version", "2022-11-28")
	resp, err := (&http.Client{}).Do(req) // follows the redirect to codeload.github.com
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != 200 {
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 1024))
		resp.Body.Close()
		return nil, &APIError{Method: "GET", Path: "/repos/" + repo + "/tarball/" + sha, Status: resp.StatusCode, Body: string(b)}
	}
	return resp.Body, nil
}
