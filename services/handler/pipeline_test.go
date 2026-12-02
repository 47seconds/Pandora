package handler_test

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"vocallabs.com/pandora/services/model"
	"vocallabs.com/pandora/services/runner"
	"vocallabs.com/pandora/services/store"
)

// fakeTester stands in for the Docker runner: it can pass, fail, error, or block until cancelled.
type fakeTester struct {
	mu         sync.Mutex
	jobs       []runner.Job
	results    []runner.StageResult
	err        error
	block      chan struct{}
	running    int
	maxRunning int
	cancelled  int
}

func allPass() []runner.StageResult {
	return []runner.StageResult{
		{Name: "smoke", Status: "passed", Detail: "built in 12s, healthy at /health", Duration: 12 * time.Second},
		{Name: "basic", Status: "passed", Detail: "1 check passed", Duration: time.Second},
		{Name: "feature", Status: "skipped", Detail: "no feature tests in this PR"},
	}
}

func (f *fakeTester) Run(ctx context.Context, j runner.Job, progress func(runner.StageResult)) ([]runner.StageResult, error) {
	f.mu.Lock()
	f.jobs = append(f.jobs, j)
	f.running++
	if f.running > f.maxRunning {
		f.maxRunning = f.running
	}
	block := f.block
	f.mu.Unlock()
	defer func() { f.mu.Lock(); f.running--; f.mu.Unlock() }()

	progress(runner.StageResult{Name: "smoke", Status: "running"})
	if block != nil {
		select {
		case <-block:
		case <-ctx.Done():
			f.mu.Lock()
			f.cancelled++
			f.mu.Unlock()
			return nil, ctx.Err()
		}
	}
	res := f.results
	if res == nil && f.err == nil {
		res = allPass()
	}
	for _, r := range res {
		progress(r)
	}
	return res, f.err
}

func (f *fakeTester) jobCount() int { f.mu.Lock(); defer f.mu.Unlock(); return len(f.jobs) }

// pipeline opens PR #7 by alice (reviewer bob) with a description that matches, so the AI passes it.
func pipeline(t *testing.T, ft *fakeTester) (*testApp, int, int) {
	t.Helper()
	a := newApp(t, nil, false)
	a.svc.SetTester(ft)
	postEvent(t, a, "pull_request", pr{action: "opened", sha: "aaa111", body: "add hello", author: "alice", reviewers: []string{"bob"}}.event(), true)
	a.svc.Wait()
	prs, _ := a.st.ListPRs(context.Background(), store.PRFilter{})
	return a, int(prs[0].ID), int(prs[0].LatestRun.ID)
}

func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	for i := 0; i < 400; i++ {
		if cond() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", what)
}

func stagesOf(t *testing.T, a *testApp, prID int) map[string]string {
	t.Helper()
	ss, _ := a.st.ListStages(context.Background(), int64(prID))
	m := map[string]string{}
	for _, s := range ss {
		m[s.Name] = s.Status
	}
	return m
}

func lastComment(a *testApp) string { return a.gh.bodies[len(a.gh.bodies)-1] }

func TestAIPassStartsTestsAndTheyPass(t *testing.T) {
	ft := &fakeTester{}
	a, prID, runID := pipeline(t, ft)
	if st := runStatus(t, a, runID); st != model.StatusTestsPassed {
		t.Fatalf("status: %s", st)
	}
	if ft.jobCount() != 1 || ft.jobs[0].Service != "repo" || ft.jobs[0].Repo != "org/repo" || ft.jobs[0].SHA != "aaa111" || ft.jobs[0].Number != 7 {
		t.Fatalf("job: %+v", ft.jobs)
	}
	if m := stagesOf(t, a, prID); m["smoke"] != "passed" || m["basic"] != "passed" || m["feature"] != "skipped" {
		t.Fatalf("stages: %v", m)
	}
	if len(a.gh.closed) != 0 {
		t.Fatal("passing tests must leave the PR as it is")
	}
	var tests []string
	for _, b := range a.gh.bodies {
		if strings.Contains(b, "pandora-tests") {
			tests = append(tests, b)
		}
	}
	if len(tests) < 2 || !strings.Contains(tests[0], "tests running") || !strings.Contains(lastComment(a)+strings.Join(tests, ""), "Pandora tests passed") {
		t.Fatalf("comments: %v", tests)
	}
}

func TestHumanApprovalAlsoStartsTests(t *testing.T) {
	ft := &fakeTester{}
	a, prID, runID := needsHuman(t, "alice", "bob")
	a.svc.SetTester(ft)
	boss := signIn(t, a, "boss")
	bob := signIn(t, a, "bob")
	approveUser(t, a, boss, bob)
	if ft.jobCount() != 0 {
		t.Fatal("no tests while waiting for the human")
	}
	if code, m := decideCall(t, a, bob, prID, map[string]any{"run_id": runID, "decision": "approve"}); code != 200 {
		t.Fatalf("approve: %d %v", code, m)
	}
	a.svc.Wait()
	if st := runStatus(t, a, runID); st != model.StatusTestsPassed || ft.jobCount() != 1 {
		t.Fatalf("after approval: %s jobs=%d", st, ft.jobCount())
	}
}

func TestFailedTestsClosePRAsPandora(t *testing.T) {
	ft := &fakeTester{results: []runner.StageResult{
		{Name: "smoke", Status: "passed", Detail: "ok"},
		{Name: "basic", Status: "failed", Detail: "1 of 2 checks failed\n✗ GET /health: expected status 200, got 500: boom"},
		{Name: "feature", Status: "skipped", Detail: "not run: basic checks failed"}}}
	a, prID, runID := pipeline(t, ft)
	if st := runStatus(t, a, runID); st != model.StatusTestsFailed {
		t.Fatalf("status: %s", st)
	}
	if len(a.gh.closed) != 1 || !strings.HasSuffix(a.gh.closed[0], "/pulls/7") {
		t.Fatalf("the PR must be closed: %v", a.gh.closed)
	}
	c := lastComment(a)
	if !strings.Contains(c, "Pandora tests failed") || !strings.Contains(c, "Closed by Pandora") || !strings.Contains(c, "GET /health: expected status 200, got 500") || strings.Contains(c, "@Pandora") {
		t.Fatalf("comment: %s", c)
	}
	ds, _ := a.st.ListDecisions(context.Background(), int64(prID))
	if len(ds) != 1 || ds[0].ActorLogin != "Pandora" || ds[0].Stage != "tests" || ds[0].Decision != "rejected" || !strings.Contains(ds[0].Reason, "basic tests failed") {
		t.Fatalf("audit: %+v", ds)
	}
	// GitHub's own "closed" webhook follows: it must not rewrite the outcome
	postEvent(t, a, "pull_request", pr{action: "closed", sha: "aaa111", author: "alice", state: "closed"}.event(), true)
	if st := runStatus(t, a, runID); st != model.StatusTestsFailed {
		t.Fatalf("closed webhook rewrote the result: %s", st)
	}
	got, _ := a.st.GetPR(context.Background(), int64(prID))
	if got.State != "closed" {
		t.Fatalf("pr: %s", got.State)
	}
	// if GitHub refuses the close, the comment says so and the failure is still recorded
	ft2 := &fakeTester{results: ft.results}
	a2 := newApp(t, nil, false)
	a2.svc.SetTester(ft2)
	a2.gh.mu.Lock()
	a2.gh.failClose = true
	a2.gh.mu.Unlock()
	postEvent(t, a2, "pull_request", pr{action: "opened", sha: "aaa111", body: "add hello", author: "alice"}.event(), true)
	a2.svc.Wait()
	if !strings.Contains(lastComment(a2), "still open") || len(a2.gh.closed) != 0 {
		t.Fatalf("close refused: %s", lastComment(a2))
	}
}

func TestInfraErrorLeavesThePROpenAndCanBeRetried(t *testing.T) {
	ft := &fakeTester{err: errors.New("cannot talk to the Docker daemon")}
	a, prID, runID := pipeline(t, ft)
	if st := runStatus(t, a, runID); st != model.StatusTestError {
		t.Fatalf("status: %s", st)
	}
	if len(a.gh.closed) != 0 {
		t.Fatal("our own breakage must never close a PR")
	}
	c := lastComment(a)
	if !strings.Contains(c, "could not run") || !strings.Contains(c, "Docker daemon") || !strings.Contains(c, "left open") {
		t.Fatalf("comment: %s", c)
	}
	got, _ := a.st.GetPR(context.Background(), int64(prID))
	if got.State != "open" {
		t.Fatalf("pr: %s", got.State)
	}
	// once Docker is back, reopening (or a repeated delivery) re-runs the pipeline for the same commit
	ft.mu.Lock()
	ft.err = nil
	ft.mu.Unlock()
	postEvent(t, a, "pull_request", pr{action: "reopened", sha: "aaa111", body: "add hello", author: "alice", reviewers: []string{"bob"}}.event(), true)
	a.svc.Wait()
	if st := runStatus(t, a, runID); st != model.StatusTestsPassed {
		t.Fatalf("retry: %s", st)
	}
}

func TestNewCommitCancelsRunningTestsAndRestarts(t *testing.T) {
	ft := &fakeTester{block: make(chan struct{})}
	a := newApp(t, nil, false)
	a.svc.SetTester(ft)
	postEvent(t, a, "pull_request", pr{action: "opened", sha: "aaa111", body: "add hello", author: "alice"}.event(), true)
	waitFor(t, "tests to start", func() bool { return ft.jobCount() == 1 })
	prs, _ := a.st.ListPRs(context.Background(), store.PRFilter{})
	first := prs[0].LatestRun.ID
	if prs[0].LatestRun.Status != model.StatusTesting {
		t.Fatalf("status: %s", prs[0].LatestRun.Status)
	}

	a.gh.mu.Lock()
	a.gh.head = "bbb222"
	a.gh.mu.Unlock()
	close(ft.block) // later runs pass instantly; the first is cancelled before it can
	postEvent(t, a, "pull_request", pr{action: "synchronize", sha: "bbb222", body: "add hello", author: "alice"}.event(), true)
	a.svc.Wait()
	if st := runStatus(t, a, int(first)); st != model.StatusSuperseded {
		t.Fatalf("old run: %s", st)
	}
	prs, _ = a.st.ListPRs(context.Background(), store.PRFilter{})
	if prs[0].LatestRun.SHA != "bbb222" || prs[0].LatestRun.Status != model.StatusTestsPassed {
		t.Fatalf("new run: %+v", prs[0].LatestRun)
	}
	if len(a.gh.closed) != 0 {
		t.Fatal("a cancelled run must never close the PR")
	}
}

func TestOnlyOneTestRunAtATime(t *testing.T) {
	ft := &fakeTester{block: make(chan struct{})}
	a := newApp(t, nil, false)
	a.svc.SetTester(ft)
	for _, n := range []int{7, 8, 9} { // three PRs pass AI review at once
		postEvent(t, a, "pull_request", pr{action: "opened", number: n, sha: "aaa111", body: "add hello", author: "alice"}.event(), true)
	}
	waitFor(t, "the first test run", func() bool { return ft.jobCount() >= 1 })
	time.Sleep(150 * time.Millisecond) // give the others every chance to (wrongly) start
	if ft.jobCount() != 1 {
		t.Fatalf("the other PRs must wait their turn: %d started", ft.jobCount())
	}
	prs, _ := a.st.ListPRs(context.Background(), store.PRFilter{})
	testing := 0
	for _, p := range prs {
		if p.LatestRun.Status == model.StatusTesting {
			testing++
		}
	}
	if testing != 3 {
		t.Fatalf("all three show as testing (one running, two queued): %d", testing)
	}
	close(ft.block)
	a.svc.Wait()
	ft.mu.Lock()
	defer ft.mu.Unlock()
	if ft.maxRunning != 1 || len(ft.jobs) != 3 {
		t.Fatalf("maxRunning=%d jobs=%d", ft.maxRunning, len(ft.jobs))
	}
}

func TestSkippedTestsStillWaitForTheReviewer(t *testing.T) {
	ft := &fakeTester{results: []runner.StageResult{
		{Name: "smoke", Status: "skipped", Detail: "no test definitions for this repository (sources/repo is not set up)"},
		{Name: "basic", Status: "skipped", Detail: "skipped"}, {Name: "feature", Status: "skipped", Detail: "skipped"}}}
	a, _, runID := pipeline(t, ft)
	if st := runStatus(t, a, runID); st != model.StatusTestsPassed {
		t.Fatalf("a repo without tests is not failed: %s", st)
	}
	if c := lastComment(a); !strings.Contains(c, "tests skipped") || !strings.Contains(c, "No test definitions") {
		t.Fatalf("comment: %s", c)
	}
}

// ---- the final decision

func TestFinalApprovalMergesThePR(t *testing.T) {
	a, prID, runID := pipeline(t, &fakeTester{})
	boss := signIn(t, a, "boss")
	bob, alice := signIn(t, a, "bob"), signIn(t, a, "alice")
	approveUser(t, a, boss, bob)
	approveUser(t, a, boss, alice)

	// who may decide, and what the page is told
	for who, c := range map[string]*http.Client{"author": alice, "admin who is not a reviewer": boss} {
		if code, _ := decideCall(t, a, c, prID, map[string]any{"run_id": runID, "decision": "approve"}); code != 403 {
			t.Fatalf("%s: %d", who, code)
		}
	}
	_, b := call(t, bob, "GET", a.url+"/api/v1/prs/"+itoa(prID), nil)
	m := asMap(b)
	if m["can_decide"] != true || m["decide_stage"] != "final" || len(m["stages"].([]any)) != 3 {
		t.Fatalf("page data: can=%v stage=%v stages=%v", m["can_decide"], m["decide_stage"], m["stages"])
	}

	if code, r := decideCall(t, a, bob, prID, map[string]any{"run_id": runID, "decision": "approve"}); code != 200 {
		t.Fatalf("approve: %d %v", code, r)
	}
	if len(a.gh.merges) != 1 || a.gh.merges[0] != "aaa111 merge" {
		t.Fatalf("merge must name the approved commit: %v", a.gh.merges)
	}
	if st := runStatus(t, a, runID); st != model.StatusApproved {
		t.Fatalf("status: %s", st)
	}
	got, _ := a.st.GetPR(context.Background(), int64(prID))
	if got.State != "closed" || !got.Merged {
		t.Fatalf("pr: %s merged=%v", got.State, got.Merged)
	}
	if c := lastComment(a); !strings.Contains(c, "Approved and merged by @bob") {
		t.Fatalf("comment: %s", c)
	}
	ds, _ := a.st.ListDecisions(context.Background(), int64(prID))
	if len(ds) != 1 || ds[0].Stage != "final" || ds[0].Decision != "approved" || ds[0].ActorLogin != "bob" {
		t.Fatalf("audit: %+v", ds)
	}
	// GitHub's "closed (merged)" webhook follows and must not erase the approval
	postEvent(t, a, "pull_request", pr{action: "closed", sha: "aaa111", author: "alice", state: "closed", merged: true}.event(), true)
	if st := runStatus(t, a, runID); st != model.StatusApproved {
		t.Fatalf("closed webhook rewrote the approval: %s", st)
	}
	if code, _ := decideCall(t, a, bob, prID, map[string]any{"run_id": runID, "decision": "approve"}); code != 409 {
		t.Fatalf("a second approval: %d", code)
	}
}

func TestMergeRefusedTellsYouToOpenGitHubAndCanBeRetried(t *testing.T) {
	a, prID, runID := pipeline(t, &fakeTester{})
	boss := signIn(t, a, "boss")
	bob := signIn(t, a, "bob")
	approveUser(t, a, boss, bob)

	for _, status := range []int{405, 409} { // not mergeable (conflicts, required checks), or the branch moved
		a.gh.mu.Lock()
		a.gh.mergeStatus = status
		a.gh.mu.Unlock()
		code, m := decideCall(t, a, bob, prID, map[string]any{"run_id": runID, "decision": "approve"})
		if code != 409 || m["open_on_github"] != true || !strings.Contains(m["error"].(string), "Open it on GitHub") || !strings.Contains(m["error"].(string), "not mergeable") {
			t.Fatalf("%d: %d %v", status, code, m)
		}
		if st := runStatus(t, a, runID); st != model.StatusTestsPassed {
			t.Fatalf("a refused merge must leave the run awaiting a decision: %s", st)
		}
		if ds, _ := a.st.ListDecisions(context.Background(), int64(prID)); len(ds) != 0 {
			t.Fatalf("no audit row for a merge that did not happen: %+v", ds)
		}
	}
	// no permission to merge: say what to fix
	a.gh.mu.Lock()
	a.gh.mergeStatus = 403
	a.gh.mu.Unlock()
	if code, m := decideCall(t, a, bob, prID, map[string]any{"run_id": runID, "decision": "approve"}); code != 502 || !strings.Contains(m["error"].(string), "Contents: Read & write") {
		t.Fatalf("403: %d %v", code, m)
	}
	// resolved on GitHub: retry works
	a.gh.mu.Lock()
	a.gh.mergeStatus = 0
	a.gh.mu.Unlock()
	if code, _ := decideCall(t, a, bob, prID, map[string]any{"run_id": runID, "decision": "approve"}); code != 200 {
		t.Fatalf("retry: %d", code)
	}
}

func TestFinalRejectClosesPR(t *testing.T) {
	a, prID, runID := pipeline(t, &fakeTester{})
	boss := signIn(t, a, "boss")
	bob := signIn(t, a, "bob")
	approveUser(t, a, boss, bob)
	if code, _ := decideCall(t, a, bob, prID, map[string]any{"run_id": runID, "decision": "reject", "reason": ""}); code != 400 {
		t.Fatalf("reason required: %d", code)
	}
	if code, _ := decideCall(t, a, bob, prID, map[string]any{"run_id": runID, "decision": "reject", "reason": "Not the approach we want."}); code != 200 {
		t.Fatalf("reject: %d", code)
	}
	if len(a.gh.closed) != 1 || len(a.gh.merges) != 0 {
		t.Fatalf("closed=%v merges=%v", a.gh.closed, a.gh.merges)
	}
	if st := runStatus(t, a, runID); st != model.StatusRejected {
		t.Fatalf("status: %s", st)
	}
	if c := lastComment(a); !strings.Contains(c, "Rejected by @bob") || !strings.Contains(c, "Not the approach we want.") {
		t.Fatalf("comment: %s", c)
	}
}

func TestStaleFinalDecisionIsRefused(t *testing.T) {
	a, prID, runID := pipeline(t, &fakeTester{})
	boss := signIn(t, a, "boss")
	bob := signIn(t, a, "bob")
	approveUser(t, a, boss, bob)
	// the author pushes again while the reviewer has the old page open
	a.gh.mu.Lock()
	a.gh.head = "bbb222"
	a.gh.mu.Unlock()
	postEvent(t, a, "pull_request", pr{action: "synchronize", sha: "bbb222", body: "add hello", author: "alice", reviewers: []string{"bob"}}.event(), true)
	a.svc.Wait()
	if code, _ := decideCall(t, a, bob, prID, map[string]any{"run_id": runID, "decision": "approve"}); code != 409 {
		t.Fatalf("approving the old commit's tests must be refused: %d", code)
	}
	if len(a.gh.merges) != 0 {
		t.Fatal("nothing may be merged from a stale approval")
	}
}

func TestWithoutATesterRunsStayAtAIPassed(t *testing.T) {
	a := newApp(t, nil, false)
	postEvent(t, a, "pull_request", pr{action: "opened", sha: "aaa111", body: "add hello", author: "alice"}.event(), true)
	a.svc.Wait()
	prs, _ := a.st.ListPRs(context.Background(), store.PRFilter{})
	if prs[0].LatestRun.Status != model.StatusAIPassed {
		t.Fatalf("status: %s", prs[0].LatestRun.Status)
	}
}

func TestInterruptedTestsResumeAfterARestart(t *testing.T) {
	ft := &fakeTester{block: make(chan struct{})}
	a := newApp(t, nil, false)
	a.svc.SetTester(ft)
	postEvent(t, a, "pull_request", pr{action: "opened", sha: "aaa111", body: "add hello", author: "alice"}.event(), true)
	waitFor(t, "tests to start", func() bool { return ft.jobCount() == 1 })

	// "restart": a new service over the same database, as after a redeploy
	ft2 := &fakeTester{}
	svc2 := newServiceLike(t, a)
	svc2.SetTester(ft2)
	if err := svc2.Recover(context.Background()); err != nil {
		t.Fatal(err)
	}
	svc2.Wait()
	prs, _ := a.st.ListPRs(context.Background(), store.PRFilter{})
	if ft2.jobCount() != 1 || prs[0].LatestRun.Status != model.StatusTestsPassed {
		t.Fatalf("resume: jobs=%d status=%s", ft2.jobCount(), prs[0].LatestRun.Status)
	}
	close(ft.block)
}
