package main

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
)

const fixtureEntra = "00000000-0000-4000-8000-000000000011"

func directoryFixture() directorySnapshot {
	const email = "shared@example.test"
	return directorySnapshot{
		GoogleCustomerID: readerCustomer, EntraTenantID: readerTenant,
		Google: map[string]googleRecord{"g": {DisplayName: "Google Owner", Email: email, State: "active"}},
		Entra:  map[string]entraRecord{fixtureEntra: {DisplayName: "Graph Profile", UPN: email, UserType: "Member", State: "active"}},
	}
}

func claimedRun(t *testing.T, db postgres) runID {
	t.Helper()
	var id runID
	err := db.pool.QueryRow(t.Context(), `INSERT INTO directory_runs (trigger,queued_at,started_at)
		VALUES ('daily', statement_timestamp(), clock_timestamp()) RETURNING id`).Scan(&id)
	if err != nil {
		t.Fatal(err)
	}
	return id
}

func publishSnapshot(t *testing.T, db postgres, snapshot directorySnapshot) syncCounts {
	t.Helper()
	id := claimedRun(t, db)
	counts, err := db.publish(t.Context(), id, snapshot)
	if err != nil {
		t.Fatal(err)
	}
	var recorded syncCounts
	err = db.pool.QueryRow(t.Context(), `SELECT counts FROM directory_runs
		WHERE id=$1 AND started_at IS NOT NULL AND finished_at IS NOT NULL AND error_code IS NULL`, id).Scan(&recorded)
	if err != nil || recorded != counts {
		t.Fatalf("recorded %+v returned %+v: %v", recorded, counts, err)
	}
	return counts
}

func directoryDB(t *testing.T) postgres {
	t.Helper()
	db := postgres{pool: testPostgres(t)}
	execSQL(t, db.pool, schema)
	return db
}

func TestPublicationPermutations(t *testing.T) {
	sources := testDirectorySources(t)
	workspace := sources.workspaceReader()
	entra := sources.entraReader()
	for _, order := range []string{"gab", "gba", "agb", "abg", "bga", "bag"} {
		for _, duplicate := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/duplicate=%t", order, duplicate), func(t *testing.T) {
				db := directoryDB(t)
				snapshot := directorySnapshot{readerCustomer, readerTenant, map[string]googleRecord{}, map[string]entraRecord{}}
				other := graphUser
				if !duplicate {
					other = strings.Replace(graphUser, "000000000001", "000000000002", 1)
				}
				rows := map[rune]string{'a': graphUser, 'b': other}
				for _, source := range order {
					var err error
					if source == 'g' {
						err = workspace.addRows(t.Context(), snapshot.Google, []byte("["+workspaceUser+"]"))
					} else {
						err = entra.addRows(t.Context(), snapshot.Entra, []byte("["+rows[source]+"]"))
					}
					if err != nil {
						t.Fatal(err)
					}
				}
				want, pairs := syncCounts{Google: 1, Entra: 2, UsersCreated: 3, ReviewUsers: 3}, 6
				if duplicate {
					want, pairs = syncCounts{Google: 1, Entra: 1, UsersCreated: 1, AutoLinked: 1}, 0
				}
				if got := publishSnapshot(t, db, snapshot); got != want {
					t.Fatalf("counts %+v want %+v", got, want)
				}
				var got int
				if err := db.pool.QueryRow(t.Context(), "SELECT count(*) FROM account_matches").Scan(&got); err != nil || got != pairs {
					t.Fatal(got, err)
				}
			})
		}
	}
}

func TestPublicationReplay(t *testing.T) {
	db := directoryDB(t)
	s := directoryFixture()
	if got := publishSnapshot(t, db, s); got != (syncCounts{Google: 1, Entra: 1, UsersCreated: 1, AutoLinked: 1}) {
		t.Fatal(got)
	}
	var owner, google, entra string
	var seen time.Time
	err := db.pool.QueryRow(t.Context(), `SELECT u.id,g.id,e.id,g.last_seen_at FROM users u
		JOIN user_accounts g ON g.user_id=u.id AND g.provider='google'
		JOIN user_accounts e ON e.user_id=u.id AND e.provider='entra'
		WHERE u.name='Google Owner' AND u.account_revision=1 AND u.first_signed_in_at IS NULL
		AND EXISTS(SELECT FROM account_events WHERE account_id=g.id AND kind='discovered' AND to_user_id=u.id)
		AND EXISTS(SELECT FROM account_events WHERE account_id=e.id AND other_account_id=g.id AND kind='autoLinked' AND to_user_id=u.id)`).Scan(&owner, &google, &entra, &seen)
	if err != nil {
		t.Fatal(err)
	}
	execSQL(t, db.pool, schema)
	if got := publishSnapshot(t, db, s); got != (syncCounts{Google: 1, Entra: 1}) {
		t.Fatal(got)
	}
	var unchanged bool
	err = db.pool.QueryRow(t.Context(), `SELECT count(*)=2 AND min(a.last_seen_at)>$4 AND max(u.account_revision)=1
		AND (SELECT count(*) FROM account_events)=2
		FROM user_accounts a JOIN users u ON u.id=a.user_id WHERE a.id IN ($1,$2) AND u.id=$3`, google, entra, owner, seen).Scan(&unchanged)
	if err != nil || !unchanged {
		t.Fatal(unchanged, err)
	}
	s.Google["g"] = googleRecord{Email: "changed@example.test", DisplayName: "Rename", State: "suspended"}
	s.Entra[fixtureEntra] = entraRecord{UPN: "different@tenant.test", DisplayName: "Entra Rename", State: "disabled", UserType: "Guest"}
	publishSnapshot(t, db, s)
	err = db.pool.QueryRow(t.Context(), `SELECT u.account_revision=2 AND u.name='Google Owner'
		AND (SELECT count(*) FROM user_accounts WHERE user_id=u.id)=2 FROM users u WHERE u.id=$1`, owner).Scan(&unchanged)
	if err != nil || !unchanged {
		t.Fatal(unchanged, err)
	}
}

func TestPublicationRollback(t *testing.T) {
	db := directoryDB(t)
	ctx := t.Context()
	run := claimedRun(t, db)
	s := directoryFixture()
	checkFailure := rejectNextWrite(t, db.pool, "directory_runs")
	_, publishErr := db.publish(ctx, run, s)
	checkFailure(publishErr)
	var pristine bool
	err := db.pool.QueryRow(ctx, `SELECT google_customer_id IS NULL AND entra_tenant_id IS NULL
		AND NOT EXISTS (SELECT FROM users) AND NOT EXISTS (SELECT FROM user_accounts)
		AND NOT EXISTS(SELECT FROM account_events) FROM directory_state`).Scan(&pristine)
	if err != nil || !pristine {
		t.Fatal(pristine, err)
	}
	if _, err := db.publish(ctx, run, s); err != nil {
		t.Fatal(err)
	}
	if _, err := db.publish(ctx, run, s); err != directoryTimeout {
		t.Fatal(err)
	}
	run = claimedRun(t, db)
	for _, change := range []string{"customer", "tenant"} {
		other := directoryFixture()
		if change == "customer" {
			other.GoogleCustomerID = "C0123"
		} else {
			other.EntraTenantID = testActorID
		}
		other.Google["g"] = googleRecord{DisplayName: "Refuse", Email: "x@test", State: "archived"}
		if _, err := db.publish(ctx, run, other); err != directoryConfiguration {
			t.Fatalf("accepted %s: %v", change, err)
		}
	}
	execSQL(t, db.pool, `UPDATE directory_runs SET queued_at=now()-$2::interval, started_at=now()-$2::interval WHERE id=$1`, run, directoryRunTimeout)
	if _, err := db.publish(ctx, run, s); err != directoryTimeout {
		t.Fatal(err)
	}
	err = db.pool.QueryRow(ctx, `SELECT count(*)=2 AND bool_and(state='active') FROM user_accounts`).Scan(&pristine)
	if err != nil || !pristine {
		t.Fatal(pristine, err)
	}
}

func TestPublicationSignIn(t *testing.T) {
	db := directoryDB(t)
	s := directoryFixture()
	claims := identity{Subject: "g", Name: "Login Name", Email: "login@" + domain, Domain: domain, Verified: true}
	id := claimedRun(t, db)
	startSession(t, db, claims, "login")
	if counts, err := db.publish(t.Context(), id, s); err != nil || counts.AutoLinked != 0 || counts.UsersCreated != 1 {
		t.Fatal(counts, err)
	}
	if got := checkSession(t, db, "login", false); got.Name != claims.Name || got.Email != claims.Email {
		t.Fatal(got)
	}
	owner := userAtRevision(t, db.pool, "g", 0)
	execSQL(t, db.pool, `INSERT INTO user_accounts(user_id,provider,external_id,display_name,email,state)
		VALUES ($1,'google','sibling','Sibling','sibling@other.test','active')`, owner)
	sibling := identity{Subject: "sibling", Name: "Sibling", Email: "sibling@other.test", Domain: domain, Verified: true}
	startSession(t, db, sibling, "sibling")
	s.Google = map[string]googleRecord{"sibling": {DisplayName: sibling.Name, Email: sibling.Email, State: "active"}}
	id = claimedRun(t, db)
	startSession(t, db, claims, "late")
	if counts, err := db.publish(t.Context(), id, s); err != nil || counts.NewlyMissing != 0 {
		t.Fatal(counts, err)
	}
	if got := publishSnapshot(t, db, s); got.NewlyMissing != 1 || got.ReviewUsers != 1 {
		t.Fatal(got)
	}
	startSession(t, db, claims, "missing")
	checkSession(t, db, "missing", false)
	if got := publishSnapshot(t, db, s); got.NewlyMissing != 0 || got.ReviewUsers != 1 {
		t.Fatal(got)
	}
	for _, state := range []string{"suspended", "archived"} {
		s.Google["g"] = googleRecord{DisplayName: claims.Name, Email: claims.Email, State: state}
		publishSnapshot(t, db, s)
		if _, err := db.current(t.Context(), "missing"); !errors.Is(err, pgx.ErrNoRows) {
			t.Fatal(err)
		}
		checkSession(t, db, "sibling", false)
		s.Google["g"] = googleRecord{DisplayName: claims.Name, Email: claims.Email, State: "active"}
		publishSnapshot(t, db, s)
		if _, err := db.current(t.Context(), "missing"); !errors.Is(err, pgx.ErrNoRows) {
			t.Fatal("revoked session returned", err)
		}
		startSession(t, db, claims, "missing")
	}
	var events int
	err := db.pool.QueryRow(t.Context(), `SELECT count(*) FROM account_events WHERE kind IN ('missing','returned')`).Scan(&events)
	if err != nil || events != 2 {
		t.Fatal(events, err)
	}
}

func TestConcurrentPublication(t *testing.T) {
	db := directoryDB(t)
	ctx, cancel := context.WithTimeout(t.Context(), postgresTestTimeout)
	defer cancel()
	id := claimedRun(t, db)
	tx := holdGrants(t, ctx, db)
	results := make(chan error, 2)
	go func() {
		_, err := db.publish(ctx, id, directoryFixture())
		results <- err
	}()
	go func() {
		results <- db.start(ctx, identity{Subject: "g", Name: "Login", Domain: domain, Verified: true, Email: "shared@example.test"}, "login", "")
	}()
	waitForWriters(t, ctx, tx, 2)
	if err := tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := <-results; err != nil {
			t.Fatal(err)
		}
	}
	p := checkSession(t, db, "login", false)
	var intact bool
	err := db.pool.QueryRow(ctx, `SELECT count(*)=2 AND bool_and(user_id=$1) AND (SELECT count(*) FROM users)=1
		AND (SELECT count(*) FROM account_events)=2 FROM user_accounts`, p.ID).Scan(&intact)
	if err != nil || !intact {
		t.Fatal(intact, err)
	}
}

func TestPublicationAfterManualReview(t *testing.T) {
	db := directoryDB(t)
	s := directoryFixture()
	s.Google["second"] = s.Google["g"]
	publishSnapshot(t, db, s)
	execSQL(t, db.pool, `
		UPDATE user_accounts SET user_id=(SELECT user_id FROM user_accounts WHERE external_id='g')
		WHERE provider='entra';
		UPDATE users u SET retired_at=now() WHERE NOT EXISTS (SELECT FROM user_accounts a WHERE a.user_id=u.id);
		INSERT INTO account_separations
		SELECT LEAST(a.id,b.id),GREATEST(a.id,b.id) FROM user_accounts a,user_accounts b
		WHERE a.external_id='second' AND b.external_id<>'second'`)
	owner := userAtRevision(t, db.pool, "g", 0)
	second := userAtRevision(t, db.pool, "second", 0)
	execSQL(t, db.pool, schema)
	for _, name := range []string{"Google Owner", "Another Name"} {
		g := s.Google["g"]
		g.DisplayName = name
		s.Google = map[string]googleRecord{"second": s.Google["second"], "g": g}
		if got := publishSnapshot(t, db, s); got != (syncCounts{Google: 2, Entra: 1}) {
			t.Fatal(got)
		}
		var unchanged bool
		err := db.pool.QueryRow(t.Context(), `SELECT (SELECT count(*) FROM user_accounts WHERE user_id=$1)=2
			AND (SELECT count(*) FROM account_separations)=2 AND NOT EXISTS(SELECT FROM account_matches)
			AND (SELECT count(*) FROM account_events)=3 AND EXISTS(SELECT FROM user_accounts WHERE user_id=$2 AND external_id='second')`, owner, second).Scan(&unchanged)
		if err != nil || !unchanged {
			t.Fatal(unchanged, err)
		}
	}
}

func TestPublicationInterruptedBeforeLookup(t *testing.T) {
	db := directoryDB(t)
	id := claimedRun(t, db)
	expired, stop := context.WithTimeout(t.Context(), 0)
	defer stop()
	canceled, cancel := context.WithCancel(t.Context())
	cancel()
	for ctx, want := range map[context.Context]directoryFailure{expired: directoryTimeout, canceled: directoryShutdown} {
		if _, err := db.publish(ctx, id, directoryFixture()); !errors.Is(err, want) {
			t.Errorf("publish with %v: got %v, want %v", ctx.Err(), err, want)
		}
	}
	if _, err := db.publish(t.Context(), id, directoryFixture()); err != nil {
		t.Fatal(err)
	}
}

func TestPublicationExpiresWhileWaiting(t *testing.T) {
	db := directoryDB(t)
	ctx, cancel := context.WithTimeout(t.Context(), postgresTestTimeout)
	defer cancel()
	id := claimedRun(t, db)
	tx := holdGrants(t, ctx, db)
	result := make(chan error, 1)
	go func() {
		_, err := db.publish(ctx, id, directoryFixture())
		result <- err
	}()
	waitForWriters(t, ctx, tx, 1)
	_, err := tx.Exec(ctx, `UPDATE directory_runs SET queued_at=now()-$2::interval, started_at=now()-$2::interval WHERE id=$1`, id, directoryRunTimeout)
	if err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	if err := <-result; err != directoryTimeout {
		t.Fatal(err)
	}
	var intact bool
	err = db.pool.QueryRow(ctx, `SELECT google_customer_id IS NULL AND NOT EXISTS(SELECT FROM user_accounts) FROM directory_state`).Scan(&intact)
	if err != nil || !intact {
		t.Fatal(intact, err)
	}
}

func TestPublicationRootEligibility(t *testing.T) {
	db, owner := administrationDB(t)
	s := directoryFixture()
	s.Google["a"] = googleRecord{Email: testEmail, DisplayName: "Administrator", State: "suspended"}
	run := claimedRun(t, db)
	checkFailure := rejectNextWrite(t, db.pool, "account_events")
	_, publishErr := db.publish(t.Context(), run, s)
	checkFailure(publishErr)
	checkSession(t, db, "a", true)
	if _, err := db.publish(t.Context(), run, s); err != nil {
		t.Fatal(err)
	}
	if _, err := db.current(t.Context(), "a"); !errors.Is(err, pgx.ErrNoRows) {
		t.Fatal(err)
	}
	var usable, stored int
	err := db.pool.QueryRow(t.Context(), `SELECT (`+usableRootsQuery+`),
	    (SELECT count(*) FROM hub_grants WHERE role='root' AND user_id=$2)`, domain, owner).Scan(&usable, &stored)
	if err != nil || usable != 0 || stored != 1 {
		t.Fatal(usable, stored, err)
	}
}
