package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"vocallabs.com/pandora/services/github"
	"vocallabs.com/pandora/services/model"
)

// ErrGitHub marks a failure talking to GitHub while applying a decision.
var ErrGitHub = errors.New("github request failed")

// NotMergeableError means GitHub will not merge the PR on its own (conflicts, required checks, branch
// protection, or the branch moved). A person has to finish it on GitHub.
type NotMergeableError struct{ Msg string }

func (e *NotMergeableError) Error() string { return e.Msg }

const decisionMarker = "<!-- pandora-decision -->"

// Decide applies a reviewer's verdict to the PR's current run. There are two decision points:
//
//	needs_human  (the AI asked for a person)  approve -> ai_passed, and the tests start; reject -> rejected, PR closed
//	tests_passed (all tests passed)           approve -> the PR is merged;                reject -> rejected, PR closed
//
// The database transition happens first and atomically (it refuses stale runs). If the follow-up on GitHub
// (closing or merging) then fails, the decision is rolled back so the reviewer can try again.
func (o *Service) Decide(ctx context.Context, actor *model.User, p *model.PRWithRun, runID int64, approve bool, reason string) error {
	stage := model.DecisionStageAI
	if p.LatestRun != nil && p.LatestRun.Status == model.StatusTestsPassed {
		stage = model.DecisionStageFinal
	}
	decision := model.DecisionRejected
	if approve {
		decision = model.DecisionApproved
	}
	d, err := o.store.DecideStage(ctx, runID, actor, stage, decision, reason)
	if err != nil {
		return err
	}
	switch {
	case !approve:
		if err := o.gh.ClosePR(ctx, p.Repo, p.Number); err != nil {
			o.revert(runID, stage, decision)
			return fmt.Errorf("%w: could not close the pull request: %v", ErrGitHub, err)
		}
		if err := o.store.MarkPRClosed(ctx, p.ID); err != nil {
			o.log.Error("mark closed", "pr", p.ID, "err", err)
		}
	case stage == model.DecisionStageFinal:
		if err := o.gh.MergePR(ctx, p.Repo, p.Number, d.SHA, o.cfg.MergeMethod); err != nil {
			o.revert(runID, stage, decision)
			return mergeError(err)
		}
		if err := o.store.MarkPRMerged(ctx, p.ID); err != nil {
			o.log.Error("mark merged", "pr", p.ID, "err", err)
		}
	}
	o.store.AddEvent(ctx, runID, "human_"+stage+"_"+decision, actor.GitHubLogin)
	o.log.Info("human decision", "pr", p.Repo, "number", p.Number, "stage", stage, "decision", decision, "by", actor.GitHubLogin)

	// Tell GitHub (best effort: the decision itself is already recorded).
	rctx, cancel := context.WithTimeout(o.baseCtx, 30*time.Second)
	defer cancel()
	if err := o.gh.UpsertComment(rctx, p.Repo, p.Number, decisionMarker, DecisionComment(d)); err != nil {
		o.log.Warn("decision comment failed", "err", err)
	}
	state, desc := "success", "Approved by @"+actor.GitHubLogin
	if stage == model.DecisionStageFinal {
		desc = "Approved and merged by @" + actor.GitHubLogin
	}
	if !approve {
		state, desc = "failure", "Rejected by @"+actor.GitHubLogin+": "+oneLine(reason)
	}
	if err := o.gh.SetStatus(rctx, p.Repo, d.SHA, state, statusContext, desc); err != nil {
		o.log.Warn("decision status failed", "err", err)
	}
	if approve && stage == model.DecisionStageAI {
		o.startTests(runID) // the run is now ai_passed: this is what the AI's own pass does too
	}
	return nil
}

func (o *Service) revert(runID int64, stage, decision string) {
	if err := o.store.RevertDecision(context.Background(), runID, stage, decision); err != nil {
		o.log.Error("revert decision failed", "run", runID, "err", err)
	}
}

// mergeError turns GitHub's refusal into something a reviewer can act on.
func mergeError(err error) error {
	var ae *github.APIError
	if errors.As(err, &ae) {
		msg := ae.Body
		var m struct {
			Message string `json:"message"`
		}
		if json.Unmarshal([]byte(ae.Body), &m) == nil && m.Message != "" {
			msg = m.Message
		}
		switch ae.Status {
		case 405, 409, 422:
			return &NotMergeableError{Msg: "GitHub cannot merge this pull request automatically (" + msg + "). Open it on GitHub to finish."}
		case 403:
			return fmt.Errorf("%w: Pandora is not allowed to merge (%s). The GitHub App needs the Contents: Read & write permission, or branch protection is blocking it. Open the pull request on GitHub to merge it.", ErrGitHub, msg)
		}
	}
	return fmt.Errorf("%w: could not merge the pull request: %v", ErrGitHub, err)
}

// DecisionComment renders the PR comment announcing a human decision.
func DecisionComment(d *model.Decision) string {
	short := d.SHA
	if len(short) > 7 {
		short = short[:7]
	}
	quote := func(s string) string { return "> " + strings.ReplaceAll(strings.TrimSpace(s), "\n", "\n> ") }
	var b strings.Builder
	b.WriteString(decisionMarker + "\n")
	if d.Decision == model.DecisionApproved {
		if d.Stage == model.DecisionStageFinal {
			fmt.Fprintf(&b, "## ✅ Approved and merged by @%s\nCommit `%s` passed its tests and a reviewer approved it, so it was merged.\n", d.ActorLogin, short)
		} else {
			fmt.Fprintf(&b, "## ✅ Approved by @%s\nA human reviewer accepted this pull request at commit `%s` after the AI asked for review. Tests run next.\n", d.ActorLogin, short)
		}
		if strings.TrimSpace(d.Reason) != "" {
			b.WriteString("\n" + quote(d.Reason) + "\n")
		}
		return b.String()
	}
	fmt.Fprintf(&b, "## ⛔ Rejected by @%s\nThis pull request was rejected at commit `%s` and has been closed.\n\n**Reason**\n\n%s\n\nTo continue, fix the issue and open a new pull request.\n", d.ActorLogin, short, quote(d.Reason))
	return b.String()
}

func oneLine(s string) string { return strings.Join(strings.Fields(s), " ") }
