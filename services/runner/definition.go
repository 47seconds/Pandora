// Package runner runs a pull request's tests on this machine: it builds the PR's exact commit with
// Docker, starts it on the UAT network, and runs HTTP checks against it (smoke, basic, feature).
package runner

import (
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"gopkg.in/yaml.v3"
)

// Smoke configures how a service is built and started: sources/<service>/smoke_test/smoke.yaml.
type Smoke struct {
	Dockerfile     string            `yaml:"dockerfile"`      // default "Dockerfile"
	Port           int               `yaml:"port"`            // port the service listens on inside the container (required)
	Health         string            `yaml:"health"`          // default "/health"
	Touch          []string          `yaml:"touch"`           // empty files added to the build context (e.g. a gitignored .env the Dockerfile COPYs)
	Env            map[string]string `yaml:"env"`             // test values only. Never real secrets
	StartupTimeout string            `yaml:"startup_timeout"` // default 90s
	startup        time.Duration
}

// Definition is everything Pandora holds for one service.
type Definition struct {
	Service string
	Smoke   Smoke
	Basic   []Check
}

var (
	envKey      = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)
	serviceName = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]*$`)
)

// safeRel reports whether p is a plain relative path inside the build context.
func safeRel(p string) bool {
	if p == "" || strings.HasPrefix(p, "/") || strings.Contains(p, "\\") {
		return false
	}
	c := path.Clean(p)
	return c != "." && c != ".." && !strings.HasPrefix(c, "../")
}

// LoadDefinition reads sources/<service>/. It returns (nil, nil) when the service has no smoke_test/smoke.yaml:
// such a repo is simply not onboarded, and its PRs are not tested (and never failed for it).
func LoadDefinition(sourcesDir, service string) (*Definition, error) {
	if !serviceName.MatchString(service) {
		return nil, nil
	}
	smokePath := filepath.Join(sourcesDir, service, "smoke_test", "smoke.yaml")
	b, err := os.ReadFile(smokePath)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	d := &Definition{Service: service}
	if err := yaml.Unmarshal(b, &d.Smoke); err != nil {
		return nil, fmt.Errorf("%s: %w", smokePath, err)
	}
	s := &d.Smoke
	if s.Dockerfile == "" {
		s.Dockerfile = "Dockerfile"
	}
	if s.Health == "" {
		s.Health = "/health"
	}
	s.startup = 90 * time.Second
	if s.StartupTimeout != "" {
		if s.startup, err = time.ParseDuration(s.StartupTimeout); err != nil || s.startup < time.Second || s.startup > 15*time.Minute {
			return nil, fmt.Errorf("%s: startup_timeout must be between 1s and 15m", smokePath)
		}
	}
	switch {
	case s.Port < 1 || s.Port > 65535:
		return nil, fmt.Errorf("%s: port is required (1-65535)", smokePath)
	case !safeRel(s.Dockerfile):
		return nil, fmt.Errorf("%s: dockerfile must be a relative path inside the repo", smokePath)
	case !validPath(s.Health):
		return nil, fmt.Errorf("%s: health must be a path starting with /", smokePath)
	}
	for _, t := range s.Touch {
		if !safeRel(t) {
			return nil, fmt.Errorf("%s: touch %q must be a relative path inside the repo", smokePath, t)
		}
	}
	for k := range s.Env {
		if !envKey.MatchString(k) {
			return nil, fmt.Errorf("%s: invalid env name %q", smokePath, k)
		}
	}

	bb, err := os.ReadFile(filepath.Join(sourcesDir, service, "basic_test", "basic.yaml"))
	switch {
	case errors.Is(err, os.ErrNotExist):
	case err != nil:
		return nil, err
	default:
		if d.Basic, err = ParseChecks(bb); err != nil {
			return nil, fmt.Errorf("sources/%s/basic_test/basic.yaml: %w", service, err)
		}
	}
	return d, nil
}
