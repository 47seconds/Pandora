package store

import (
	"context"

	"vocallabs.com/pandora/services/model"
)

// StartTests moves a run from ai_passed (or an interrupted testing) to testing and clears any old stage
// rows. It succeeds only for the PR's latest run at its current head commit while the PR is open, so
// tests never start for code that has already been replaced. False means "do not run tests".
func (s *Store) StartTests(ctx context.Context, runID int64) (bool, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return false, err
	}
	defer tx.Rollback()
	res, err := tx.ExecContext(ctx, `
UPDATE runs SET status=?, error='', updated_at=? WHERE id=? AND status IN (?, ?)
  AND id = (SELECT MAX(r2.id) FROM runs r2 WHERE r2.pr_id = runs.pr_id)
  AND sha = (SELECT p.head_sha FROM prs p WHERE p.id = runs.pr_id)
  AND (SELECT p.state FROM prs p WHERE p.id = runs.pr_id) = 'open'`,
		model.StatusTesting, now(), runID, model.StatusAIPassed, model.StatusTesting)
	if err != nil {
		return false, err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return false, nil
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM test_stages WHERE run_id=?`, runID); err != nil {
		return false, err
	}
	return true, tx.Commit()
}

// TestingRunIDs returns runs whose tests were running when the service stopped.
func (s *Store) TestingRunIDs(ctx context.Context) ([]int64, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id FROM runs WHERE status=? ORDER BY id`, model.StatusTesting)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var ids []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}

// SaveStage records a stage's progress or result (one row per run and stage).
func (s *Store) SaveStage(ctx context.Context, runID int64, name, status, detail string, durationMS int64) error {
	t := now()
	fin := t
	if status == model.StageRunning {
		fin = ""
	}
	_, err := s.db.ExecContext(ctx, `
INSERT INTO test_stages (run_id, name, status, detail, duration_ms, started_at, finished_at)
VALUES (?, ?, ?, ?, ?, ?, ?)
ON CONFLICT (run_id, name) DO UPDATE SET status=excluded.status, detail=excluded.detail,
  duration_ms=excluded.duration_ms, finished_at=excluded.finished_at`, runID, name, status, detail, durationMS, t, fin)
	return err
}

// ListStages returns the test stages of every run of a PR, in pipeline order.
func (s *Store) ListStages(ctx context.Context, prID int64) ([]model.Stage, error) {
	rows, err := s.db.QueryContext(ctx, `
SELECT t.id, t.run_id, t.name, t.status, t.detail, t.duration_ms, t.started_at, t.finished_at
FROM test_stages t JOIN runs r ON r.id = t.run_id WHERE r.pr_id=? ORDER BY t.run_id DESC, t.id`, prID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []model.Stage{}
	for rows.Next() {
		var x model.Stage
		if err := rows.Scan(&x.ID, &x.RunID, &x.Name, &x.Status, &x.Detail, &x.DurationMS, &x.StartedAt, &x.FinishedAt); err != nil {
			return nil, err
		}
		out = append(out, x)
	}
	return out, rows.Err()
}

// FinishTests ends a testing run as tests_passed or test_error, only if it is still testing
// (a new commit may have superseded it meanwhile). Returns whether it was applied.
func (s *Store) FinishTests(ctx context.Context, runID int64, status, errMsg string) (bool, error) {
	res, err := s.db.ExecContext(ctx, `UPDATE runs SET status=?, error=?, updated_at=? WHERE id=? AND status=?`,
		status, errMsg, now(), runID, model.StatusTesting)
	if err != nil {
		return false, err
	}
	n, _ := res.RowsAffected()
	return n > 0, nil
}

// FailTests ends a testing run as tests_failed and records Pandora's closing of the PR in the audit
// trail (actor "Pandora"). Only applied if the run is still testing.
func (s *Store) FailTests(ctx context.Context, runID int64, reason string) (*model.Decision, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	res, err := tx.ExecContext(ctx, `UPDATE runs SET status=?, updated_at=? WHERE id=? AND status=?`,
		model.StatusTestsFailed, now(), runID, model.StatusTesting)
	if err != nil {
		return nil, err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return nil, ErrStale
	}
	d := &model.Decision{RunID: runID, Stage: model.DecisionStageTests, Decision: model.DecisionRejected, Reason: reason,
		ActorLogin: model.SystemActor, CreatedAt: now()}
	if err := tx.QueryRowContext(ctx, `SELECT pr_id, sha FROM runs WHERE id=?`, runID).Scan(&d.PRID, &d.SHA); err != nil {
		return nil, err
	}
	err = tx.QueryRowContext(ctx, `
INSERT INTO decisions (run_id, pr_id, sha, stage, decision, reason, actor_id, actor_login, created_at)
VALUES (?, ?, ?, ?, ?, ?, 0, ?, ?) RETURNING id`,
		d.RunID, d.PRID, d.SHA, d.Stage, d.Decision, d.Reason, d.ActorLogin, d.CreatedAt).Scan(&d.ID)
	if err != nil {
		return nil, err
	}
	return d, tx.Commit()
}
