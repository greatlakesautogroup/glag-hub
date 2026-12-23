package main

import (
	"context"
	"crypto/rand"
	"errors"
	"os"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
	"golang.org/x/oauth2"
)

const postgresTestTimeout = 20 * time.Second

func testPostgresConfig(t *testing.T) *pgxpool.Config {
	t.Helper()
	url := os.Getenv("TEST_DATABASE_URL")
	if url == "" {
		t.Skip("set TEST_DATABASE_URL to run the PostgreSQL integration test")
	}
	cfg, err := pgxpool.ParseConfig(url)
	if err != nil {
		t.Fatal("Invalid test database configuration")
	}
	return cfg
}

func testPostgres(t *testing.T) *pgxpool.Pool {
	t.Helper()
	cfg := testPostgresConfig(t)
	name := pgx.Identifier{"hub_test_" + rand.Text()}.Sanitize()
	cfg.ConnConfig.RuntimeParams["search_path"] = name
	pool, err := pgxpool.NewWithConfig(t.Context(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	execSQL(t, pool, "CREATE SCHEMA "+name)
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), postgresTestTimeout)
		defer cancel()
		if _, err := pool.Exec(ctx, "DROP SCHEMA "+name+" CASCADE"); err != nil {
			t.Error(err)
		}
	})
	return pool
}

func execSQL(t *testing.T, pool *pgxpool.Pool, sql string, args ...any) {
	t.Helper()
	if _, err := pool.Exec(t.Context(), sql, args...); err != nil {
		t.Fatal(err)
	}
}

func rejectNextWrite(t *testing.T, pool *pgxpool.Pool, table string) func(error) {
	t.Helper()
	execSQL(t, pool, `
		CREATE SEQUENCE write_attempt;
		CREATE FUNCTION reject_write() RETURNS trigger LANGUAGE plpgsql AS $$
		BEGIN
			RAISE EXCEPTION 'injected write failure' USING TABLE = TG_TABLE_NAME;
		END $$;
		CREATE TRIGGER reject_write BEFORE INSERT OR UPDATE ON `+pgx.Identifier{table}.Sanitize()+`
		FOR EACH ROW WHEN (nextval('write_attempt') = 1) EXECUTE FUNCTION reject_write()`)
	return func(err error) {
		t.Helper()
		if failure, ok := errors.AsType[*pgconn.PgError](err); !ok || failure.Code != "P0001" || failure.TableName != table {
			t.Fatalf("expected rejected write to %s, got %v", table, err)
		}
	}
}

func startWaitingReplay(t *testing.T, ctx context.Context, pool *pgxpool.Pool, tx pgx.Tx) <-chan error {
	t.Helper()
	done := make(chan error, 1)
	go func() {
		_, err := pool.Exec(ctx, schema)
		done <- err
	}()
	waitForLock(t, ctx, tx, done)
	return done
}

func waitForLock(t *testing.T, ctx context.Context, tx pgx.Tx, done <-chan error) {
	t.Helper()
	for {
		var blocked bool
		err := tx.QueryRow(ctx, `
			SELECT EXISTS (SELECT FROM pg_locks
				WHERE NOT granted AND pg_backend_pid() = ANY(pg_blocking_pids(pid)))`).Scan(&blocked)
		if err != nil {
			t.Fatal(err)
		}
		if blocked {
			return
		}
		select {
		case err := <-done:
			t.Fatalf("operation finished before the other transaction committed: %v", err)
		case <-time.After(time.Millisecond):
		}
	}
}

func TestConcurrentSchemaStartup(t *testing.T) {
	pool := testPostgres(t)
	ctx, cancel := context.WithTimeout(t.Context(), postgresTestTimeout)
	defer cancel()
	tx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)
	if _, err := tx.Exec(ctx, schema); err != nil {
		t.Fatal(err)
	}
	done := startWaitingReplay(t, ctx, pool, tx)
	if err := tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

func TestSchemaDuringSignIn(t *testing.T) {
	pool := testPostgres(t)
	execSQL(t, pool, schema)
	ctx, cancel := context.WithTimeout(t.Context(), postgresTestTimeout)
	defer cancel()
	tx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)
	if err := lockGrants(ctx, tx); err != nil {
		t.Fatal(err)
	}
	_, err = tx.Exec(ctx, `
		WITH owner AS (INSERT INTO users (name, first_signed_in_at) VALUES ('A', now()) RETURNING id)
		INSERT INTO user_accounts (user_id, provider, external_id, email, display_name, state, verified_domain)
		SELECT id, 'google', 'a', $1, 'A', 'unobserved', $2 FROM owner`, testEmail, domain)
	if err != nil {
		t.Fatal(err)
	}
	done := startWaitingReplay(t, ctx, pool, tx)
	_, err = tx.Exec(ctx, `
		INSERT INTO hub_sessions (token_hash, account_id, user_id, expires_at)
		SELECT $1, id, user_id, now() + interval '1 hour' FROM user_accounts`, digest("new"))
	if err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	checkSession(t, postgres{pool: pool}, "new", false)
}

func TestPostgresSessions(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), postgresTestTimeout)
	defer cancel()
	pool := testPostgres(t)
	execSQL(t, pool, schema)
	db := postgres{pool: pool}
	user := identity{Subject: "a", Name: "Taylor", Email: "t@" + domain, Domain: domain, Verified: true}
	first, next := oauth2.GenerateVerifier(), oauth2.GenerateVerifier()
	if err := db.start(ctx, user, first, ""); err != nil {
		t.Fatal(err)
	}
	before, err := db.current(ctx, first)
	if err != nil || before.ExpiresAt.Sub(before.SignedInAt) != sessionTTL {
		t.Fatal("unexpected initial session", err)
	}
	user.Email = "changed@" + domain
	if err := db.start(ctx, user, next, first); err != nil {
		t.Fatal(err)
	}
	after, err := db.current(ctx, next)
	if err != nil || !after.JoinedAt.Equal(before.JoinedAt) || after.Email != user.Email {
		t.Fatal("expected stable membership across email changes", err)
	}
	checkMissing := func(token string) {
		t.Helper()
		if _, err := db.current(ctx, token); !errors.Is(err, pgx.ErrNoRows) {
			t.Fatal("expected no matching session", err)
		}
	}
	checkMissing(first)
	execSQL(t, pool, "UPDATE user_accounts SET verified_domain = 'other.test' WHERE external_id = $1", user.Subject)
	checkMissing(next)
	execSQL(t, pool, "UPDATE user_accounts SET verified_domain = $2 WHERE external_id = $1", user.Subject, user.Domain)
	checkSession(t, db, next, false)
	execSQL(t, pool, `UPDATE hub_sessions SET signed_in_at = now() - interval '9 hours' WHERE token_hash = $1`, digest(next))
	checkMissing(next)
	if _, err := pool.Exec(ctx, `UPDATE hub_sessions SET signed_in_at = now() - interval '2 hours',
		expires_at = now() - interval '1 hour' WHERE token_hash = $1`, digest(next)); err != nil {
		t.Fatal(err)
	}
	checkMissing(next)
	if err := db.start(ctx, user, first, ""); err != nil {
		t.Fatal(err)
	}
	if err := db.end(ctx, first); err != nil {
		t.Fatal(err)
	}
	checkMissing(first)
}

func TestLoginBeforeImport(t *testing.T) {
	pool := testPostgres(t)
	execSQL(t, pool, schema)
	db := postgres{pool: pool}
	ctx, cancel := context.WithTimeout(t.Context(), postgresTestTimeout)
	defer cancel()
	claims, ok := (identity{Subject: "new", Domain: domain, Email: testEmail, Verified: true}).forDomain(domain)
	if !ok {
		t.Fatal("expected verified identity")
	}
	tx := holdGrants(t, ctx, db)
	tokens := []string{"first", "second"}
	results := make(chan error, len(tokens))
	for _, token := range tokens {
		go func() { results <- db.start(ctx, claims, token, "") }()
	}
	waitForWriters(t, ctx, tx, len(tokens))
	var blockedAt time.Time
	if err := tx.QueryRow(ctx, "SELECT clock_timestamp()").Scan(&blockedAt); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	for range tokens {
		if err := <-results; err != nil {
			t.Fatal(err)
		}
	}
	var owner userID
	err := pool.QueryRow(ctx, `
		SELECT u.id FROM users u JOIN user_accounts a ON u.id = a.user_id
		WHERE a.provider = 'google' AND a.external_id = $1 AND a.state = 'unobserved'
		  AND a.last_seen_at IS NULL AND a.missing_since IS NULL AND a.verified_domain = $2
		  AND u.created_at = u.first_signed_in_at AND a.created_at = u.created_at
		  AND u.first_signed_in_at >= $4
		  AND (u.first_signed_in_at, a.last_login_at) = (
		      SELECT min(signed_in_at), max(signed_in_at) FROM hub_sessions WHERE account_id = a.id
		  )
		  AND u.name = 'test' AND a.display_name = u.name AND a.email = $3
		  AND u.grant_revision = 0 AND u.account_revision = 1
		  AND (SELECT count(*) FROM users) = 1 AND (SELECT count(*) FROM user_accounts) = 1
		  AND NOT EXISTS (SELECT FROM hub_grants)`, claims.Subject, domain, testEmail, blockedAt).Scan(&owner)
	if err != nil {
		t.Fatal(err)
	}
	for _, token := range tokens {
		p := checkSession(t, db, token, false)
		if p.ID != owner || p.JoinedAt.Location() != time.UTC || p.SignedInAt.Location() != time.UTC || p.ExpiresAt.Location() != time.UTC {
			t.Fatalf("unexpected owner or timestamps: %+v", p)
		}
	}
}

func TestImportedOwnerSessions(t *testing.T) {
	pool := testPostgres(t)
	execSQL(t, pool, schema)
	execSQL(t, pool, "INSERT INTO users (id, name, created_at) VALUES ($1, 'Owner', now() - interval '1 day')", testActorID)
	execSQL(t, pool, `
		INSERT INTO user_accounts (user_id, provider, external_id, display_name, email, state)
		VALUES ($1, 'google', 'a', 'Imported A', 'imported@example.test', 'active'),
		       ($1, 'google', 'b', 'Imported B', 'other@example.test', 'active')`, testActorID)
	execSQL(t, pool, "INSERT INTO hub_grants (user_id, role, scope_kind) VALUES ($1, 'root', 'global')", testActorID)
	db := postgres{pool: pool, bootstrapRootEmail: testEmail}
	a := identity{Subject: "a", Domain: domain, Verified: true, Email: testEmail, Name: "Verified A", Picture: "https://lh3.googleusercontent.com/photo"}
	b := identity{Subject: "b", Domain: domain, Verified: true, Email: "second@" + domain, Name: "Verified B"}
	startSession(t, db, a, "first")
	startSession(t, db, b, "second")
	first, second := checkSession(t, db, "first", true), checkSession(t, db, "second", true)
	if first.ID != testActorID || second.ID != first.ID || first.Name != "Owner" || second.Name != first.Name ||
		!first.JoinedAt.Equal(first.SignedInAt) || !second.JoinedAt.Equal(first.JoinedAt) ||
		first.Email != a.Email || first.Picture != a.Picture || second.Email != b.Email || second.Picture != "" {
		t.Fatalf("shared owner profiles: %+v, %+v", first, second)
	}
	startSession(t, db, a, "repeat")
	var revision, roots int
	err := pool.QueryRow(t.Context(), `SELECT account_revision, (`+usableRootsQuery+`)
		FROM users WHERE id = $2 AND created_at < first_signed_in_at`, domain, testActorID).Scan(&revision, &roots)
	if err != nil || revision != 2 || roots != 1 {
		t.Fatalf("revision = %d, usable Roots = %d: %v", revision, roots, err)
	}
	a.Email = "renamed@" + domain
	startSession(t, db, a, "renamed")
	if p := checkSession(t, db, "first", true); p.Email != a.Email || !p.JoinedAt.Equal(first.JoinedAt) {
		t.Fatalf("renamed account profile: %+v", p)
	}
	if p := checkSession(t, db, "second", true); p.Email != b.Email {
		t.Fatalf("sibling address changed to %q", p.Email)
	}
	startSession(t, db, identity{Subject: "new", Name: "Replacement", Email: testEmail, Domain: domain, Verified: true}, "new")
	if p := checkSession(t, db, "new", false); p.ID == first.ID {
		t.Fatal("address reuse linked a replacement subject")
	}
	execSQL(t, pool, "UPDATE user_accounts SET state = 'suspended' WHERE external_id = 'a'")
	if _, err := db.current(t.Context(), "first"); !errors.Is(err, pgx.ErrNoRows) {
		t.Fatalf("suspended account's session: %v", err)
	}
	checkSession(t, db, "second", true)
}

func TestAccountConstraints(t *testing.T) {
	db, owner := administrationDB(t)
	execSQL(t, db.pool, "INSERT INTO users (id, name) VALUES ($1,'Other')", testTargetID)
	for _, query := range []string{
		"UPDATE user_accounts SET provider = 'unknown'",
		"UPDATE user_accounts SET email = NULL",
		"UPDATE user_accounts SET upn = 'upn'",
		"UPDATE user_accounts SET user_type = 'unknown'",
		"UPDATE user_accounts SET aliases = ARRAY['x', '  ']",
		"UPDATE user_accounts SET state = 'disabled'",
		"UPDATE user_accounts SET user_id = (SELECT id FROM users WHERE name = 'Other')",
		"UPDATE hub_sessions SET user_id = (SELECT id FROM users WHERE name = 'Other')",
		"UPDATE users SET account_revision = -1",
		"UPDATE users SET grant_revision = -1",
	} {
		if _, err := db.pool.Exec(t.Context(), query); err == nil {
			t.Fatalf("accepted %s", query)
		}
	}
	execSQL(t, db.pool, `
		INSERT INTO user_accounts (user_id, provider, external_id, display_name, upn, user_type, state)
		VALUES ($1, 'entra', gen_random_uuid()::text, 'Guest', 'guest@example.test', 'Guest', 'disabled')`, owner)
	for _, update := range []string{
		"external_id = 'invalid'", "upn = NULL", "user_type = NULL", "user_type = 'other'",
		"state = 'suspended'", "picture = 'picture'", "verified_domain = 'example.test'", "last_login_at = now()",
	} {
		if _, err := db.pool.Exec(t.Context(), "UPDATE user_accounts SET "+update+" WHERE provider = 'entra'"); err == nil {
			t.Fatalf("accepted Entra %s", update)
		}
	}
}

func TestUnstartedRunFailures(t *testing.T) {
	db := directoryDB(t)
	const failure = `
		INSERT INTO directory_runs (trigger, queued_at, finished_at, error_code)
		VALUES ('daily', statement_timestamp(), clock_timestamp(), $1)`
	_, err := db.pool.Exec(t.Context(), failure, directoryDatabase)
	if pgErr, ok := errors.AsType[*pgconn.PgError](err); !ok || pgErr.Code != "23514" {
		t.Fatalf("expected constraint violation for unstarted database failure, got %v", err)
	}
	execSQL(t, db.pool, failure, directoryTimeout)
}

func TestAdminWriteCommitFailure(t *testing.T) {
	db, actor := administrationDB(t)
	execSQL(t, db.pool, `ALTER TABLE hub_rooftops ADD FOREIGN KEY (id)
		REFERENCES hub_dealerships (id) DEFERRABLE INITIALLY DEFERRED`)
	site, err := db.addRooftop(t.Context(), writeActor{"a", actor}, "West")
	if pgErr, ok := errors.AsType[*pgconn.PgError](err); !ok || pgErr.Code != "23503" {
		t.Fatalf("expected deferred foreign key failure, got %v", err)
	}
	if site != (rooftop{}) || len(readDirectory(t, db).Rooftops) != 0 {
		t.Fatalf("uncommitted rooftop returned or stored: %+v", site)
	}
}
