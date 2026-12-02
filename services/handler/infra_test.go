package handler_test

import (
	"context"
	"strings"
	"testing"

	"vocallabs.com/pandora/services/model"
	"vocallabs.com/pandora/services/store"
)

func TestInfraChangeNeedsHumanEvenWhenAIPasses(t *testing.T) {
	a := newApp(t, nil, false) // the mock reviewer says "pass" for everything
	a.gh.mu.Lock()
	a.gh.diff = "diff --git a/eva/Dockerfile b/eva/Dockerfile\n+RUN make\ndiff --git a/main.go b/main.go\n+x"
	a.gh.mu.Unlock()
	postEvent(t, a, "pull_request", pr{action: "opened", sha: "aaa111", body: "add hello", author: "alice", reviewers: []string{"bob"}}.event(), true)
	a.svc.Wait()

	prs, _ := a.st.ListPRs(context.Background(), store.PRFilter{})
	run := prs[0].LatestRun
	if run.Status != model.StatusNeedsHuman {
		t.Fatalf("a Dockerfile change must wait for a human, got %s", run.Status)
	}
	if got := a.gh.bodies[len(a.gh.bodies)-1]; !strings.Contains(got, "eva/Dockerfile") || !strings.Contains(got, "manual approval required") {
		t.Fatalf("the PR comment must name the file: %q", got)
	}
	if !strings.Contains(run.Report, `"sensitive_files":["eva/Dockerfile"]`) {
		t.Fatalf("report must record the files: %s", run.Report)
	}

	// the assigned reviewer approves; only then does it count as AI-passed
	boss := signIn(t, a, "boss")
	bob := signIn(t, a, "bob")
	approveUser(t, a, boss, bob)
	if code, m := decideCall(t, a, bob, int(prs[0].ID), map[string]any{"run_id": run.ID, "decision": "approve"}); code != 200 {
		t.Fatalf("approve: %d %v", code, m)
	}
	if st := runStatus(t, a, int(run.ID)); st != model.StatusAIPassed {
		t.Fatalf("after approval: %s", st)
	}
}
