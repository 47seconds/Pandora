package runner

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os/exec"
	"sort"
	"strings"
	"sync"
	"time"

	"vocallabs.com/pandora/services/github"
	"vocallabs.com/pandora/services/model"
)

// Job is one pull request commit to test.
type Job struct {
	RunID   int64
	Repo    string // owner/name
	Number  int
	SHA     string
	Service string // folder under sources/ (the repo name, lower-cased)
}

// StageResult is the state of one stage: running, or its final result.
type StageResult struct {
	Name     string
	Status   string
	Detail   string
	Duration time.Duration
}

// InfraError means the tests could not run because something on our side broke (Docker, GitHub, a
// broken definition). It is not the pull request's fault, so the PR is left open.
type InfraError struct{ Msg string }

func (e *InfraError) Error() string { return e.Msg }

func infra(format string, a ...any) error { return &InfraError{Msg: fmt.Sprintf(format, a...)} }

// Source is what the runner needs from GitHub.
type Source interface {
	Tarball(ctx context.Context, repo, sha string) (io.ReadCloser, error)
	ListPRFiles(ctx context.Context, repo string, n int) ([]github.PRFile, error)
}

type Runner struct {
	SourcesDir string
	Network    string // Docker network test containers join (the UAT network, so services can reach each other)
	Docker     string // docker binary (default "docker")
	GH         Source
	Log        *slog.Logger

	Memory    string        // default 2g
	CPUs      string        // default 2
	Pids      int           // default 512
	RetryWait time.Duration // between a failed check and its one retry (default 2s)
	StayUp    time.Duration // the service must still be running this long after becoming healthy (default 3s)
}

func (r *Runner) bin() string {
	if r.Docker != "" {
		return r.Docker
	}
	return "docker"
}

func (r *Runner) limits() (string, string, int) {
	m, c, p := r.Memory, r.CPUs, r.Pids
	if m == "" {
		m = "2g"
	}
	if c == "" {
		c = "2"
	}
	if p == 0 {
		p = 512
	}
	return m, c, p
}

// Check verifies Docker is reachable (used at startup to warn early).
func (r *Runner) Check(ctx context.Context) error {
	out, err := r.docker(ctx, nil, "version", "--format", "{{.Server.Version}}")
	if err != nil {
		return fmt.Errorf("docker is not usable: %v: %s", err, strings.TrimSpace(out))
	}
	return nil
}

// Cleanup removes containers and images left behind by a crash (everything labelled pandora.run).
func (r *Runner) Cleanup(ctx context.Context) {
	if out, err := r.docker(ctx, nil, "ps", "-aq", "--filter", "label=pandora.run"); err == nil {
		if ids := strings.Fields(out); len(ids) > 0 {
			_, _ = r.docker(ctx, nil, append([]string{"rm", "-f"}, ids...)...)
		}
	}
	if out, err := r.docker(ctx, nil, "images", "-q", "--filter", "label=pandora.run"); err == nil {
		if ids := strings.Fields(out); len(ids) > 0 {
			_, _ = r.docker(ctx, nil, append([]string{"rmi", "-f"}, ids...)...)
		}
	}
}

// docker runs the docker CLI and returns the tail of its combined output. Daemon-connection problems and a
// missing binary are InfraErrors.
func (r *Runner) docker(ctx context.Context, stdin io.Reader, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, r.bin(), args...)
	cmd.Stdin = stdin
	buf := &tailBuffer{max: 16 << 10}
	cmd.Stdout, cmd.Stderr = buf, buf
	err := cmd.Run()
	out := buf.String()
	if err != nil {
		var exitErr *exec.ExitError
		if !errors.As(err, &exitErr) && ctx.Err() == nil { // the process could not even start
			return out, infra("the docker command is not available: %v", err)
		}
		if isDaemonDown(out) {
			return out, infra("cannot talk to the Docker daemon: %s", firstLine(out))
		}
		if ctx.Err() != nil {
			return out, ctx.Err()
		}
	}
	return out, err
}

type tailBuffer struct {
	mu  sync.Mutex
	b   []byte
	max int
}

func (t *tailBuffer) Write(p []byte) (int, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.b = append(t.b, p...)
	if len(t.b) > t.max {
		t.b = t.b[len(t.b)-t.max:]
	}
	return len(p), nil
}

func (t *tailBuffer) String() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	return string(t.b)
}

func isDaemonDown(out string) bool {
	for _, s := range []string{"Cannot connect to the Docker daemon", "failed to connect to the docker API", "permission denied while trying to connect to the Docker daemon", "Is the docker daemon running"} {
		if strings.Contains(out, s) {
			return true
		}
	}
	return false
}

// isTransient spots registry/network hiccups during a build: worth one retry, and never the PR's fault.
func isTransient(out string) bool {
	for _, s := range []string{"i/o timeout", "TLS handshake timeout", "no such host", "connection reset", "toomanyrequests", "Temporary failure in name resolution", "context deadline exceeded", "503 Service Unavailable", "502 Bad Gateway"} {
		if strings.Contains(out, s) {
			return true
		}
	}
	return false
}

func firstLine(s string) string {
	s = strings.TrimSpace(s)
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		return s[:i]
	}
	return s
}

// tailLines keeps the end of a log, cut at a line boundary, at most n bytes.
func tailLines(s string, n int) string {
	s = strings.TrimSpace(s)
	if len(s) <= n {
		return s
	}
	s = s[len(s)-n:]
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		s = s[i+1:]
	}
	return "…\n" + s
}

type buildFailure struct{ output string }

func (b *buildFailure) Error() string { return "build failed" }

func (r *Runner) buildOnce(ctx context.Context, j Job, d *Definition, image string) (*repackResult, string, error) {
	rc, err := r.GH.Tarball(ctx, j.Repo, j.SHA)
	if err != nil {
		return nil, "", infra("could not download %s at %s: %v", j.Repo, short(j.SHA), err)
	}
	defer rc.Close()

	pr, pw := io.Pipe()
	type packed struct {
		res *repackResult
		err error
	}
	done := make(chan packed, 1)
	go func() {
		res, err := repackTarball(rc, pw, repackOpts{WantSHA: j.SHA, Dockerfile: d.Smoke.Dockerfile, Touch: d.Smoke.Touch})
		pw.CloseWithError(err)
		done <- packed{res, err}
	}()
	out, derr := r.docker(ctx, pr, "build", "--progress=plain", "--label", fmt.Sprintf("pandora.run=%d", j.RunID), "-t", image, "-f", d.Smoke.Dockerfile, "-")
	pr.Close() // unblock the packer if docker stopped reading
	p := <-done
	var ie *InfraError
	switch {
	case p.err != nil && !errors.Is(p.err, io.ErrClosedPipe): // judge the archive first: its error is what broke docker's stdin
		if strings.Contains(p.err.Error(), "not found in the repository") || strings.Contains(p.err.Error(), "archive is for commit") {
			return nil, p.err.Error(), &buildFailure{p.err.Error()}
		}
		return nil, out, infra("could not read the repository archive: %v", p.err)
	case errors.As(derr, &ie):
		return nil, out, derr
	case ctx.Err() != nil:
		return nil, out, ctx.Err()
	case derr != nil:
		return nil, out, &buildFailure{out}
	}
	return p.res, out, nil
}

// Run tests one commit: smoke (build, start, healthy), basic (Pandora's own checks), feature (the PR's checks).
// progress is called when a stage starts and when it ends. A returned error means the tests could not run
// (an *InfraError); otherwise the results say what passed and failed. A repo without sources/<name>/ is skipped.
func (r *Runner) Run(ctx context.Context, j Job, progress func(StageResult)) ([]StageResult, error) {
	if progress == nil {
		progress = func(StageResult) {}
	}
	d, err := LoadDefinition(r.SourcesDir, j.Service)
	if err != nil {
		return nil, infra("test definition for %s is broken: %v", j.Service, err)
	}
	if d == nil {
		res := []StageResult{
			{Name: model.StageSmoke, Status: model.StageSkipped, Detail: "no test definitions for this repository (sources/" + j.Service + " is not set up)"},
			{Name: model.StageBasic, Status: model.StageSkipped, Detail: "skipped"},
			{Name: model.StageFeature, Status: model.StageSkipped, Detail: "skipped"},
		}
		for _, s := range res {
			progress(s)
		}
		return res, nil
	}

	var results []StageResult
	finish := func(name, status, detail string, since time.Time) {
		s := StageResult{Name: name, Status: status, Detail: detail, Duration: time.Since(since)}
		results = append(results, s)
		progress(s)
	}
	skipRest := func(why string, names ...string) {
		for _, n := range names {
			s := StageResult{Name: n, Status: model.StageSkipped, Detail: why}
			results = append(results, s)
			progress(s)
		}
	}

	image := fmt.Sprintf("pandora-test-%d:%s", j.RunID, short(j.SHA))
	name := fmt.Sprintf("pandora-test-%d-%s", j.RunID, j.Service)
	defer func() { // always: stop and remove what we started, even after a crash or cancellation
		cctx, cancel := context.WithTimeout(context.Background(), time.Minute)
		defer cancel()
		_, _ = r.docker(cctx, nil, "rm", "-f", name)
		_, _ = r.docker(cctx, nil, "rmi", "-f", image)
	}()

	// ---- smoke: build, start, healthy
	t0 := time.Now()
	progress(StageResult{Name: model.StageSmoke, Status: model.StageRunning})
	repack, _, err := r.buildOnce(ctx, j, d, image)
	var bf *buildFailure
	if errors.As(err, &bf) && isTransient(bf.output) {
		r.Log.Warn("build hit a transient error, retrying once", "run", j.RunID)
		repack, _, err = r.buildOnce(ctx, j, d, image)
		if errors.As(err, &bf) && isTransient(bf.output) {
			return nil, infra("the build kept failing on a network/registry error, so it says nothing about the PR: %s", firstLine(lastLine(bf.output)))
		}
	}
	switch {
	case errors.As(err, &bf):
		finish(model.StageSmoke, model.StageFailed, "build failed\n"+tailLines(bf.output, 3000), t0)
		skipRest("not run: the build failed", model.StageBasic, model.StageFeature)
		return results, nil
	case err != nil:
		return nil, err
	}
	built := time.Since(t0)

	runArgs := r.runArgs(j, d, image, name)
	if cout, err := r.docker(ctx, nil, runArgs...); err != nil {
		return nil, infra("could not start the container: %v: %s", err, tailLines(cout, 500))
	}
	base, ok, why, err := r.waitHealthy(ctx, name, d)
	if err != nil {
		return nil, err
	}
	if !ok {
		finish(model.StageSmoke, model.StageFailed, why, t0)
		skipRest("not run: smoke failed", model.StageBasic, model.StageFeature)
		return results, nil
	}
	finish(model.StageSmoke, model.StagePassed, fmt.Sprintf("built in %s, healthy at %s", built.Round(time.Second), d.Smoke.Health), t0)

	// ---- basic: Pandora's own checks (a PR cannot change them)
	t1 := time.Now()
	basicOK := true
	if len(d.Basic) == 0 {
		finish(model.StageBasic, model.StageSkipped, "no basic checks defined for this service", t1)
	} else {
		progress(StageResult{Name: model.StageBasic, Status: model.StageRunning})
		detail, pass := runChecks(ctx, base, d.Basic, r.retryWait())
		st := model.StagePassed
		if !pass {
			st, basicOK = model.StageFailed, false
		}
		finish(model.StageBasic, st, detail, t1)
	}
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if !basicOK {
		skipRest("not run: basic checks failed", model.StageFeature)
		return results, nil
	}

	// ---- feature: only the files this PR adds or changes
	t2 := time.Now()
	progress(StageResult{Name: model.StageFeature, Status: model.StageRunning})
	files, err := r.GH.ListPRFiles(ctx, j.Repo, j.Number)
	if err != nil {
		return nil, infra("could not list the files of the pull request: %v", err)
	}
	var names []string
	for _, f := range files {
		if f.Status != "removed" && IsFeatureFile(f.Filename) {
			if _, ok := repack.Feature[f.Filename]; ok {
				names = append(names, f.Filename)
			}
		}
	}
	sort.Strings(names)
	if len(names) == 0 {
		finish(model.StageFeature, model.StageSkipped, "no feature tests in this PR (add a file under pandora-test/feat-test/)", t2)
		return results, nil
	}
	var all []Check
	for _, n := range names {
		cs, err := ParseChecks(repack.Feature[n])
		if err != nil {
			finish(model.StageFeature, model.StageFailed, fmt.Sprintf("%s is not a valid test file: %v", n, err), t2)
			return results, nil
		}
		for i := range cs {
			cs[i].Name = strings.TrimPrefix(n, featureDir) + ": " + cs[i].Name
		}
		all = append(all, cs...)
	}
	if len(all) == 0 {
		finish(model.StageFeature, model.StageSkipped, "the feature test files contain no checks (only the template?)", t2)
		return results, nil
	}
	if len(all) > 2*maxChecks {
		finish(model.StageFeature, model.StageFailed, fmt.Sprintf("too many feature checks (%d, max %d)", len(all), 2*maxChecks), t2)
		return results, nil
	}
	detail, pass := runChecks(ctx, base, all, r.retryWait())
	st := model.StagePassed
	if !pass {
		st = model.StageFailed
	}
	finish(model.StageFeature, st, detail, t2)
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	return results, nil
}

func (r *Runner) retryWait() time.Duration {
	if r.RetryWait > 0 {
		return r.RetryWait
	}
	return 2 * time.Second
}

// runArgs builds the `docker run` command. Pandora, not the PR, decides every flag: no published ports, no host
// mounts, no privileged mode, resource limits, and only the test env from smoke.yaml (never Pandora's own secrets).
func (r *Runner) runArgs(j Job, d *Definition, image, name string) []string {
	mem, cpus, pids := r.limits()
	args := []string{"run", "-d", "--name", name, "--network", r.Network, "--label", fmt.Sprintf("pandora.run=%d", j.RunID),
		"--memory", mem, "--memory-swap", mem, "--cpus", cpus, "--pids-limit", fmt.Sprint(pids), "--security-opt", "no-new-privileges"}
	keys := make([]string, 0, len(d.Smoke.Env))
	for k := range d.Smoke.Env {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		args = append(args, "-e", k+"="+d.Smoke.Env[k])
	}
	return append(args, image)
}

func (r *Runner) isRunning(ctx context.Context, name string) (bool, error) {
	out, err := r.docker(ctx, nil, "inspect", "-f", "{{.State.Running}}", name)
	if err != nil {
		return false, infra("could not inspect the test container: %v: %s", err, firstLine(out))
	}
	return strings.TrimSpace(out) == "true", nil
}

func (r *Runner) containerIP(ctx context.Context, name string) string {
	out, err := r.docker(ctx, nil, "inspect", "-f", fmt.Sprintf(`{{(index .NetworkSettings.Networks %q).IPAddress}}`, r.Network), name)
	if err != nil {
		return ""
	}
	return strings.TrimSpace(out)
}

// waitHealthy waits for the service to answer its health path, and checks it stays up.
func (r *Runner) waitHealthy(ctx context.Context, name string, d *Definition) (base string, ok bool, why string, err error) {
	deadline := time.Now().Add(d.Smoke.startup)
	hc := &http.Client{Timeout: 3 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	var ip, lastErr string
	for {
		if err := ctx.Err(); err != nil {
			return "", false, "", err
		}
		running, ierr := r.isRunning(ctx, name)
		if ierr != nil {
			return "", false, "", ierr
		}
		if !running {
			logs, _ := r.docker(ctx, nil, "logs", "--tail", "40", name)
			return "", false, "the container stopped during startup\n" + tailLines(logs, 2500), nil
		}
		if ip == "" {
			ip = r.containerIP(ctx, name)
		}
		if ip != "" {
			base = fmt.Sprintf("http://%s:%d", ip, d.Smoke.Port)
			resp, herr := hc.Get(base + d.Smoke.Health)
			if herr == nil {
				code := resp.StatusCode
				resp.Body.Close()
				if code >= 200 && code < 300 {
					break
				}
				lastErr = fmt.Sprintf("%s answered %d", d.Smoke.Health, code)
			} else {
				lastErr = herr.Error()
			}
		}
		if time.Now().After(deadline) {
			logs, _ := r.docker(ctx, nil, "logs", "--tail", "40", name)
			return "", false, fmt.Sprintf("no healthy answer from %s within %s (%s)\n%s", d.Smoke.Health, d.Smoke.startup, lastErr, tailLines(logs, 2500)), nil
		}
		select {
		case <-time.After(time.Second):
		case <-ctx.Done():
			return "", false, "", ctx.Err()
		}
	}
	stay := r.StayUp
	if stay == 0 {
		stay = 3 * time.Second
	}
	select {
	case <-time.After(stay):
	case <-ctx.Done():
		return "", false, "", ctx.Err()
	}
	if running, ierr := r.isRunning(ctx, name); ierr != nil {
		return "", false, "", ierr
	} else if !running {
		logs, _ := r.docker(ctx, nil, "logs", "--tail", "40", name)
		return "", false, "the container crashed right after becoming healthy\n" + tailLines(logs, 2500), nil
	}
	return base, true, "", nil
}

func short(sha string) string {
	if len(sha) > 7 {
		return sha[:7]
	}
	return sha
}

func lastLine(s string) string {
	s = strings.TrimSpace(s)
	if i := strings.LastIndexByte(s, '\n'); i >= 0 {
		return s[i+1:]
	}
	return s
}
