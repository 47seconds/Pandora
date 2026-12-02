package store

import (
	"context"
	"testing"

	"vocallabs.com/pandora/services/model"
)

// run makes an open PR with one run at the given status and returns (prID, runID).
func run(t *testing.T, st *Store, number int, sha, status string) (int64, int64) {
	t.Helper()
	ctx := context.Background()
	prID, err := st.UpsertPR(ctx, model.PR{Repo: "o/a", Number: number, Author: "alice", State: "open", HeadSHA: sha})
	if err != nil {
		t.Fatal(err)
	}
	runID, _, err := st.CreateRun(ctx, prID, sha, "d")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.db.Exec(`UPDATE runs SET status=? WHERE id=?`, status, runID); err != nil {
		t.Fatal(err)
	}
	return prID, runID
}

func statusOf(t *testing.T, st *Store, runID int64) string {
	t.Helper()
	r, _, err := st.GetRunWithPR(context.Background(), runID)
	if err != nil {
		t.Fatal(err)
	}
	return r.Status
}

func TestStartTestsOnlyForTheLatestOpenCommit(t *testing.T) {
	st := open(t)
	ctx := context.Background()

	_, ok := run(t, st, 1, "s1", model.StatusAIPassed)
	if started, _ := st.StartTests(ctx, ok); !started || statusOf(t, st, ok) != model.StatusTesting {
		t.Fatal("an ai_passed latest run must start")
	}
	// resuming an interrupted run starts over: stage rows are cleared
	st.SaveStage(ctx, ok, "smoke", model.StagePassed, "old", 5)
	if started, _ := st.StartTests(ctx, ok); !started {
		t.Fatal("a testing run can be resumed")
	}
	if ss, _ := st.ListStages(ctx, 1); len(ss) != 0 {
		t.Fatalf("stale stage rows must be cleared: %+v", ss)
	}
	if ids, _ := st.TestingRunIDs(ctx); len(ids) != 1 || ids[0] != ok {
		t.Fatalf("testing ids: %v", ids)
	}

	cases := map[string]func() int64{
		"not ai_passed": func() int64 { _, r := run(t, st, 2, "s2", model.StatusNeedsHuman); return r },
		"superseded":    func() int64 { _, r := run(t, st, 3, "s3", model.StatusSuperseded); return r },
		"pr closed": func() int64 {
			p, r := run(t, st, 4, "s4", model.StatusAIPassed)
			st.MarkPRClosed(ctx, p)
			return r
		},
		"head moved on": func() int64 {
			p, r := run(t, st, 5, "s5", model.StatusAIPassed)
			st.db.Exec(`UPDATE prs SET head_sha='newer' WHERE id=?`, p)
			return r
		},
		"not the latest run": func() int64 {
			p, r := run(t, st, 6, "s6", model.StatusAIPassed)
			st.db.Exec(`UPDATE prs SET head_sha='s6b' WHERE id=?`, p)
			st.CreateRun(ctx, p, "s6b", "d")
			return r
		},
	}
	for name, mk := range cases {
		if started, err := st.StartTests(ctx, mk()); err != nil || started {
			t.Fatalf("%s: tests must not start (started=%v err=%v)", name, started, err)
		}
	}
}

func TestStagesAreSavedAndUpdatedInPlace(t *testing.T) {
	st := open(t)
	ctx := context.Background()
	prID, runID := run(t, st, 1, "s1", model.StatusTesting)
	st.SaveStage(ctx, runID, "smoke", model.StageRunning, "", 0)
	st.SaveStage(ctx, runID, "smoke", model.StagePassed, "built", 1500)
	st.SaveStage(ctx, runID, "basic", model.StageFailed, "boom", 20)
	ss, _ := st.ListStages(ctx, prID)
	if len(ss) != 2 || ss[0].Name != "smoke" || ss[0].Status != "passed" || ss[0].DurationMS != 1500 || ss[0].FinishedAt == "" || ss[1].Detail != "boom" {
		t.Fatalf("%+v", ss)
	}
	st.SaveStage(ctx, runID, "feature", model.StageRunning, "", 0)
	ss, _ = st.ListStages(ctx, prID)
	if ss[2].FinishedAt != "" {
		t.Fatal("a running stage has no finish time")
	}
}

func TestFinalOutcomesSurviveThePRClosing(t *testing.T) {
	st := open(t)
	ctx := context.Background()
	for status, survives := range map[string]bool{
		model.StatusApproved: true, model.StatusTestsFailed: true, model.StatusRejected: true,
		model.StatusTestsPassed: false, model.StatusTestError: false, model.StatusTesting: false, model.StatusNeedsHuman: false,
	} {
		prID, runID := run(t, st, int(len(status)), "s-"+status, status)
		st.SupersedeOthers(ctx, prID, 0) // what a "closed" webhook does
		got := statusOf(t, st, runID)
		if survives && got != status {
			t.Fatalf("%s must survive a close, got %s", status, got)
		}
		if !survives && got != model.StatusSuperseded {
			t.Fatalf("%s should be superseded by a close, got %s", status, got)
		}
	}
}

func TestFailTestsRecordsPandoraAsTheCloser(t *testing.T) {
	st := open(t)
	ctx := context.Background()
	prID, runID := run(t, st, 1, "s1", model.StatusTesting)
	d, err := st.FailTests(ctx, runID, "basic tests failed: GET /health")
	if err != nil || d.ActorLogin != "Pandora" || d.Stage != "tests" || d.ActorID != 0 {
		t.Fatalf("%+v %v", d, err)
	}
	if statusOf(t, st, runID) != model.StatusTestsFailed {
		t.Fatal("status")
	}
	if _, err := st.FailTests(ctx, runID, "again"); err != ErrStale {
		t.Fatalf("a run can fail only once: %v", err)
	}
	if ds, _ := st.ListDecisions(ctx, prID); len(ds) != 1 || ds[0].Stage != "tests" {
		t.Fatalf("audit: %+v", ds)
	}
	// a run that is no longer testing (superseded) cannot be failed
	_, r2 := run(t, st, 2, "s2", model.StatusSuperseded)
	if _, err := st.FailTests(ctx, r2, "x"); err != ErrStale {
		t.Fatalf("superseded: %v", err)
	}
}

func TestFinishTestsOnlyWhileTesting(t *testing.T) {
	st := open(t)
	ctx := context.Background()
	_, a := run(t, st, 1, "s1", model.StatusTesting)
	if ok, _ := st.FinishTests(ctx, a, model.StatusTestsPassed, ""); !ok || statusOf(t, st, a) != model.StatusTestsPassed {
		t.Fatal("finish")
	}
	if ok, _ := st.FinishTests(ctx, a, model.StatusTestError, "late"); ok {
		t.Fatal("a finished run cannot finish again")
	}
	_, b := run(t, st, 2, "s2", model.StatusSuperseded)
	if ok, _ := st.FinishTests(ctx, b, model.StatusTestsPassed, ""); ok {
		t.Fatal("a superseded run must not come back to life")
	}
	// test_error runs are re-queued by a repeated delivery (reopen); a real failure is not
	prID, e := run(t, st, 3, "s3", model.StatusTestError)
	if id, created, _ := st.CreateRun(ctx, prID, "s3", "d"); id != e || !created {
		t.Fatalf("test_error should be retried: created=%v", created)
	}
	prID, f := run(t, st, 4, "s4", model.StatusTestsFailed)
	if id, created, _ := st.CreateRun(ctx, prID, "s4", "d"); id != f || created {
		t.Fatalf("a failed run must not silently re-run: created=%v", created)
	}
}

func TestFinalDecisionFlowAndRevert(t *testing.T) {
	st := open(t)
	ctx := context.Background()
	prID, runID := run(t, st, 1, "s1", model.StatusTestsPassed)
	actor := &model.User{ID: 5, GitHubLogin: "bob"}

	// the AI-stage decision does not apply to a run that is past it
	if _, err := st.DecideStage(ctx, runID, actor, "ai", "approved", ""); err != ErrStale {
		t.Fatalf("ai decision on tests_passed: %v", err)
	}
	d, err := st.DecideStage(ctx, runID, actor, "final", "approved", "")
	if err != nil || d.Stage != "final" || statusOf(t, st, runID) != model.StatusApproved {
		t.Fatalf("%+v %v", d, err)
	}
	// the merge failed on GitHub: put everything back so the reviewer can try again
	if err := st.RevertDecision(ctx, runID, "final", "approved"); err != nil {
		t.Fatal(err)
	}
	if statusOf(t, st, runID) != model.StatusTestsPassed {
		t.Fatalf("revert: %s", statusOf(t, st, runID))
	}
	if ds, _ := st.ListDecisions(ctx, prID); len(ds) != 0 {
		t.Fatalf("audit row must go with it: %+v", ds)
	}
	if _, err := st.DecideStage(ctx, runID, actor, "final", "rejected", "no"); err != nil || statusOf(t, st, runID) != model.StatusRejected {
		t.Fatal("reject")
	}
	if err := st.RevertDecision(ctx, runID, "final", "rejected"); err != nil || statusOf(t, st, runID) != model.StatusTestsPassed {
		t.Fatal("revert reject")
	}
	// the PR is marked merged straight away (the webhook confirms later)
	st.MarkPRMerged(ctx, prID)
	p, _ := st.GetPR(ctx, prID)
	if p.State != "closed" || !p.Merged || p.MergedAt == "" {
		t.Fatalf("%+v", p.PR)
	}
}
