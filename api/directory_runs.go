package main

import (
	"cmp"
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
)

type runID string

const (
	directoryRunTimeout = 10 * time.Minute
	queueTimeout        = 2 * time.Minute
	dailyInterval       = 24 * time.Hour
)

type directoryFailure string

func (f directoryFailure) Error() string { return string(f) }

const (
	directoryConfiguration directoryFailure = "configuration"
	googleFailure          directoryFailure = "google"
	entraFailure           directoryFailure = "entra"
	invalidDirectoryData   directoryFailure = "invalid_data"
	directoryLimit         directoryFailure = "limit"
	directoryTimeout       directoryFailure = "timeout"
	directoryShutdown      directoryFailure = "shutdown"
	directoryDatabase      directoryFailure = "database"
)

func directoryContextError(ctx context.Context) error {
	switch ctx.Err() {
	case context.DeadlineExceeded:
		return directoryTimeout
	case context.Canceled:
		return directoryShutdown
	default:
		return nil
	}
}

type syncCounts struct {
	Google       int `json:"google"`
	Entra        int `json:"entra"`
	UsersCreated int `json:"usersCreated"`
	AutoLinked   int `json:"autoLinked"`
	NewlyMissing int `json:"newlyMissing"`
	ReviewUsers  int `json:"reviewUsers"`
}

type syncRun struct {
	ID         runID             `json:"id"`
	Trigger    string            `json:"trigger"`
	State      string            `json:"state"`
	QueuedAt   time.Time         `json:"queuedAt"`
	StartedAt  *time.Time        `json:"startedAt"`
	FinishedAt *time.Time        `json:"finishedAt"`
	ErrorCode  *directoryFailure `json:"errorCode"`
	Counts     *syncCounts       `json:"counts"`
}

type syncStatus struct {
	ActorID       userID        `json:"actorId"`
	Mode          directoryMode `json:"mode"`
	NextDueAt     *time.Time    `json:"nextDueAt"`
	Current       *syncRun      `json:"current"`
	Latest        *syncRun      `json:"latest"`
	LastSuccessAt *time.Time    `json:"lastSuccessAt"`
	UsableRoots   int           `json:"usableRoots"`
}

type syncAccepted struct {
	ActorID userID  `json:"actorId"`
	Run     syncRun `json:"run"`
}

const runRecord = `ROW(id, trigger,
	CASE WHEN error_code IS NOT NULL THEN 'failed' WHEN finished_at IS NOT NULL THEN 'succeeded'
	     WHEN started_at IS NOT NULL THEN 'running' ELSE 'queued' END,
	queued_at AT TIME ZONE 'UTC', started_at AT TIME ZONE 'UTC', finished_at AT TIME ZONE 'UTC',
	error_code, counts)`

func syncActions() []action { return []action{actionHubAccessView, actionHubDirectorySync} }

func (db postgres) syncStatus(ctx context.Context, token string) (syncStatus, error) {
	return adminRead(ctx, db, token, syncActions(), func(tx pgx.Tx, actor userID) (syncStatus, error) {
		status := syncStatus{ActorID: actor, Mode: cmp.Or(db.syncMode, syncDisabled)}
		err := tx.QueryRow(ctx, `
			SELECT CASE WHEN $2 THEN next_due_at AT TIME ZONE 'UTC' END,
				(SELECT `+runRecord+` FROM directory_runs WHERE finished_at IS NULL),
				(SELECT `+runRecord+` FROM directory_runs WHERE finished_at IS NOT NULL ORDER BY finished_at DESC,id DESC LIMIT 1),
				(SELECT max(finished_at) AT TIME ZONE 'UTC' FROM directory_runs WHERE counts IS NOT NULL),
				(`+usableRootsQuery+`)
			FROM directory_state WHERE id=1`, domain, status.Mode == syncEnabled).Scan(
			&status.NextDueAt, &status.Current, &status.Latest, &status.LastSuccessAt, &status.UsableRoots)
		return status, err
	})
}

func expireRuns(ctx context.Context, tx pgx.Tx) error {
	_, err := tx.Exec(ctx, `
		SELECT FROM directory_state WHERE id=1 FOR UPDATE;
		SELECT FROM directory_runs WHERE finished_at IS NULL FOR UPDATE`)
	if err != nil {
		return err
	}
	_, err = tx.Exec(ctx, `
		WITH stamp AS (SELECT clock_timestamp() AS t)
		UPDATE directory_runs SET finished_at=t,error_code='timeout' FROM stamp
		WHERE finished_at IS NULL AND COALESCE(started_at+$1::interval,queued_at+$2::interval) <= t`,
		directoryRunTimeout, queueTimeout)
	return err
}

const onRunConflict = `ON CONFLICT ((1)) WHERE finished_at IS NULL DO NOTHING`

func (db postgres) enqueueSync(ctx context.Context, actor writeActor) (syncAccepted, error) {
	return adminWrite(ctx, db, actor, syncActions(), func(tx pgx.Tx) (syncAccepted, error) {
		if db.syncMode != syncEnabled {
			return syncAccepted{}, errSyncUnavailable
		}
		if err := expireRuns(ctx, tx); err != nil {
			return syncAccepted{}, err
		}
		if err := actor.authorize(ctx, tx, syncActions()); err != nil {
			return syncAccepted{}, err
		}
		result := syncAccepted{ActorID: actor.expectedID}
		err := tx.QueryRow(ctx, `
			INSERT INTO directory_runs(trigger,actor_id)
			VALUES ('manual', $1)
			`+onRunConflict+`
			RETURNING `+runRecord, actor.expectedID).Scan(&result.Run)
		if errors.Is(err, pgx.ErrNoRows) {
			return syncAccepted{}, errSyncBusy
		}
		return result, err
	})
}

func (db postgres) claimDirectory(ctx context.Context, idle bool) (runID, time.Duration, error) {
	var id runID
	var remaining time.Duration
	err := db.withGrantLock(ctx, func(tx pgx.Tx) error {
		if err := expireRuns(ctx, tx); err != nil {
			return err
		}
		if db.syncMode != syncEnabled || !idle {
			return nil
		}
		_, err := tx.Exec(ctx, `
			WITH daily AS (
				INSERT INTO directory_runs(trigger)
				SELECT 'daily' FROM directory_state
				WHERE id=1 AND next_due_at <= clock_timestamp()
				`+onRunConflict+`
				RETURNING queued_at
			)
			UPDATE directory_state SET next_due_at=queued_at+$1::interval FROM daily WHERE id=1`, dailyInterval)
		if err != nil {
			return err
		}
		err = tx.QueryRow(ctx, `
			WITH stamp AS (SELECT clock_timestamp() AS t)
			UPDATE directory_runs SET started_at=t FROM stamp
			WHERE started_at IS NULL AND finished_at IS NULL AND queued_at+$1::interval > t
			RETURNING id, started_at+$2::interval-clock_timestamp()`, queueTimeout, directoryRunTimeout).Scan(&id, &remaining)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		return err
	})
	if err != nil {
		return "", 0, err
	}
	return id, remaining, nil
}

func (db postgres) failRun(ctx context.Context, id runID, code directoryFailure) error {
	_, err := db.pool.Exec(ctx, `
		WITH locked AS (
			SELECT id,started_at FROM directory_runs WHERE id=$1
			AND started_at IS NOT NULL AND finished_at IS NULL FOR UPDATE
		), stamp AS (SELECT id, started_at, clock_timestamp() AS t FROM locked)
		UPDATE directory_runs r SET finished_at=t,
			error_code=CASE WHEN stamp.started_at+$3::interval <= t THEN 'timeout' ELSE $2 END
		FROM stamp WHERE r.id=stamp.id AND r.finished_at IS NULL`, id, code, directoryRunTimeout)
	return err
}
