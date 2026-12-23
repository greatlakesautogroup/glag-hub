package main

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

func startSession(t *testing.T, db postgres, user identity, token string) {
	t.Helper()
	if err := db.start(t.Context(), user, token, ""); err != nil {
		t.Fatal(err)
	}
}

func checkSession(t *testing.T, db postgres, token string, wantRoot bool) profile {
	t.Helper()
	p, err := db.current(t.Context(), token)
	if err != nil || slices.Contains(p.Actions["global"], actionHubGrantsReplace) != wantRoot {
		t.Fatalf("session %q: actions=%v, want Root=%v: %v", token, p.Actions, wantRoot, err)
	}
	return p
}

func userAtRevision(t *testing.T, pool *pgxpool.Pool, subject string, want int) userID {
	t.Helper()
	var id userID
	var revision int
	err := pool.QueryRow(t.Context(), `
		SELECT u.id, u.grant_revision FROM users u JOIN user_accounts a ON a.user_id = u.id
		WHERE a.provider = 'google' AND a.external_id = $1`, subject).Scan(&id, &revision)
	if err != nil || id == "" || revision != want {
		t.Fatalf("user %q: id %q, revision %d, want %d: %v", subject, id, revision, want, err)
	}
	return id
}

func TestFreshDirectory(t *testing.T) {
	db := directoryDB(t)
	var ready bool
	err := db.pool.QueryRow(t.Context(), `
		SELECT google_customer_id IS NULL AND entra_tenant_id IS NULL AND next_due_at <= clock_timestamp()
			AND EXISTS (SELECT FROM hub_roles WHERE code='root' AND builtin)
			AND NOT EXISTS (SELECT FROM users)
			AND NOT EXISTS (SELECT FROM user_accounts)
			AND NOT EXISTS (SELECT FROM hub_sessions)
			AND NOT EXISTS (SELECT FROM hub_grants)
			AND NOT EXISTS (SELECT FROM directory_runs)
			AND NOT EXISTS (SELECT FROM account_events)
			AND NOT EXISTS (SELECT FROM account_separations)
			AND NOT EXISTS (SELECT FROM account_keys)
		FROM directory_state WHERE id=1`).Scan(&ready)
	if err != nil || !ready {
		t.Fatalf("expected an empty directory with an unbound, due schedule and Root role: %v", err)
	}
}

func TestSameAddressSignIn(t *testing.T) {
	db, root := administrationDB(t)
	other := identity{Name: "B", Subject: "b", Domain: domain, Verified: true, Email: testEmail}
	startSession(t, db, other, "b")
	second := checkSession(t, db, "b", false)
	if second.ID == root || second.Email != testEmail {
		t.Fatalf("same address resolved to the wrong user: %+v", second)
	}
	before := decisionState(t, db)
	execSQL(t, db.pool, schema)
	if decisionState(t, db) != before {
		t.Fatal("startup changed users, grants, sessions or history")
	}
	other.Email = "new@" + domain
	startSession(t, db, other, "renamed")
	if current := checkSession(t, db, "b", false); current.ID != second.ID || current.Email != other.Email {
		t.Fatalf("address update changed ownership: %+v", current)
	}
	if current := checkSession(t, db, "a", true); current.ID != root || current.Email != testEmail {
		t.Fatalf("address update affected Root: %+v", current)
	}
}

func TestInitialRoot(t *testing.T) {
	pool := testPostgres(t)
	execSQL(t, pool, schema)
	disabled := postgres{pool: pool}
	db := postgres{pool: pool, bootstrapRootEmail: testEmail}
	user := identity{Name: "a", Subject: "a", Domain: domain, Verified: true, Email: testEmail}
	other := identity{Name: "b", Subject: "b", Domain: domain, Verified: true, Email: "other@" + domain}
	startSession(t, disabled, user, "unset")
	checkSession(t, disabled, "unset", false)
	userAtRevision(t, pool, user.Subject, 0)
	startSession(t, db, other, "other")
	checkSession(t, db, "other", false)
	userAtRevision(t, pool, other.Subject, 0)

	startSession(t, db, user, "configured")
	checkSession(t, db, "configured", true)
	checkSession(t, db, "unset", true)
	checkSession(t, db, "other", false)
	startSession(t, db, user, "repeat")
	startSession(t, disabled, user, "removed")
	checkSession(t, disabled, "removed", true)
	userAtRevision(t, pool, user.Subject, 1)

	execSQL(t, pool, `
		UPDATE hub_grants SET user_id = (SELECT user_id FROM user_accounts WHERE external_id = 'b') WHERE role = 'root';
		UPDATE users SET grant_revision = grant_revision + 1`)
	checkSession(t, db, "other", true)
	checkSession(t, db, "configured", false)
	startSession(t, db, user, "demoted")
	checkSession(t, db, "demoted", false)
	userAtRevision(t, pool, user.Subject, 2)
	userAtRevision(t, pool, other.Subject, 1)
}

func TestConcurrentBootstrap(t *testing.T) {
	pool := testPostgres(t)
	execSQL(t, pool, schema)
	db := postgres{pool: pool, bootstrapRootEmail: testEmail}
	ctx, cancel := context.WithTimeout(t.Context(), postgresTestTimeout)
	defer cancel()
	tx := holdGrants(t, ctx, db)
	subjects := []string{"a", "b"}
	started := make(chan error, len(subjects))
	for _, subject := range subjects {
		go func() {
			user := identity{Name: subject, Subject: subject, Domain: domain, Verified: true, Email: testEmail}
			started <- db.start(ctx, user, subject, "")
		}()
	}
	waitForWriters(t, ctx, tx, len(subjects))
	if err := tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	for range subjects {
		if err := <-started; err != nil {
			t.Fatal(err)
		}
	}
	var root, other string
	err := pool.QueryRow(ctx, `
		SELECT
			(SELECT external_id FROM user_accounts JOIN hub_grants USING (user_id) JOIN users ON users.id = user_id
			 WHERE role = 'root' AND grant_revision = 1
			   AND rooftop_id IS NULL AND dealership_id IS NULL AND scope_kind = 'global'),
			(SELECT external_id FROM user_accounts JOIN users ON users.id = user_id WHERE grant_revision = 0)`).Scan(&root, &other)
	if err != nil {
		t.Fatalf("expected one Root at revision 1 and one employee at revision 0: %v", err)
	}
	checkSession(t, db, root, true)
	checkSession(t, db, other, false)
}

func TestBootstrapRollback(t *testing.T) {
	pool := testPostgres(t)
	execSQL(t, pool, schema)
	db := postgres{pool: pool, bootstrapRootEmail: testEmail}
	previous := identity{Name: "a", Subject: "a", Domain: domain, Verified: true, Email: "old@" + domain}
	startSession(t, db, previous, "previous")
	checkFailure := rejectNextWrite(t, pool, "hub_sessions")
	user := identity{Name: previous.Name, Subject: previous.Subject, Domain: domain, Verified: true, Email: testEmail}
	checkFailure(db.start(t.Context(), user, "new", "previous"))
	if p := checkSession(t, db, "previous", false); p.Email != previous.Email {
		t.Fatalf("rolled back email changed to %q", p.Email)
	}
	userAtRevision(t, pool, user.Subject, 0)
	if _, err := db.current(t.Context(), "new"); !errors.Is(err, pgx.ErrNoRows) {
		t.Fatalf("expected missing session, got %v", err)
	}
	if err := db.start(t.Context(), user, "new", "previous"); err != nil {
		t.Fatal(err)
	}
	checkSession(t, db, "new", true)
	userAtRevision(t, pool, user.Subject, 1)
}
