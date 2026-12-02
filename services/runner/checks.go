package runner

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"reflect"
	"strconv"
	"strings"
	"time"

	"gopkg.in/yaml.v3"
)

const (
	maxChecks    = 200
	maxCheckBody = 64 << 10
	maxResponse  = 1 << 20
)

// Check is one HTTP request against the service under test, and what it must answer.
//
// Short form:  "GET /health 200"
// Long form:   {request: "POST /x", body: "...", headers: {...}, status: 200, json: {key: value}, contains: "text", name: "..."}
//
// Only paths are allowed (never a full URL): checks can only ever talk to the container under test, so a
// pull request's feature tests cannot make Pandora call anything else.
type Check struct {
	Name     string            `yaml:"name"`
	Method   string            `yaml:"-"`
	Path     string            `yaml:"-"`
	Request  string            `yaml:"request"`
	Status   int               `yaml:"status"`
	Body     string            `yaml:"body"`
	Headers  map[string]string `yaml:"headers"`
	JSON     map[string]any    `yaml:"json"`
	Contains string            `yaml:"contains"`
}

var methods = map[string]bool{"GET": true, "POST": true, "PUT": true, "PATCH": true, "DELETE": true}

func validPath(p string) bool {
	if !strings.HasPrefix(p, "/") || strings.HasPrefix(p, "//") || strings.ContainsAny(p, " \t\r\n\\") || strings.Contains(p, "://") {
		return false
	}
	u, err := url.Parse(p)
	return err == nil && u.Host == "" && u.Scheme == ""
}

// UnmarshalYAML accepts the short string form and the long mapping form.
func (c *Check) UnmarshalYAML(n *yaml.Node) error {
	switch n.Kind {
	case yaml.ScalarNode:
		f := strings.Fields(n.Value)
		if len(f) < 2 || len(f) > 3 {
			return fmt.Errorf("line %d: expected \"METHOD /path [status]\", got %q", n.Line, n.Value)
		}
		c.Request = f[0] + " " + f[1]
		if len(f) == 3 {
			st, err := strconv.Atoi(f[2])
			if err != nil {
				return fmt.Errorf("line %d: status %q is not a number", n.Line, f[2])
			}
			c.Status = st
		}
	case yaml.MappingNode:
		type plain Check // avoids recursing into this method
		if err := n.Decode((*plain)(c)); err != nil {
			return err
		}
	default:
		return fmt.Errorf("line %d: a check is either a string or a mapping", n.Line)
	}
	return c.normalize(n.Line)
}

func (c *Check) normalize(line int) error {
	f := strings.Fields(c.Request)
	if len(f) != 2 {
		return fmt.Errorf("line %d: request must be \"METHOD /path\"", line)
	}
	c.Method, c.Path = strings.ToUpper(f[0]), f[1]
	switch {
	case !methods[c.Method]:
		return fmt.Errorf("line %d: method %q is not allowed (GET, POST, PUT, PATCH, DELETE)", line, f[0])
	case !validPath(c.Path):
		return fmt.Errorf("line %d: %q must be a path starting with / (full URLs are not allowed)", line, c.Path)
	case len(c.Body) > maxCheckBody:
		return fmt.Errorf("line %d: body is too large", line)
	}
	if c.Status == 0 {
		c.Status = 200
	}
	if c.Status < 100 || c.Status > 599 {
		return fmt.Errorf("line %d: status %d is not an HTTP status", line, c.Status)
	}
	for k := range c.Headers {
		if strings.EqualFold(k, "host") || strings.ContainsAny(k, " \r\n:") {
			return fmt.Errorf("line %d: header %q is not allowed", line, k)
		}
	}
	if c.Name == "" {
		c.Name = c.Method + " " + c.Path
	}
	return nil
}

// ParseChecks reads a check file. An empty file (or one that is only comments, like the template) has no checks.
func ParseChecks(b []byte) ([]Check, error) {
	var cs []Check
	if err := yaml.Unmarshal(b, &cs); err != nil {
		return nil, err
	}
	if len(cs) > maxChecks {
		return nil, fmt.Errorf("too many checks (%d, max %d)", len(cs), maxChecks)
	}
	return cs, nil
}

type checkOutcome struct {
	name string
	err  error
}

// run performs the request against base (e.g. http://10.0.0.5:8747) and verifies the answer. Redirects are
// not followed, so a service cannot bounce the request to another host.
func (c *Check) run(ctx context.Context, hc *http.Client, base string) error {
	u := base + c.Path
	if pu, err := url.Parse(u); err != nil || pu.Host != mustHost(base) {
		return errors.New("path escapes the service under test")
	}
	var body io.Reader
	if c.Body != "" {
		body = strings.NewReader(c.Body)
	}
	req, err := http.NewRequestWithContext(ctx, c.Method, u, body)
	if err != nil {
		return err
	}
	for k, v := range c.Headers {
		req.Header.Set(k, v)
	}
	resp, err := hc.Do(req)
	if err != nil {
		return fmt.Errorf("request failed: %v", err)
	}
	defer resp.Body.Close()
	data, _ := io.ReadAll(io.LimitReader(resp.Body, maxResponse))
	if resp.StatusCode != c.Status {
		return fmt.Errorf("expected status %d, got %d: %s", c.Status, resp.StatusCode, snippet(data))
	}
	if c.Contains != "" && !bytes.Contains(data, []byte(c.Contains)) {
		return fmt.Errorf("response does not contain %q: %s", c.Contains, snippet(data))
	}
	if len(c.JSON) > 0 {
		var got map[string]any
		if err := json.Unmarshal(data, &got); err != nil {
			return fmt.Errorf("response is not a JSON object: %s", snippet(data))
		}
		for k, want := range c.JSON {
			if !sameJSON(got[k], want) {
				return fmt.Errorf("json %q: expected %v, got %v", k, want, got[k])
			}
		}
	}
	return nil
}

func mustHost(base string) string {
	u, _ := url.Parse(base)
	return u.Host
}

// sameJSON compares a decoded response value with a YAML value (numbers compare as numbers).
func sameJSON(got, want any) bool {
	b, err := json.Marshal(want)
	if err != nil {
		return false
	}
	var w any
	if json.Unmarshal(b, &w) != nil {
		return false
	}
	return reflect.DeepEqual(got, w)
}

func snippet(b []byte) string {
	s := strings.Join(strings.Fields(string(b)), " ")
	if len(s) > 200 {
		s = s[:200] + "…"
	}
	if s == "" {
		return "(empty body)"
	}
	return s
}

// runChecks runs every check; a failed check is retried once (a slow start or a flaky dependency should not
// fail a PR). It returns a short report and whether all passed.
func runChecks(ctx context.Context, base string, cs []Check, retryWait time.Duration) (string, bool) {
	hc := &http.Client{Timeout: 15 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	var fails []string
	for i := range cs {
		c := &cs[i]
		err := c.run(ctx, hc, base)
		if err != nil && ctx.Err() == nil {
			select {
			case <-time.After(retryWait):
			case <-ctx.Done():
			}
			err = c.run(ctx, hc, base)
		}
		if err != nil {
			fails = append(fails, fmt.Sprintf("✗ %s: %v", c.Name, err))
		}
	}
	if len(fails) == 0 {
		return fmt.Sprintf("%d check%s passed", len(cs), plural(len(cs))), true
	}
	return fmt.Sprintf("%d of %d checks failed\n%s", len(fails), len(cs), strings.Join(fails, "\n")), false
}

func plural(n int) string {
	if n == 1 {
		return ""
	}
	return "s"
}
