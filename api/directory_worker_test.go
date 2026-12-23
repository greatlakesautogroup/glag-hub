package main

import (
	"context"
	"errors"
	"io"
	"net/http"
	"testing"
	"testing/synctest"
	"time"
)

func TestDirectoryConfiguration(t *testing.T) {
	testDirectorySources(t)
	for value, want := range map[string]directoryMode{"true": syncEnabled, "false": syncDisabled, "yes": syncConfiguration, "1": syncConfiguration, "TRUE": syncConfiguration} {
		t.Setenv("DIRECTORY_SYNC_ENABLED", value)
		mode, sources := configuredDirectory()
		if mode != want || (mode == syncEnabled) != (sources.workspace != nil && sources.entra != nil) {
			t.Fatalf("%q: %v", value, mode)
		}
	}
}

func workerStatus(t *testing.T, db postgres) syncStatus {
	t.Helper()
	result, err := db.syncStatus(t.Context(), "a")
	if err != nil {
		t.Fatal(err)
	}
	return result
}

func TestDirectoryWorkerCadence(t *testing.T) {
	db, actor := administrationDB(t)
	db.syncMode = syncEnabled
	ctx, cancel := context.WithTimeout(t.Context(), postgresTestTimeout)
	defer cancel()
	claims := make(chan runID, 2)
	for range cap(claims) {
		go func() {
			id, remaining, err := db.claimDirectory(ctx, true)
			if err != nil || id != "" && (remaining <= 0 || remaining > directoryRunTimeout) {
				t.Errorf("claim %q remaining %v: %v", id, remaining, err)
			}
			claims <- id
		}()
	}
	first, second := <-claims, <-claims
	status := workerStatus(t, db)
	if (first == "") == (second == "") || status.Current == nil ||
		status.Current.ID != first+second || status.Current.Trigger != "daily" || status.Current.State != "running" ||
		status.NextDueAt.Sub(status.Current.QueuedAt) != 24*time.Hour {
		t.Fatalf("claims %q/%q current %+v", first, second, status.Current)
	}
	id := status.Current.ID
	sources := testDirectorySources(t)
	db.sources = fakeDirectory(t, sources, func(w http.ResponseWriter, r *http.Request) {
		if r.Host == graphHost {
			http.Error(w, "private tenant details", http.StatusForbidden)
			return
		}
		io.WriteString(w, workspacePage)
	})
	db.runDirectory(ctx, id, directoryRunTimeout)
	restarted := postgres{pool: db.pool, syncMode: syncEnabled}
	if id, _, err := restarted.claimDirectory(ctx, true); err != nil || id != "" {
		t.Fatal(id, err)
	}
	failure := workerStatus(t, restarted)
	if failure.Current != nil || failure.Latest == nil || failure.Latest.ID != id || *failure.Latest.ErrorCode != entraFailure ||
		failure.Latest.Counts != nil || failure.LastSuccessAt != nil || !failure.NextDueAt.Equal(*status.NextDueAt) {
		t.Fatalf("after restart %+v", failure)
	}
	clicks := make(chan error, 2)
	for range cap(clicks) {
		go func() {
			_, err := restarted.enqueueSync(ctx, writeActor{"a", actor})
			clicks <- err
		}()
	}
	one, two := <-clicks, <-clicks
	if !(one == nil && errors.Is(two, errSyncBusy) || two == nil && errors.Is(one, errSyncBusy)) {
		t.Fatal(one, two)
	}
	queued := workerStatus(t, restarted)
	if queued.Current == nil || queued.Current.State != "queued" || queued.Current.Trigger != "manual" || !queued.NextDueAt.Equal(*status.NextDueAt) {
		t.Fatalf("manual enqueue %+v", queued)
	}
	var savedActor userID
	if err := db.pool.QueryRow(ctx, `SELECT actor_id FROM directory_runs WHERE id=$1`, queued.Current.ID).Scan(&savedActor); err != nil || savedActor != actor {
		t.Fatal(savedActor, err)
	}
	id, remaining, err := restarted.claimDirectory(ctx, true)
	if err != nil || id != queued.Current.ID {
		t.Fatal(id, err)
	}
	restarted.sources = fakeDirectory(t, sources, func(w http.ResponseWriter, r *http.Request) {
		if r.Host == graphHost {
			io.WriteString(w, graphPage)
			return
		}
		io.WriteString(w, workspacePage)
	})
	restarted.runDirectory(ctx, id, remaining)
	if err := restarted.failRun(ctx, id, directoryShutdown); err != nil {
		t.Fatal(err)
	}
	completed := workerStatus(t, restarted)
	if completed.Current != nil || completed.Latest == nil || completed.Latest.State != "succeeded" ||
		completed.Latest.Counts == nil || completed.Latest.Counts.Google != 1 || completed.Latest.Counts.Entra != 1 ||
		!completed.LastSuccessAt.Equal(*completed.Latest.FinishedAt) || !completed.NextDueAt.Equal(*status.NextDueAt) {
		t.Fatalf("recovery %+v", completed.Latest)
	}
	execSQL(t, db.pool, `UPDATE directory_state SET next_due_at=clock_timestamp()`)
	if id, _, err := restarted.claimDirectory(ctx, true); err != nil || id == "" {
		t.Fatal(id, err)
	}
	next := workerStatus(t, restarted)
	if next.Current.Trigger != "daily" || next.NextDueAt.Sub(next.Current.QueuedAt) != 24*time.Hour {
		t.Fatal(next)
	}
}

func TestDirectoryWorkerExpiry(t *testing.T) {
	db, actor := administrationDB(t)
	db.syncMode = syncEnabled
	ctx, cancel := context.WithTimeout(t.Context(), postgresTestTimeout)
	defer cancel()
	execSQL(t, db.pool, `UPDATE directory_state SET next_due_at=clock_timestamp()+interval '1 hour'`)
	manual, err := db.enqueueSync(ctx, writeActor{"a", actor})
	if err != nil {
		t.Fatal(err)
	}
	tx := holdGrants(t, ctx, db)
	result := make(chan error, 1)
	go func() {
		id, _, err := db.claimDirectory(ctx, true)
		if id != "" {
			t.Error("claimed expired queue")
		}
		result <- err
	}()
	waitForWriters(t, ctx, tx, 1)
	if _, err := tx.Exec(ctx, `UPDATE directory_runs SET queued_at=clock_timestamp()-interval '2 minutes' WHERE id=$1`, manual.Run.ID); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	if err := <-result; err != nil {
		t.Fatal(err)
	}
	expired := workerStatus(t, db)
	if expired.Current != nil || expired.Latest.ID != manual.Run.ID || expired.Latest.StartedAt != nil || *expired.Latest.ErrorCode != directoryTimeout {
		t.Fatal(expired)
	}
	old := claimedRun(t, db)
	execSQL(t, db.pool, `UPDATE directory_runs SET started_at=clock_timestamp()-interval '10 minutes',
		queued_at=clock_timestamp()-interval '11 minutes' WHERE id=$1`, old)
	if err := db.failRun(ctx, old, googleFailure); err != nil {
		t.Fatal(err)
	}
	if *workerStatus(t, db).Latest.ErrorCode != directoryTimeout {
		t.Fatal("late error replaced timeout")
	}
	abandoned := claimedRun(t, db)
	execSQL(t, db.pool, `UPDATE directory_runs SET started_at=clock_timestamp()-interval '11 minutes',
		queued_at=clock_timestamp()-interval '12 minutes' WHERE id=$1`, abandoned)
	replacement, err := db.enqueueSync(ctx, writeActor{"a", actor})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.publish(ctx, abandoned, directoryFixture()); err != directoryTimeout {
		t.Fatal(err)
	}
	recovered := workerStatus(t, db)
	if recovered.Current.ID != replacement.Run.ID || recovered.Latest.ID != abandoned || *recovered.Latest.ErrorCode != directoryTimeout {
		t.Fatal(recovered)
	}
	for _, mode := range []directoryMode{syncDisabled, syncConfiguration} {
		db.syncMode = mode
		if id, _, err := db.claimDirectory(ctx, true); err != nil || id != "" {
			t.Fatal(id, err)
		}
		checkSession(t, db, "a", true)
	}
	execSQL(t, db.pool, `UPDATE directory_runs SET queued_at=clock_timestamp()-interval '3 minutes' WHERE finished_at IS NULL`)
	if id, _, err := db.claimDirectory(ctx, true); err != nil || id != "" || workerStatus(t, db).Current != nil {
		t.Fatal(id, err)
	}
}

func TestDirectoryWorkerCancellation(t *testing.T) {
	db, _ := administrationDB(t)
	db.syncMode = syncEnabled
	db.sources = testDirectorySources(t)
	started := make(chan struct{})
	db.sources.transport = tokenTransport(func(req *http.Request) (*http.Response, error) {
		close(started)
		<-req.Context().Done()
		return nil, req.Context().Err()
	})
	ctx, stop := context.WithCancel(t.Context())
	defer stop()
	done := make(chan struct{})
	go func() {
		defer close(done)
		db.directoryWorker(ctx)
	}()
	select {
	case <-started:
	case <-time.After(postgresTestTimeout):
		t.Fatal("worker did not start")
	}
	status := workerStatus(t, db)
	if status.Current == nil || status.Current.State != "running" {
		t.Fatal("claim not committed before provider call")
	}
	checkSession(t, db, "a", true)
	stop()
	select {
	case <-done:
	case <-time.After(shutdownTimeout):
		t.Fatal("worker failed to stop")
	}
	failed := workerStatus(t, db)
	if failed.Current != nil || failed.Latest.ID != status.Current.ID || *failed.Latest.ErrorCode != directoryShutdown {
		t.Fatal(failed)
	}
}

func TestDirectoryWorkerShutdownBound(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		done := make(chan struct{})
		start := time.Now()
		if shutdownHub(&http.Server{}, done, func() {}) || time.Since(start) != 10*time.Second {
			t.Fatalf("shutdown duration %v", time.Since(start))
		}
		close(done)
	})
}

func TestEnqueueSessionExpiresDuringScheduleLock(t *testing.T) {
	db, actor := administrationDB(t)
	db.syncMode = syncEnabled
	expireDuringTargetLock(t, db, "SELECT FROM directory_state FOR UPDATE", func(ctx context.Context) error {
		_, err := db.enqueueSync(ctx, writeActor{"a", actor})
		return err
	})
	var queued bool
	if err := db.pool.QueryRow(t.Context(), "SELECT EXISTS (SELECT FROM directory_runs)").Scan(&queued); err != nil || queued {
		t.Fatalf("expired session queued a run: %t, %v", queued, err)
	}
}
