package runner

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"vocallabs.com/pandora/services/github"
	"vocallabs.com/pandora/services/model"
)

const fakeDocker = `#!/bin/sh
echo "$@" >> "$FAKE_DIR/calls.log"
case "$1" in
 version) echo 28.5.1 ;;
 build)
   cat > "$FAKE_DIR/context.tar"
   n=$(cat "$FAKE_DIR/build_count" 2>/dev/null || echo 0); n=$((n+1)); echo $n > "$FAKE_DIR/build_count"
   if [ -f "$FAKE_DIR/build_fail_$n" ]; then cat "$FAKE_DIR/build_fail_$n" >&2; exit 1; fi
   if [ -f "$FAKE_DIR/build_fail" ]; then cat "$FAKE_DIR/build_fail" >&2; exit 1; fi
   echo "done" ;;
 run) echo abc123 ;;
 inspect)
   case "$*" in
    *State.Running*) cat "$FAKE_DIR/running" 2>/dev/null || echo true ;;
    *IPAddress*) echo 127.0.0.1 ;;
   esac ;;
 logs) cat "$FAKE_DIR/logs" 2>/dev/null ;;
esac
exit 0
`

type fakeGH struct {
	tarball    []byte
	files      []github.PRFile
	tarballErr error
	downloads  int
}

func (f *fakeGH) Tarball(_ context.Context, _, _ string) (io.ReadCloser, error) {
	f.downloads++
	if f.tarballErr != nil {
		return nil, f.tarballErr
	}
	return io.NopCloser(bytes.NewReader(f.tarball)), nil
}

func (f *fakeGH) ListPRFiles(context.Context, string, int) ([]github.PRFile, error) {
	return f.files, nil
}

// makeTarball builds what GitHub serves: a gzipped tar with one top-level folder and a pax header carrying the commit.
func makeTarball(sha string, files map[string]string) []byte {
	var buf bytes.Buffer
	zw := gzip.NewWriter(&buf)
	tw := tar.NewWriter(zw)
	tw.WriteHeader(&tar.Header{Typeflag: tar.TypeXGlobalHeader, Name: "pax_global_header", PAXRecords: map[string]string{"comment": sha}})
	root := "org-svc-" + sha[:7] + "/"
	tw.WriteHeader(&tar.Header{Typeflag: tar.TypeDir, Name: root, Mode: 0o755})
	for name, body := range files {
		tw.WriteHeader(&tar.Header{Typeflag: tar.TypeReg, Name: root + name, Mode: 0o644, Size: int64(len(body))})
		tw.Write([]byte(body))
	}
	tw.Close()
	zw.Close()
	return buf.Bytes()
}

type env struct {
	t       *testing.T
	r       *Runner
	gh      *fakeGH
	fake    string // FAKE_DIR
	health  *httptest.Server
	job     Job
	results []StageResult
}

const sha = "abcdef0123456789abcdef0123456789abcdef01"

// newEnv wires a Runner to a fake docker, a fake GitHub and a real HTTP "service" for the checks.
func newEnv(t *testing.T, smokeExtra, basic string) *env {
	t.Helper()
	dir := t.TempDir()
	fake := filepath.Join(dir, "fake")
	os.MkdirAll(fake, 0o755)
	bin := filepath.Join(dir, "docker")
	os.WriteFile(bin, []byte(fakeDocker), 0o755)
	t.Setenv("FAKE_DIR", fake)

	mux := http.NewServeMux()
	mux.HandleFunc("/health", func(w http.ResponseWriter, r *http.Request) { w.Write([]byte(`{"status":"healthy","service":"svc"}`)) })
	mux.HandleFunc("/new", func(w http.ResponseWriter, r *http.Request) { w.Write([]byte(`{"feature":"on","count":3}`)) })
	mux.HandleFunc("/secure", func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(401) })
	health := httptest.NewServer(mux)
	t.Cleanup(health.Close)
	port, _ := strconv.Atoi(strings.TrimPrefix(health.URL[strings.LastIndex(health.URL, ":"):], ":"))

	src := filepath.Join(dir, "sources", "svc")
	os.MkdirAll(filepath.Join(src, "smoke_test"), 0o755)
	os.MkdirAll(filepath.Join(src, "basic_test"), 0o755)
	os.WriteFile(filepath.Join(src, "smoke_test", "smoke.yaml"), []byte(fmt.Sprintf("port: %d\ntouch: [\".env\"]\nenv:\n  PORT: \"%d\"\n  HASURA_URL: http://localhost:1\n%s", port, port, smokeExtra)), 0o644)
	if basic != "" {
		os.WriteFile(filepath.Join(src, "basic_test", "basic.yaml"), []byte(basic), 0o644)
	}

	gh := &fakeGH{tarball: makeTarball(sha, map[string]string{"Dockerfile": "FROM scratch\n", "main.go": "package main\n"})}
	e := &env{t: t, gh: gh, fake: fake, health: health, job: Job{RunID: 7, Repo: "org/svc", Number: 3, SHA: sha, Service: "svc"}}
	e.r = &Runner{SourcesDir: filepath.Join(dir, "sources"), Network: "vocal", Docker: bin, GH: gh,
		Log: slog.New(slog.NewTextHandler(io.Discard, nil)), RetryWait: 5 * time.Millisecond, StayUp: 5 * time.Millisecond}
	return e
}

func (e *env) set(name, content string) {
	os.WriteFile(filepath.Join(e.fake, name), []byte(content), 0o644)
}

func (e *env) calls() string {
	b, _ := os.ReadFile(filepath.Join(e.fake, "calls.log"))
	return string(b)
}

func (e *env) run() ([]StageResult, error) {
	e.t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	res, err := e.r.Run(ctx, e.job, func(s StageResult) {})
	return res, err
}

func statuses(rs []StageResult) string {
	var out []string
	for _, r := range rs {
		out = append(out, r.Name+"="+r.Status)
	}
	return strings.Join(out, " ")
}

func TestAllStagesPass(t *testing.T) {
	e := newEnv(t, "", "- GET /health 200\n- request: GET /health\n  json: {status: healthy}\n- GET /secure 401\n")
	e.gh.files = []github.PRFile{{Filename: "pandora-test/feat-test/new-thing.yaml", Status: "added"}, {Filename: "main.go", Status: "modified"}}
	e.gh.tarball = makeTarball(sha, map[string]string{"Dockerfile": "FROM scratch\n",
		"pandora-test/feat-test/new-thing.yaml": "- GET /new 200\n- request: GET /new\n  json: {feature: \"on\", count: 3}\n  contains: feature\n"})
	res, err := e.run()
	if err != nil || statuses(res) != "smoke=passed basic=passed feature=passed" {
		t.Fatalf("%v %v", statuses(res), err)
	}
	if !strings.Contains(res[0].Detail, "healthy at /health") || res[1].Detail != "3 checks passed" || res[2].Detail != "2 checks passed" {
		t.Fatalf("details: %+v", res)
	}
	calls := e.calls()
	// what Pandora decides about the container: network, limits, only the env from smoke.yaml, no ports or mounts
	for _, want := range []string{"--network vocal", "--memory 2g", "--cpus 2", "--pids-limit 512", "no-new-privileges", "-e PORT=", "-e HASURA_URL=http://localhost:1", "pandora.run=7"} {
		if !strings.Contains(calls, want) {
			t.Fatalf("docker run is missing %q:\n%s", want, calls)
		}
	}
	for _, bad := range []string{" -p ", "--privileged", " -v ", "--volume", "--network host", "--mount"} {
		if strings.Contains(calls, bad) {
			t.Fatalf("docker run must never use %q:\n%s", bad, calls)
		}
	}
	// always cleaned up
	if !strings.Contains(calls, "rm -f pandora-test-7-svc") || !strings.Contains(calls, "rmi -f pandora-test-7:abcdef0") {
		t.Fatalf("cleanup missing:\n%s", calls)
	}
}

func TestBuildContextIsTheRepoRootWithTouchedFiles(t *testing.T) {
	e := newEnv(t, "", "- GET /health 200\n")
	if _, err := e.run(); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(filepath.Join(e.fake, "context.tar"))
	tr := tar.NewReader(bytes.NewReader(b))
	var names []string
	var env0 int64 = -1
	for {
		h, err := tr.Next()
		if err != nil {
			break
		}
		names = append(names, h.Name)
		if h.Name == ".env" {
			env0 = h.Size
		}
	}
	got := strings.Join(names, ",")
	if !strings.Contains(got, "Dockerfile") || !strings.Contains(got, "main.go") || strings.Contains(got, "org-svc-") || env0 != 0 {
		t.Fatalf("context must be the repo root (no top-level folder) plus an empty .env: %v (env size %d)", names, env0)
	}
	if !strings.Contains(e.calls(), "build --progress=plain") || !strings.Contains(e.calls(), "-f Dockerfile -") {
		t.Fatalf("build command:\n%s", e.calls())
	}
}

func TestNoFeatureFileMeansFeatureSkipped(t *testing.T) {
	e := newEnv(t, "", "- GET /health 200\n")
	e.gh.files = []github.PRFile{{Filename: "main.go", Status: "modified"}, {Filename: "pandora-test/feat-test/_template.yaml", Status: "modified"}}
	e.gh.tarball = makeTarball(sha, map[string]string{"Dockerfile": "x", "pandora-test/feat-test/_template.yaml": "# - GET /x 200\n"})
	res, err := e.run()
	if err != nil || statuses(res) != "smoke=passed basic=passed feature=skipped" || !strings.Contains(res[2].Detail, "no feature tests") {
		t.Fatalf("%v %+v %v", statuses(res), res, err)
	}
}

func TestOnlyFilesThisPRChangedRun(t *testing.T) {
	e := newEnv(t, "", "- GET /health 200\n")
	e.gh.files = []github.PRFile{{Filename: "pandora-test/feat-test/mine.yaml", Status: "added"}, {Filename: "pandora-test/feat-test/deleted.yaml", Status: "removed"}}
	e.gh.tarball = makeTarball(sha, map[string]string{"Dockerfile": "x",
		"pandora-test/feat-test/mine.yaml":     "- GET /new 200\n",
		"pandora-test/feat-test/older-pr.yaml": "- GET /does-not-exist-anymore 200\n", // merged earlier: must NOT run
		"pandora-test/feat-test/deleted.yaml":  "- GET /nope 200\n"})
	res, err := e.run()
	if err != nil || statuses(res) != "smoke=passed basic=passed feature=passed" || res[2].Detail != "1 check passed" {
		t.Fatalf("%v %+v %v", statuses(res), res, err)
	}
}

func TestFailedFeatureCheckShowsWhy(t *testing.T) {
	e := newEnv(t, "", "- GET /health 200\n")
	e.gh.files = []github.PRFile{{Filename: "pandora-test/feat-test/f.yaml", Status: "added"}}
	e.gh.tarball = makeTarball(sha, map[string]string{"Dockerfile": "x", "pandora-test/feat-test/f.yaml": "- GET /new 404\n- request: GET /new\n  json: {count: 99}\n"})
	res, err := e.run()
	if err != nil || statuses(res) != "smoke=passed basic=passed feature=failed" {
		t.Fatalf("%v %v", statuses(res), err)
	}
	d := res[2].Detail
	if !strings.Contains(d, "2 of 2 checks failed") || !strings.Contains(d, "f.yaml: GET /new: expected status 404, got 200") || !strings.Contains(d, `json "count": expected 99, got 3`) {
		t.Fatalf("detail: %s", d)
	}
	// each failing check was retried once before counting
}

func TestMalformedFeatureFileFailsClearly(t *testing.T) {
	e := newEnv(t, "", "- GET /health 200\n")
	e.gh.files = []github.PRFile{{Filename: "pandora-test/feat-test/bad.yaml", Status: "added"}}
	e.gh.tarball = makeTarball(sha, map[string]string{"Dockerfile": "x", "pandora-test/feat-test/bad.yaml": "- GET http://citadel:8080/secret 200\n"})
	res, _ := e.run()
	if statuses(res) != "smoke=passed basic=passed feature=failed" || !strings.Contains(res[2].Detail, "full URLs are not allowed") {
		t.Fatalf("a feature test must not be able to call other hosts: %+v", res)
	}
}

func TestBasicFailureStopsTheLine(t *testing.T) {
	e := newEnv(t, "", "- GET /health 200\n- GET /missing 200\n")
	e.gh.files = []github.PRFile{{Filename: "pandora-test/feat-test/f.yaml", Status: "added"}}
	res, err := e.run()
	if err != nil || statuses(res) != "smoke=passed basic=failed feature=skipped" || !strings.Contains(res[1].Detail, "GET /missing: expected status 200, got 404") {
		t.Fatalf("%v %+v %v", statuses(res), res, err)
	}
	if !strings.Contains(res[2].Detail, "basic checks failed") {
		t.Fatalf("detail: %q", res[2].Detail)
	}
}

func TestBuildFailureIsTheLastWord(t *testing.T) {
	e := newEnv(t, "", "- GET /health 200\n")
	e.set("build_fail", "#8 ERROR: process \"/bin/sh -c go build\" did not complete successfully: exit code: 1\nmain.go:3: undefined: foo\n")
	res, err := e.run()
	if err != nil || statuses(res) != "smoke=failed basic=skipped feature=skipped" || !strings.Contains(res[0].Detail, "undefined: foo") {
		t.Fatalf("%v %+v %v", statuses(res), res, err)
	}
	if strings.Contains(e.calls(), "run -d") {
		t.Fatal("nothing must be started after a failed build")
	}
	if e.gh.downloads != 1 {
		t.Fatalf("a real compile error is not retried: %d downloads", e.gh.downloads)
	}
}

func TestTransientBuildErrorIsRetriedOnce(t *testing.T) {
	e := newEnv(t, "", "- GET /health 200\n")
	e.set("build_fail_1", "ERROR: failed to solve: golang:1.25: dial tcp: lookup registry-1.docker.io: no such host\n")
	res, err := e.run()
	if err != nil || statuses(res) != "smoke=passed basic=passed feature=skipped" || e.gh.downloads != 2 {
		t.Fatalf("a network blip must be retried: %v %v downloads=%d", statuses(res), err, e.gh.downloads)
	}
	// a registry that stays down says nothing about the PR: infrastructure error, not a failure
	e2 := newEnv(t, "", "- GET /health 200\n")
	e2.set("build_fail", "ERROR: toomanyrequests: You have reached your pull rate limit\n")
	res, err = e2.run()
	var ie *InfraError
	if res != nil || !errors.As(err, &ie) || !strings.Contains(err.Error(), "says nothing about the PR") {
		t.Fatalf("want an InfraError, got %v %v", res, err)
	}
}

func TestMissingDockerfileIsAFailureNotAnInfraError(t *testing.T) {
	e := newEnv(t, "", "- GET /health 200\n")
	e.gh.tarball = makeTarball(sha, map[string]string{"main.go": "package main"})
	res, err := e.run()
	if err != nil || statuses(res) != "smoke=failed basic=skipped feature=skipped" || !strings.Contains(res[0].Detail, "Dockerfile not found in the repository") {
		t.Fatalf("%v %+v %v", statuses(res), res, err)
	}
}

func TestContainerThatDiesAtStartup(t *testing.T) {
	e := newEnv(t, "", "- GET /health 200\n")
	e.set("running", "false")
	e.set("logs", "panic: HASURA_URL is required\n")
	res, err := e.run()
	if err != nil || statuses(res) != "smoke=failed basic=skipped feature=skipped" ||
		!strings.Contains(res[0].Detail, "stopped during startup") || !strings.Contains(res[0].Detail, "HASURA_URL is required") {
		t.Fatalf("%v %+v %v", statuses(res), res, err)
	}
}

func TestInfraProblemsAreNotPRFailures(t *testing.T) {
	var ie *InfraError
	// docker missing
	e := newEnv(t, "", "- GET /health 200\n")
	e.r.Docker = "/nonexistent/docker"
	if res, err := e.run(); res != nil || !errors.As(err, &ie) {
		t.Fatalf("docker missing: %v %v", res, err)
	}
	// GitHub cannot serve the code
	e = newEnv(t, "", "- GET /health 200\n")
	e.gh.tarballErr = errors.New("502 bad gateway")
	if res, err := e.run(); res != nil || !errors.As(err, &ie) || !strings.Contains(err.Error(), "could not download") {
		t.Fatalf("download: %v %v", res, err)
	}
	// the archive is for another commit than the one approved
	e = newEnv(t, "", "- GET /health 200\n")
	e.gh.tarball = makeTarball("1111111111111111111111111111111111111111", map[string]string{"Dockerfile": "x"})
	if res, _ := e.run(); statuses(res) != "smoke=failed basic=skipped feature=skipped" || !strings.Contains(res[0].Detail, "archive is for commit") {
		t.Fatalf("wrong commit must never be tested as the right one: %+v", res)
	}
	// a broken definition on our side
	e = newEnv(t, "", "- GET /health 200\n")
	os.WriteFile(filepath.Join(e.r.SourcesDir, "svc", "smoke_test", "smoke.yaml"), []byte("port: 0\n"), 0o644)
	if res, err := e.run(); res != nil || !errors.As(err, &ie) || !strings.Contains(err.Error(), "port is required") {
		t.Fatalf("broken smoke.yaml: %v %v", res, err)
	}
}

func TestRepoWithoutDefinitionsIsSkipped(t *testing.T) {
	e := newEnv(t, "", "")
	e.job.Service = "other-repo"
	res, err := e.run()
	if err != nil || statuses(res) != "smoke=skipped basic=skipped feature=skipped" || !strings.Contains(res[0].Detail, "no test definitions") {
		t.Fatalf("%v %v", statuses(res), err)
	}
	if e.calls() != "" {
		t.Fatalf("docker must not be touched for an unconfigured repo:\n%s", e.calls())
	}
}

func TestCancellationStopsAndCleansUp(t *testing.T) {
	e := newEnv(t, "", "- GET /health 200\n")
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := e.r.Run(ctx, e.job, nil); err == nil {
		t.Fatal("a cancelled run must not report success")
	}
	if !strings.Contains(e.calls(), "rm -f pandora-test-7-svc") {
		t.Fatal("a cancelled run must still clean up")
	}
}

func TestProgressIsReported(t *testing.T) {
	e := newEnv(t, "", "- GET /health 200\n")
	var seen []string
	_, err := e.r.Run(context.Background(), e.job, func(s StageResult) { seen = append(seen, s.Name+":"+s.Status) })
	want := "smoke:running smoke:passed basic:running basic:passed feature:running feature:skipped"
	if err != nil || strings.Join(seen, " ") != want {
		t.Fatalf("progress: %v (want %s) %v", seen, want, err)
	}
	_ = model.StagePassed
}

func TestChecksSafety(t *testing.T) {
	// redirects are never followed: a service cannot bounce a check to another host
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.Write([]byte("secret")) }))
	defer other.Close()
	svc := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { http.Redirect(w, r, other.URL, 302) }))
	defer svc.Close()
	cs, _ := ParseChecks([]byte("- GET /go 200\n"))
	if detail, ok := runChecks(context.Background(), svc.URL, cs, time.Millisecond); ok || !strings.Contains(detail, "got 302") {
		t.Fatalf("redirect: %v %s", ok, detail)
	}
	// a path can never change the host
	u, _ := url.Parse(svc.URL)
	for _, p := range []string{"//evil.com/x", "/ok@evil.com", "http://evil.com/", "/a b", "evil"} {
		if p == "/ok@evil.com" {
			continue // an "@" inside a path is just part of the path
		}
		if _, err := ParseChecks([]byte("- GET " + p + " 200\n")); err == nil {
			t.Fatalf("path %q must be rejected", p)
		}
	}
	_ = u
	for _, bad := range []string{"- FETCH /x", "- GET", "- GET /x abc", "- {request: GET /x, headers: {Host: evil.com}}", "- {request: GET /x, status: 999}", "- {}"} {
		if _, err := ParseChecks([]byte(bad)); err == nil {
			t.Fatalf("%q must be rejected", bad)
		}
	}
	// templates and empty files hold no checks
	if cs, err := ParseChecks([]byte("# - GET /x 200\n")); err != nil || len(cs) != 0 {
		t.Fatalf("template: %v %v", cs, err)
	}
	// the long form
	cs, err := ParseChecks([]byte("- name: create\n  request: post /items\n  body: '{\"a\":1}'\n  headers: {Content-Type: application/json}\n  status: 201\n"))
	if err != nil || cs[0].Method != "POST" || cs[0].Status != 201 || cs[0].Name != "create" {
		t.Fatalf("%+v %v", cs, err)
	}
}

func TestRetryOnceFixesAFlakyCheck(t *testing.T) {
	calls := 0
	svc := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		if calls == 1 {
			w.WriteHeader(503)
		}
	}))
	defer svc.Close()
	cs, _ := ParseChecks([]byte("- GET /x 200\n"))
	if detail, ok := runChecks(context.Background(), svc.URL, cs, time.Millisecond); !ok || calls != 2 {
		t.Fatalf("flaky check: ok=%v calls=%d %s", ok, calls, detail)
	}
}

func TestRepackRules(t *testing.T) {
	var dst bytes.Buffer
	if _, err := repackTarball(bytes.NewReader(makeTarball(sha, map[string]string{"Dockerfile": "x"})), &dst, repackOpts{WantSHA: "2222222222222222222222222222222222222222", Dockerfile: "Dockerfile"}); err == nil || !strings.Contains(err.Error(), "archive is for commit") {
		t.Fatalf("commit mismatch: %v", err)
	}
	if _, err := repackTarball(bytes.NewReader([]byte("not gzip")), &dst, repackOpts{Dockerfile: "Dockerfile"}); err == nil {
		t.Fatal("garbage must fail")
	}
	// a path that climbs out of the build context
	var buf bytes.Buffer
	zw := gzip.NewWriter(&buf)
	tw := tar.NewWriter(zw)
	tw.WriteHeader(&tar.Header{Typeflag: tar.TypeReg, Name: "root/../../etc/passwd", Mode: 0o644, Size: 1})
	tw.Write([]byte("x"))
	tw.Close()
	zw.Close()
	if _, err := repackTarball(&buf, &dst, repackOpts{Dockerfile: "Dockerfile"}); err == nil || !strings.Contains(err.Error(), "unsafe path") {
		t.Fatalf("path traversal: %v", err)
	}
	for _, p := range []string{"pandora-test/feat-test/a.yaml", "pandora-test/feat-test/b.yml"} {
		if !IsFeatureFile(p) {
			t.Fatalf("%s should be a feature file", p)
		}
	}
	for _, p := range []string{"pandora-test/feat-test/_template.yaml", "pandora-test/feat-test/sub/a.yaml", "pandora-test/feat-test/a.txt", "other/a.yaml"} {
		if IsFeatureFile(p) {
			t.Fatalf("%s must not be a feature file", p)
		}
	}
}

func TestDefinitionValidation(t *testing.T) {
	dir := t.TempDir()
	write := func(svc, body string) {
		os.MkdirAll(filepath.Join(dir, svc, "smoke_test"), 0o755)
		os.WriteFile(filepath.Join(dir, svc, "smoke_test", "smoke.yaml"), []byte(body), 0o644)
	}
	write("ok", "port: 8747\n")
	d, err := LoadDefinition(dir, "ok")
	if err != nil || d.Smoke.Dockerfile != "Dockerfile" || d.Smoke.Health != "/health" || d.Smoke.startup != 90*time.Second {
		t.Fatalf("defaults: %+v %v", d, err)
	}
	for name, body := range map[string]string{
		"nodockerfile": "port: 1\ndockerfile: ../Dockerfile\n", "abspath": "port: 1\ndockerfile: /etc/x\n", "badtouch": "port: 1\ntouch: ['../x']\n",
		"badenv": "port: 1\nenv: {'A B': c}\n", "badhealth": "port: 1\nhealth: http://x/\n", "badtimeout": "port: 1\nstartup_timeout: 5h\n", "noport": "health: /h\n",
	} {
		write(name, body)
		if _, err := LoadDefinition(dir, name); err == nil {
			t.Fatalf("%s must be rejected", name)
		}
	}
	if d, err := LoadDefinition(dir, "absent"); d != nil || err != nil {
		t.Fatalf("unknown service must be skipped: %v %v", d, err)
	}
	if d, err := LoadDefinition(dir, "../etc"); d != nil || err != nil {
		t.Fatalf("a service name cannot be a path: %v %v", d, err)
	}
}
