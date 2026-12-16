package db

import (
	"database/sql"
	"encoding/json"
	"strings"
	"time"

	"github.com/varrovox/varrovox/server/internal/model"
)

const jobSelectColumns = `id, book_slug, kind, status, params_json, progress_pct, progress_msg, result_json, error, priority, attempts, created_at, started_at, finished_at`

func scanJobRow(sc rowScanner) (JobRow, error) {
	var j JobRow
	var prio int
	if err := sc.Scan(&j.ID, &j.BookSlug, &j.Kind, &j.Status, &j.ParamsJSON, &j.ProgressPct, &j.ProgressMsg, &j.ResultJSON, &j.Error, &prio, &j.Attempts, &j.CreatedAt, &j.StartedAt, &j.FinishedAt); err != nil {
		return JobRow{}, err
	}
	j.Priority = prio != 0
	return j, nil
}

func scanJobRows(rows *sql.Rows) ([]JobRow, error) {
	out := []JobRow{}
	for rows.Next() {
		j, err := scanJobRow(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, j)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

func (d *DB) CreateJob(j JobRow) error {
	if j.CreatedAt == "" {
		j.CreatedAt = nowUTC()
	}
	_, err := d.sql.Exec(`
		INSERT INTO jobs (`+jobSelectColumns+`)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
	`, j.ID, j.BookSlug, j.Kind, j.Status, j.ParamsJSON, j.ProgressPct, j.ProgressMsg, j.ResultJSON, j.Error, boolToInt(j.Priority), j.Attempts, j.CreatedAt, j.StartedAt, j.FinishedAt)
	return err
}

func (d *DB) UpdateJob(j JobRow) error {
	_, err := d.sql.Exec(`
		UPDATE jobs SET book_slug=?, status=?, params_json=?, progress_pct=?, progress_msg=?, result_json=?, error=?, priority=?, attempts=?, started_at=?, finished_at=?
		WHERE id=?
	`, j.BookSlug, j.Status, j.ParamsJSON, j.ProgressPct, j.ProgressMsg, j.ResultJSON, j.Error, boolToInt(j.Priority), j.Attempts, j.StartedAt, j.FinishedAt, j.ID)
	return err
}

// RecoverInterruptedJobs resets interrupted running jobs back to queued (up to maxAttempts crash retries)
// and returns all queued jobs ordered by priority DESC, created_at ASC so the manager can auto-resume them.
func (d *DB) RecoverInterruptedJobs(maxAttempts int) ([]JobRow, error) {
	if maxAttempts <= 0 {
		maxAttempts = 3
	}
	now := nowUTC()
	if _, err := d.sql.Exec(`
		UPDATE jobs SET status='failed', error='exceeded max resume attempts after unexpected restarts', progress_msg='Failed', finished_at=?
		WHERE status = 'running' AND attempts >= ?
	`, now, maxAttempts); err != nil {
		return nil, err
	}
	if _, err := d.sql.Exec(`
		UPDATE jobs SET status='queued', progress_msg='Resuming after restart', started_at=''
		WHERE status = 'running'
	`); err != nil {
		return nil, err
	}
	rows, err := d.sql.Query(`
		SELECT ` + jobSelectColumns + `
		FROM jobs WHERE status = 'queued' ORDER BY priority DESC, created_at ASC
	`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return scanJobRows(rows)
}

// ListJobsWithRecent returns all active (running + queued) jobs ordered for execution
// visibility (running first, then queued in priority/FIFO order), followed by up to
// recentLimit most recent finished (done/failed/cancelled) jobs newest-first.
// Executed as a single SQL statement so a job transitioning from running -> done
// can never be duplicated across two queries.
func (d *DB) ListJobsWithRecent(recentLimit int) ([]JobRow, error) {
	if recentLimit <= 0 {
		recentLimit = 50
	}
	rows, err := d.sql.Query(`
		SELECT `+jobSelectColumns+`
		FROM (
			SELECT `+jobSelectColumns+`,
				0 AS grp,
				CASE status WHEN 'running' THEN 0 ELSE 1 END AS st_ord,
				-priority AS prio_ord,
				created_at AS asc_ts,
				'' AS desc_ts,
				rowid AS asc_rid,
				0 AS desc_rid
			FROM jobs
			WHERE status IN ('running', 'queued')
			UNION ALL
			SELECT `+jobSelectColumns+`,
				1 AS grp,
				2 AS st_ord,
				0 AS prio_ord,
				'' AS asc_ts,
				created_at AS desc_ts,
				0 AS asc_rid,
				rowid AS desc_rid
			FROM (
				SELECT `+jobSelectColumns+`, rowid
				FROM jobs
				WHERE status NOT IN ('running', 'queued')
				ORDER BY created_at DESC, rowid DESC
				LIMIT ?
			)
		)
		ORDER BY grp ASC, st_ord ASC, prio_ord ASC, asc_ts ASC, asc_rid ASC, desc_ts DESC, desc_rid DESC
	`, recentLimit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return scanJobRows(rows)
}

// ListJobs returns all active (running + queued) jobs followed by enough recent finished
// jobs to reach limit total rows (never dropping active jobs even when >limit are queued).
func (d *DB) ListJobs(limit int) ([]JobRow, error) {
	if limit <= 0 {
		limit = 50
	}
	all, err := d.ListJobsWithRecent(limit)
	if err != nil {
		return nil, err
	}
	activeCount := 0
	for _, j := range all {
		if j.Status == model.JobStatusRunning || j.Status == model.JobStatusQueued {
			activeCount++
		} else {
			break
		}
	}
	maxLen := limit
	if activeCount > maxLen {
		maxLen = activeCount
	}
	if len(all) > maxLen {
		return all[:maxLen], nil
	}
	return all, nil
}

func (d *DB) ActiveJobKindForSlug(slug string) (string, error) {
	if strings.TrimSpace(slug) == "" {
		return "", nil
	}
	var kind string
	err := d.sql.QueryRow(`
		SELECT kind FROM jobs
		WHERE book_slug = ? AND status IN ('running', 'queued')
		ORDER BY CASE status WHEN 'running' THEN 0 ELSE 1 END, created_at ASC, rowid ASC
		LIMIT 1
	`, slug).Scan(&kind)
	if err == sql.ErrNoRows {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	return kind, nil
}

func (d *DB) HasActiveJobKindForSlug(slug string, kinds ...string) (bool, error) {
	if strings.TrimSpace(slug) == "" || len(kinds) == 0 {
		return false, nil
	}
	placeholders := make([]string, len(kinds))
	args := make([]any, 0, len(kinds)+1)
	args = append(args, slug)
	for i, k := range kinds {
		placeholders[i] = "?"
		args = append(args, k)
	}
	var one int
	err := d.sql.QueryRow(
		`SELECT 1 FROM jobs WHERE book_slug = ? AND status IN ('running', 'queued') AND kind IN (`+strings.Join(placeholders, ",")+`) LIMIT 1`,
		args...,
	).Scan(&one)
	if err == sql.ErrNoRows {
		return false, nil
	}
	return err == nil, err
}

func (d *DB) HasActiveJobOfKind(kind string) (bool, error) {
	if strings.TrimSpace(kind) == "" {
		return false, nil
	}
	n, err := d.CountActiveJobsByKind(kind)
	return n > 0, err
}

func (d *DB) FindActiveJob(bookSlug, kind string) (*JobRow, error) {
	j, err := scanJobRow(d.sql.QueryRow(`
		SELECT `+jobSelectColumns+`
		FROM jobs
		WHERE book_slug = ? AND kind = ? AND status IN ('queued', 'running')
		ORDER BY created_at DESC LIMIT 1
	`, bookSlug, kind))
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &j, nil
}

func (d *DB) CountActiveJobsByKind(kind string) (int, error) {
	var n int
	err := d.sql.QueryRow(`SELECT COUNT(*) FROM jobs WHERE kind = ? AND status IN ('queued', 'running')`, kind).Scan(&n)
	return n, err
}

func (d *DB) ListActiveJobsForSlugAndKind(bookSlug, kind string) ([]JobRow, error) {
	rows, err := d.sql.Query(`
		SELECT `+jobSelectColumns+`
		FROM jobs
		WHERE book_slug = ? AND kind = ? AND status IN ('queued', 'running')
		ORDER BY CASE status WHEN 'running' THEN 0 ELSE 1 END, priority DESC, created_at ASC
	`, bookSlug, kind)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return scanJobRows(rows)
}

func (d *DB) CancelQueuedJobs(excludeIDs []string) (int64, error) {
	now := time.Now().UTC().Format(time.RFC3339)
	args := []any{now}
	query := `UPDATE jobs SET status = 'cancelled', progress_msg = 'Cancelled', finished_at = ? WHERE status = 'queued'`
	if len(excludeIDs) > 0 {
		placeholders := make([]string, len(excludeIDs))
		for i, id := range excludeIDs {
			placeholders[i] = "?"
			args = append(args, id)
		}
		query += ` AND id NOT IN (` + strings.Join(placeholders, ",") + `)`
	}
	res, err := d.sql.Exec(query, args...)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

// TransitionJobForRetry atomically transitions a failed or cancelled job back to queued.
// Returns (row, transitioned, err) where transitioned is true only for the winning caller.
func (d *DB) TransitionJobForRetry(id string) (*JobRow, bool, error) {
	res, err := d.sql.Exec(`
		UPDATE jobs
		SET status = 'queued', error = '', attempts = 0, started_at = '', finished_at = '', progress_msg = 'Retrying'
		WHERE id = ? AND status IN ('failed', 'cancelled')
	`, id)
	if err != nil {
		return nil, false, err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return nil, false, err
	}
	j, err := d.GetJob(id)
	if err != nil {
		return nil, false, err
	}
	return j, n > 0, nil
}

func (d *DB) GetJob(id string) (*JobRow, error) {
	j, err := scanJobRow(d.sql.QueryRow(`SELECT `+jobSelectColumns+` FROM jobs WHERE id = ?`, id))
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &j, nil
}

func (d *DB) DeleteFinishedJob(id string) (bool, error) {
	res, err := d.sql.Exec(`DELETE FROM jobs WHERE id = ? AND status NOT IN ('queued', 'running')`, id)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n > 0, err
}

func (d *DB) ListFinishedJobParams(statuses []string) ([]string, error) {
	allowed := map[string]bool{
		model.JobStatusDone:      true,
		model.JobStatusFailed:    true,
		model.JobStatusCancelled: true,
	}
	args := make([]any, 0, 3)
	seen := map[string]bool{}
	if len(statuses) == 0 {
		args = []any{model.JobStatusDone, model.JobStatusFailed, model.JobStatusCancelled}
	} else {
		for _, st := range statuses {
			st = strings.ToLower(strings.TrimSpace(st))
			if allowed[st] && !seen[st] {
				seen[st] = true
				args = append(args, st)
			}
		}
	}
	if len(args) == 0 {
		return nil, nil
	}
	placeholders := strings.Repeat("?,", len(args))
	placeholders = placeholders[:len(placeholders)-1]
	rows, err := d.sql.Query(`SELECT params_json FROM jobs WHERE status IN (`+placeholders+`)`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var pj string
		if err := rows.Scan(&pj); err != nil {
			return nil, err
		}
		if pj != "" {
			out = append(out, pj)
		}
	}
	return out, rows.Err()
}

func (d *DB) DeleteFinishedJobs(statuses []string) (int64, error) {
	allowed := map[string]bool{
		model.JobStatusDone:      true,
		model.JobStatusFailed:    true,
		model.JobStatusCancelled: true,
	}
	args := make([]any, 0, 3)
	seen := map[string]bool{}
	if len(statuses) == 0 {
		args = []any{model.JobStatusDone, model.JobStatusFailed, model.JobStatusCancelled}
	} else {
		for _, st := range statuses {
			st = strings.ToLower(strings.TrimSpace(st))
			if allowed[st] && !seen[st] {
				seen[st] = true
				args = append(args, st)
			}
		}
	}
	if len(args) == 0 {
		return 0, nil
	}
	placeholders := strings.Repeat("?,", len(args))
	placeholders = placeholders[:len(placeholders)-1]
	res, err := d.sql.Exec(
		`DELETE FROM jobs WHERE status IN (`+placeholders+`)`,
		args...,
	)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

func (d *DB) FindActiveGutenbergExtractJob(gutenbergID int) (*JobRow, error) {
	if gutenbergID <= 0 {
		return nil, nil
	}
	rows, err := d.sql.Query(`
		SELECT ` + jobSelectColumns + `
		FROM jobs
		WHERE kind = 'extract' AND status IN ('queued', 'running')
		ORDER BY created_at DESC
	`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	list, err := scanJobRows(rows)
	if err != nil {
		return nil, err
	}
	for i := range list {
		var p struct {
			GutenbergID int `json:"gutenberg_id"`
		}
		if list[i].ParamsJSON != "" && json.Unmarshal([]byte(list[i].ParamsJSON), &p) == nil && p.GutenbergID == gutenbergID {
			return &list[i], nil
		}
	}
	return nil, nil
}
