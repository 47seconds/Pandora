package service

import (
	"context"
	"fmt"
	"path"
	"strings"
	"time"

	"vocallabs.com/pandora/services/model"
	"vocallabs.com/pandora/services/runner"
)

const testsMarker = "<!-- pandora-tests -->"

// Tester runs a commit's tests (the Docker runner in production, a fake in unit tests).
type Tester interface {
	Run(ctx context.Context, j runner.Job, progress func(runner.StageResult)) ([]runner.StageResult, error)
}

// SetTester turns the test stage on. Without one, a run simply stays at ai_passed.
func (o *Service) SetTester(t Tester) { o.tester = t }

// startTests begins the tests for a run that has just reached ai_passed, whether the AI passed it or a human
// approved it. The database decides whether it may start (latest run, current commit, PR open), and only one
// test run executes at a time so UAT is not overloaded.
func (o *Service) startTests(runID int64) {
	if o.tester == nil {
		return
	}
	ok, err := o.store.StartTests(o.baseCtx, runID)
	if err != nil {
		o.log.Error("start tests", "run", runID, "err", err)
		return
	}
	if !ok {
		return
	}
	ctx, cancel := context.WithCancel(o.baseCtx)
	o.mu.Lock()
	o.cancels[runID] = cancel
	o.mu.Unlock()
	o.wg.Add(1)
	go func() {
		defer o.wg.Done()
		defer func() {
			cancel()
			o.mu.Lock()
			delete(o.cancels, runID)
			o.mu.Unlock()
		}()
		select { // wait for our turn; a new commit (cancel) or shutdown ends the wait
		case o.testSem <- struct{}{}:
			defer func() { <-o.testSem }()
		case <-ctx.Done():
			return
		}
		o.runTests(ctx, runID)
	}()
}

func (o *Service) runTests(ctx context.Context, runID int64) {
	log := o.log.With("run", runID)
	run, pr, err := o.store.GetRunWithPR(ctx, runID)
	if err != nil {
		log.Error("load run", "err", err)
		return
	}
	if run.Status != model.StatusTesting {
		return // superseded while waiting in the queue
	}
	tctx, cancel := context.WithTimeout(ctx, o.cfg.TestTimeout)
	defer cancel()

	o.commentTests(pr, run.SHA, nil, "running", "")
	progress := func(s runner.StageResult) {
		if err := o.store.SaveStage(o.baseCtx, runID, s.Name, s.Status, s.Detail, s.Duration.Milliseconds()); err != nil {
			log.Warn("save stage", "err", err)
		}
	}
	job := runner.Job{RunID: runID, Repo: pr.Repo, Number: pr.Number, SHA: run.SHA, Service: strings.ToLower(path.Base(pr.Repo))}
	results, err := o.tester.Run(tctx, job, progress)

	switch {
	case ctx.Err() != nil:
		return // superseded by a new commit, or shutting down (a restart resumes it)
	case err == nil && tctx.Err() == nil:
	default: // tests could not run: our problem, the PR stays open
		msg := "the tests did not finish within " + o.cfg.TestTimeout.String()
		if err != nil {
			msg = err.Error()
		}
		log.Error("tests could not run", "err", msg)
		if ok, _ := o.store.FinishTests(o.baseCtx, runID, model.StatusTestError, msg); ok {
			o.store.AddEvent(o.baseCtx, runID, "test_error", msg)
			o.commentTests(pr, run.SHA, results, "error", msg)
		}
		return
	}

	if failed := firstFailed(results); failed != nil {
		o.failTests(pr, run, results, failed)
		return
	}
	if ok, err := o.store.FinishTests(o.baseCtx, runID, model.StatusTestsPassed, ""); err != nil || !ok {
		return // superseded while the last stage ran
	}
	o.store.AddEvent(o.baseCtx, runID, "tests_passed", "")
	log.Info("tests passed", "sha", run.SHA)
	o.commentTests(pr, run.SHA, results, "passed", "")
}

func firstFailed(rs []runner.StageResult) *runner.StageResult {
	for i := range rs {
		if rs[i].Status == model.StageFailed {
			return &rs[i]
		}
	}
	return nil
}

// failTests records a real test failure, then closes the PR as "Pandora" and says why.
func (o *Service) failTests(pr *model.PR, run *model.Run, results []runner.StageResult, failed *runner.StageResult) {
	reason := fmt.Sprintf("%s tests failed: %s", failed.Name, firstLineOf(failed.Detail))
	if _, err := o.store.FailTests(o.baseCtx, run.ID, reason); err != nil {
		return // superseded meanwhile
	}
	o.store.AddEvent(o.baseCtx, run.ID, "tests_failed", reason)
	o.log.Info("tests failed", "run", run.ID, "stage", failed.Name)

	closed := true
	cctx, cancel := context.WithTimeout(o.baseCtx, 30*time.Second)
	defer cancel()
	if err := o.gh.ClosePR(cctx, pr.Repo, pr.Number); err != nil {
		closed = false
		o.log.Error("could not close the PR after failed tests", "run", run.ID, "err", err)
	} else if err := o.store.MarkPRClosed(o.baseCtx, pr.ID); err != nil {
		o.log.Error("mark closed", "pr", pr.ID, "err", err)
	}
	state := "failed"
	if !closed {
		state = "failed-open"
	}
	o.commentTests(pr, run.SHA, results, state, "")
}

func firstLineOf(s string) string {
	s = strings.TrimSpace(s)
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		s = s[:i]
	}
	if len(s) > 140 {
		s = s[:140] + "…"
	}
	return s
}

// commentTests posts or updates the one "Pandora tests" comment on the PR (best effort).
func (o *Service) commentTests(pr *model.PR, sha string, results []runner.StageResult, state, msg string) {
	ctx, cancel := context.WithTimeout(o.baseCtx, 30*time.Second)
	defer cancel()
	if err := o.gh.UpsertComment(ctx, pr.Repo, pr.Number, testsMarker, TestsComment(sha, results, state, msg)); err != nil {
		o.log.Warn("tests comment failed", "err", err)
	}
}

var stageTitles = map[string]string{model.StageSmoke: "Smoke (build and start)", model.StageBasic: "Basic", model.StageFeature: "Feature (this PR's tests)"}

// TestsComment renders the PR comment for a test run. state: running | passed | failed | failed-open | error.
func TestsComment(sha string, results []runner.StageResult, state, msg string) string {
	short := sha
	if len(short) > 7 {
		short = short[:7]
	}
	var b strings.Builder
	b.WriteString(testsMarker + "\n")
	switch state {
	case "running":
		fmt.Fprintf(&b, "## ⏳ Pandora tests running\nCommit `%s`\n", short)
		return b.String()
	case "passed":
		allSkipped := true
		for _, r := range results {
			if r.Status != model.StageSkipped {
				allSkipped = false
			}
		}
		if allSkipped {
			fmt.Fprintf(&b, "## ➖ Pandora tests skipped\nCommit `%s`. %s\n\nA reviewer can approve and merge it from the Pandora dashboard.\n", short, firstDetail(results))
			return b.String()
		}
		fmt.Fprintf(&b, "## ✅ Pandora tests passed\nCommit `%s`\n", short)
	case "failed", "failed-open":
		fmt.Fprintf(&b, "## ❌ Pandora tests failed\nCommit `%s`\n", short)
	default:
		fmt.Fprintf(&b, "## ⚠️ Pandora tests could not run\nCommit `%s`\n\n%s\n\nThis is a problem on Pandora's side, not with your changes, so the pull request was left open.\n", short, quoteBlock(msg))
	}
	if len(results) > 0 {
		b.WriteString("\n| Stage | Result | Time |\n|---|---|---|\n")
		icon := map[string]string{model.StagePassed: "✅ passed", model.StageFailed: "❌ failed", model.StageSkipped: "➖ skipped", model.StageRunning: "⏳ running", model.StageError: "⚠️ error"}
		for _, r := range results {
			t := ""
			if r.Duration > 0 {
				t = r.Duration.Round(time.Second).String()
			}
			fmt.Fprintf(&b, "| %s | %s | %s |\n", stageTitles[r.Name], icon[r.Status], t)
		}
		for _, r := range results {
			if r.Status == model.StageFailed {
				fmt.Fprintf(&b, "\n<details open><summary><b>%s</b>: what failed</summary>\n\n```\n%s\n```\n</details>\n", stageTitles[r.Name], fence(r.Detail))
			}
		}
	}
	switch state {
	case "passed":
		b.WriteString("\nA reviewer can now approve and merge this pull request from the Pandora dashboard.\n")
	case "failed":
		b.WriteString("\n**Closed by Pandora** because the tests failed. Fix the problem, push, and reopen this pull request to run the tests again.\n")
	case "failed-open":
		b.WriteString("\nPandora tried to close this pull request but GitHub refused, so it is still open. Please close it, or fix the problem and push.\n")
	}
	return b.String()
}

func firstDetail(rs []runner.StageResult) string {
	if len(rs) > 0 {
		s := rs[0].Detail
		return strings.ToUpper(s[:1]) + s[1:] + "."
	}
	return ""
}

func fence(s string) string {
	s = strings.ReplaceAll(strings.TrimSpace(s), "```", "'''")
	if len(s) > 3500 {
		s = "…" + s[len(s)-3500:]
	}
	return s
}

func quoteBlock(s string) string {
	return "> " + strings.ReplaceAll(strings.TrimSpace(s), "\n", "\n> ")
}
