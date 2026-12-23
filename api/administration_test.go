package main

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"reflect"
	"slices"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
)

func administrationDB(t *testing.T) (postgres, userID) {
	t.Helper()
	pool := testPostgres(t)
	execSQL(t, pool, schema)
	db := postgres{pool: pool, bootstrapRootEmail: testEmail}
	startSession(t, db, identity{Subject: "a", Name: "A", Domain: domain, Email: testEmail, Verified: true}, "a")
	return db, userAtRevision(t, pool, "a", 1)
}

func rootGrants() []grant {
	return []grant{{"root", scope{Kind: scopeGlobal}}}
}

func outsideSession(t *testing.T, db postgres) {
	t.Helper()
	startSession(t, db, identity{Subject: "outside", Name: "Outside", Email: testEmail, Domain: domain, Verified: true}, "outside")
	execSQL(t, db.pool, "UPDATE user_accounts SET verified_domain = 'other.test' WHERE external_id = 'outside'")
}

func promoteRoot(t *testing.T, db postgres, actorID userID, subject string) userID {
	t.Helper()
	startSession(t, db, identity{Name: subject, Subject: subject, Domain: domain, Email: testEmail, Verified: true}, subject)
	id := userAtRevision(t, db.pool, subject, 0)
	if _, err := db.replaceGrants(t.Context(), writeActor{"a", actorID}, userVersion{id, 0, 1}, rootGrants()); err != nil {
		t.Fatal(err)
	}
	checkSession(t, db, subject, true)
	return id
}

func readDirectory(t *testing.T, db postgres) directory {
	t.Helper()
	d, err := db.directory(t.Context(), "a")
	if err != nil {
		t.Fatal(err)
	}
	return d
}

func (u user) version() userVersion {
	return userVersion{u.ID, u.Revision, u.AccountRevision}
}

func grantTarget(t *testing.T, db postgres, id userID) user {
	t.Helper()
	detail, err := db.userDetail(t.Context(), "a", id)
	if err != nil {
		t.Fatal(err)
	}
	return detail.User
}

func registerRooftop(t *testing.T, db postgres, actorID userID, name string) rooftop {
	t.Helper()
	site, err := db.addRooftop(t.Context(), writeActor{"a", actorID}, name)
	if err != nil || site.ID == "" {
		t.Fatalf("rooftop %q: %+v, %v", name, site, err)
	}
	return site
}

func registerDealer(t *testing.T, db postgres, actorID userID, rooftopID, name string) dealership {
	t.Helper()
	dealer, err := db.addDealership(t.Context(), writeActor{"a", actorID}, rooftopID, name)
	if err != nil || dealer.ID == "" || dealer.RooftopID != rooftopID {
		t.Fatalf("dealership %q at %s: %+v, %v", name, rooftopID, dealer, err)
	}
	return dealer
}

func TestDirectory(t *testing.T) {
	db, a := administrationDB(t)
	data, err := os.ReadFile("actions.json")
	if err != nil {
		t.Fatal(err)
	}
	var catalog struct{ Roles []roleOption }
	if err := json.Unmarshal(data, &catalog); err != nil {
		t.Fatal(err)
	}
	byCode := func(roles []roleOption) map[roleCode]roleOption {
		index := make(map[roleCode]roleOption, len(roles))
		for _, role := range roles {
			role.Scopes = slices.Sorted(slices.Values(role.Scopes))
			role.Actions = slices.Sorted(slices.Values(role.Actions))
			index[role.Code] = role
		}
		return index
	}
	initial := readDirectory(t, db)
	roles := initial.Roles
	if !reflect.DeepEqual(byCode(roles), byCode(catalog.Roles)) {
		t.Fatalf("directory roles = %v, want %v", roles, catalog.Roles)
	}
	empty := directory{a, roles, []rooftop{}, []dealership{}, []placement{}, nil}
	if !reflect.DeepEqual(initial, empty) {
		t.Fatalf("initial directory = %#v, want %#v", initial, empty)
	}
	startSession(t, db, identity{Verified: true, Subject: "b", Name: "B", Email: testEmail, Domain: domain}, "b")
	startSession(t, db, identity{Verified: true, Subject: "c", Name: "C", Email: "first@" + domain, Domain: domain}, "c")
	outsideSession(t, db)
	b := userAtRevision(t, db.pool, "b", 0)
	userAtRevision(t, db.pool, "c", 0)
	for token, want := range map[string]error{"b": errForbidden, "outside": pgx.ErrNoRows, "missing": pgx.ErrNoRows} {
		if _, err := db.directory(t.Context(), token); !errors.Is(err, want) {
			t.Errorf("directory for %s: got %v, want %v", token, err, want)
		}
	}

	west := registerRooftop(t, db, a, "West")
	east := registerRooftop(t, db, a, "East")
	third := registerDealer(t, db, a, west.ID, "A")
	second := registerDealer(t, db, a, east.ID, "C")
	first := registerDealer(t, db, a, east.ID, "B")
	corporate := grant{"it", scope{Kind: scopeCorporate}}
	low := grant{"sales_associate", scope{scopeRooftop, min(east.ID, west.ID)}}
	high := grant{"sales_associate", scope{scopeRooftop, max(east.ID, west.ID)}}
	dealer := grant{"sales_associate", scope{scopeDealership, second.ID}}
	manager := grant{"sales_manager", dealer.Scope}
	after := []grant{manager, dealer, high, low, corporate}
	want := grantTarget(t, db, b)
	original := want.version()
	want.Revision = 1
	want.Grants = []grant{corporate, low, high, dealer, manager}
	saved, err := db.replaceGrants(t.Context(), writeActor{"a", a}, original, after)
	if err != nil || !reflect.DeepEqual(saved, want) {
		t.Fatalf("saved user = %+v, %v, want %+v", saved, err, want)
	}
	expected := directory{a, roles, []rooftop{east, west}, []dealership{first, second, third}, []placement{}, nil}
	if got := readDirectory(t, db); !reflect.DeepEqual(got, expected) {
		t.Fatalf("directory = %#v, want %#v", got, expected)
	}
	retry := []grant{high, low, manager, dealer, {"it", corporate.Scope}}
	same, err := db.replaceGrants(t.Context(), writeActor{"a", a}, original, retry)
	if err != nil || !reflect.DeepEqual(same, want) {
		t.Fatalf("reordered retry = %+v, %v, want %+v", same, err, want)
	}
	changed := []grant{high, low, manager, dealer}
	updated, err := db.replaceGrants(t.Context(), writeActor{"a", a}, want.version(), changed)
	if err != nil || updated.Revision != 2 || !reflect.DeepEqual(updated.Grants, []grant{low, high, dealer, manager}) {
		t.Fatalf("changed grants = %+v, %v", updated, err)
	}
}

func TestLocationRegistration(t *testing.T) {
	db, a := administrationDB(t)
	east := registerRooftop(t, db, a, "East")
	west := registerRooftop(t, db, a, "West")
	if got := registerRooftop(t, db, a, "EAST"); got != east || got.Name != "East" {
		t.Fatalf("duplicate rooftop = %+v, want %+v", got, east)
	}
	first := registerDealer(t, db, a, east.ID, "Toyota")
	second := registerDealer(t, db, a, west.ID, "Toyota")
	if first.ID == second.ID {
		t.Fatal("dealerships at distinct rooftops share an ID")
	}
	for _, dealer := range []dealership{first, second} {
		if got := registerDealer(t, db, a, dealer.RooftopID, "toyota"); got != dealer || got.Name != "Toyota" {
			t.Fatalf("duplicate dealership = %+v, want %+v", got, dealer)
		}
	}
	if _, err := db.addDealership(t.Context(), writeActor{"a", a}, string(a), "Unknown"); !errors.Is(err, errNotFound) {
		t.Fatalf("unknown rooftop: %v", err)
	}
}

func TestGrantRetries(t *testing.T) {
	db, a := administrationDB(t)
	b := promoteRoot(t, db, a, "b")
	startSession(t, db, identity{Verified: true, Subject: "c", Name: "C", Email: testEmail, Domain: domain}, "c")
	c := userAtRevision(t, db.pool, "c", 0)
	want := grantTarget(t, db, c)
	original := want.version()
	promote := func() (user, error) {
		return db.replaceGrants(t.Context(), writeActor{"a", a}, original, rootGrants())
	}
	want.Revision = 1
	want.Grants = rootGrants()
	for range 2 {
		if got, err := promote(); err != nil || !reflect.DeepEqual(got, want) {
			t.Fatalf("promotion = %+v, %v, want %+v", got, err, want)
		}
	}
	checkSession(t, db, "c", true)
	revoked, err := db.replaceGrants(t.Context(), writeActor{"b", b}, want.version(), []grant{})
	want.Revision = 2
	want.Grants = []grant{}
	if err != nil || !reflect.DeepEqual(revoked, want) {
		t.Fatalf("revocation = %+v, %v", revoked, err)
	}
	if _, err := promote(); !errors.Is(err, errStaleGrants) {
		t.Fatalf("retry after revocation: %v", err)
	}
	checkSession(t, db, "c", false)
	userAtRevision(t, db.pool, "c", 2)
	if _, err := db.directory(t.Context(), "c"); !errors.Is(err, errForbidden) {
		t.Fatalf("directory after revocation: %v", err)
	}
	if _, err := db.addRooftop(t.Context(), writeActor{"c", c}, "Blocked"); !errors.Is(err, errForbidden) {
		t.Fatalf("write after revocation: %v", err)
	}
}

func TestGrantRollback(t *testing.T) {
	db, a := administrationDB(t)
	before := grantTarget(t, db, a)
	for revision, want := range map[int]error{0: errStaleGrants, 1: errLastRoot} {
		if _, err := db.replaceGrants(t.Context(), writeActor{"a", a}, userVersion{a, revision, before.AccountRevision}, []grant{}); !errors.Is(err, want) {
			t.Fatalf("last Root at revision %d: %v, want %v", revision, err, want)
		}
	}
	for _, kind := range []scopeKind{scopeRooftop, scopeDealership} {
		after := append(rootGrants(), grant{"sales_manager", scope{kind, string(a)}})
		if _, err := db.replaceGrants(t.Context(), writeActor{"a", a}, before.version(), after); !errors.Is(err, errNotFound) {
			t.Fatalf("unknown %s: %v", kind, err)
		}
	}
	checkFailure := rejectNextWrite(t, db.pool, "users")
	after := append(rootGrants(), grant{"it_director", scope{Kind: scopeCorporate}})
	_, err := db.replaceGrants(t.Context(), writeActor{"a", a}, before.version(), after)
	checkFailure(err)
	if got := grantTarget(t, db, a); !reflect.DeepEqual(got, before) {
		t.Fatalf("failed writes changed the user: %+v", got)
	}
}

func holdGrants(t *testing.T, ctx context.Context, db postgres) pgx.Tx {
	t.Helper()
	tx, err := db.pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { tx.Rollback(context.Background()) })
	if err := lockGrants(ctx, tx); err != nil {
		t.Fatal(err)
	}
	return tx
}

func waitForWriters(t *testing.T, ctx context.Context, tx pgx.Tx, want int) {
	t.Helper()
	for {
		var waiting int
		err := tx.QueryRow(ctx, `
			SELECT count(*) FROM pg_locks
			WHERE relation = 'hub_grants'::regclass AND mode = 'ShareRowExclusiveLock' AND NOT granted`).Scan(&waiting)
		if err != nil {
			t.Fatal(err)
		}
		if waiting == want {
			return
		}
		time.Sleep(time.Millisecond)
	}
}

func expireDuringTargetLock(t *testing.T, db postgres, lock string, write func(context.Context) error) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), postgresTestTimeout)
	defer cancel()
	tx, err := db.pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)
	if _, err := tx.Exec(ctx, lock); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- write(ctx) }()
	waitForLock(t, ctx, tx, done)
	tag, err := tx.Exec(ctx, "UPDATE hub_sessions SET expires_at=clock_timestamp() WHERE token_hash=$1", digest("a"))
	if err != nil || tag.RowsAffected() != 1 {
		t.Fatalf("expiring Root session: %v, %v", tag, err)
	}
	if err := tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	if err := <-done; !errors.Is(err, pgx.ErrNoRows) {
		t.Fatalf("write after session expiry: %v", err)
	}
}

func TestGrantSessionExpiresDuringUserLock(t *testing.T) {
	db, actor := administrationDB(t)
	target := promoteRoot(t, db, actor, "b")
	current := grantTarget(t, db, target)
	expireDuringTargetLock(t, db, "SELECT FROM users FOR UPDATE", func(ctx context.Context) error {
		_, err := db.replaceGrants(ctx, writeActor{"a", actor}, current.version(), []grant{})
		return err
	})
	detail, err := db.userDetail(t.Context(), "b", target)
	if err != nil || !reflect.DeepEqual(detail.User, current) {
		t.Fatalf("target changed: %+v, %v", detail.User, err)
	}
}

func TestConcurrentDemotions(t *testing.T) {
	db, a := administrationDB(t)
	b := promoteRoot(t, db, a, "b")
	ctx, cancel := context.WithTimeout(t.Context(), postgresTestTimeout)
	defer cancel()
	tx := holdGrants(t, ctx, db)
	type result struct {
		token string
		err   error
	}
	roots := map[string]user{"a": grantTarget(t, db, a), "b": grantTarget(t, db, b)}
	done := make(chan result, len(roots))
	for token, root := range roots {
		go func() {
			_, err := db.replaceGrants(ctx, writeActor{token, root.ID}, root.version(), []grant{})
			done <- result{token, err}
		}()
	}
	waitForWriters(t, ctx, tx, len(roots))
	if err := tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	var demoted int
	for range roots {
		got := <-done
		switch got.err {
		case nil:
			demoted++
			checkSession(t, db, got.token, false)
			userAtRevision(t, db.pool, got.token, 2)
		case errLastRoot:
			checkSession(t, db, got.token, true)
			userAtRevision(t, db.pool, got.token, 1)
		default:
			t.Fatal(got.err)
		}
	}
	if demoted != 1 {
		t.Fatalf("demoted %d Roots, want 1", demoted)
	}
}

func TestLastUsableRoot(t *testing.T) {
	db, actor := administrationDB(t)
	ctx := t.Context()
	execSQL(t, db.pool, "INSERT INTO users (id, name) VALUES ($1, 'Second Root')", testTargetID)
	execSQL(t, db.pool, "INSERT INTO hub_grants (user_id, role, scope_kind) VALUES ($1, 'root', 'global')", testTargetID)
	execSQL(t, db.pool, `
		INSERT INTO user_accounts (user_id, provider, external_id, display_name, upn, user_type, state)
		VALUES ($1, 'entra', gen_random_uuid()::text, 'Second Root', 'second@example.test', 'Member', 'active')`, testTargetID)
	deny := func(reason string) {
		t.Helper()
		if _, err := db.replaceGrants(ctx, writeActor{"a", actor}, userVersion{actor, 1, 1}, []grant{}); !errors.Is(err, errLastRoot) {
			t.Fatalf("demotion with %s: %v", reason, err)
		}
		checkSession(t, db, "a", true)
	}
	deny("only Entra")
	execSQL(t, db.pool, `
		INSERT INTO user_accounts (user_id, provider, external_id, display_name, email, state)
		VALUES ($1, 'google', 'second', 'Second Root', 'second@example.test', 'active')`, testTargetID)
	deny("unverified Google account")
	execSQL(t, db.pool, `
		UPDATE user_accounts SET verified_domain = $1, missing_since = now(), last_login_at = now()
		WHERE external_id = 'second'`, domain)
	deny("missing Google account without a later login")
	startSession(t, db, identity{Subject: "second", Name: "Second Root", Email: "second@" + domain, Domain: domain, Verified: true}, "second")
	checkSession(t, db, "second", true)
	var qualified bool
	err := db.pool.QueryRow(ctx, `
		SELECT missing_since IS NOT NULL AND last_login_at > missing_since
		FROM user_accounts WHERE external_id = 'second'`).Scan(&qualified)
	if err != nil || !qualified {
		t.Fatalf("verified missing account qualification: %v, %v", qualified, err)
	}
	if _, err := db.replaceGrants(ctx, writeActor{"a", actor}, userVersion{actor, 1, 1}, []grant{}); err != nil {
		t.Fatal(err)
	}
	checkSession(t, db, "a", false)
	checkSession(t, db, "second", true)
}

func expireWhileWaiting(t *testing.T, db postgres, token string, write func(context.Context)) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), postgresTestTimeout)
	defer cancel()
	tx := holdGrants(t, ctx, db)
	done := make(chan struct{})
	go func() {
		defer close(done)
		write(ctx)
	}()
	waitForWriters(t, ctx, tx, 1)
	tag, err := tx.Exec(ctx, `
		UPDATE hub_sessions SET expires_at = clock_timestamp()
		WHERE token_hash = $1 AND expires_at > clock_timestamp()`, digest(token))
	if err != nil || tag.RowsAffected() != 1 {
		t.Fatalf("expiring session %q: %v, %v", token, tag, err)
	}
	if err := tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	<-done
}

func checkDeniedWrite(t *testing.T, db postgres, before directory, name string, got, want error) {
	t.Helper()
	if !errors.Is(got, want) {
		t.Fatalf("%s: %v, want %v", name, got, want)
	}
	if current := readDirectory(t, db); !reflect.DeepEqual(current, before) {
		t.Fatalf("%s changed the directory: %+v", name, current)
	}
}

func TestWriteAuthorization(t *testing.T) {
	db, a := administrationDB(t)
	b := promoteRoot(t, db, a, "b")
	site := registerRooftop(t, db, a, "East")
	startSession(t, db, identity{Name: "c", Verified: true, Subject: "c", Domain: domain, Email: testEmail}, "c")
	outsideSession(t, db)
	c := userAtRevision(t, db.pool, "c", 0)
	foreign := userAtRevision(t, db.pool, "outside", 0)
	before := readDirectory(t, db)
	execSQL(t, db.pool, "INSERT INTO users (id, name, retired_at) VALUES ($1, 'Retired', now())", testTargetID)
	for _, id := range []userID{testTargetID, userID(site.ID)} {
		if _, err := db.replaceGrants(t.Context(), writeActor{"a", a}, userVersion{id, 0, 0}, rootGrants()); !errors.Is(err, errNotFound) {
			t.Fatalf("missing or retired user: %v", err)
		}
		if _, err := db.replaceGrants(t.Context(), writeActor{"b", a}, userVersion{id, 0, 0}, rootGrants()); !errors.Is(err, errForbidden) {
			t.Fatalf("mismatched actor exposed user lookup: %v", err)
		}
	}
	if _, err := db.addDealership(t.Context(), writeActor{"b", a}, string(c), "Missing"); !errors.Is(err, errForbidden) {
		t.Fatalf("mismatched actor exposed rooftop lookup: %v", err)
	}
	target := grantTarget(t, db, c)
	writes := map[string]func(context.Context, writeActor) error{
		"rooftop": func(ctx context.Context, actor writeActor) error {
			_, err := db.addRooftop(ctx, actor, "West")
			return err
		},
		"dealership": func(ctx context.Context, actor writeActor) error {
			_, err := db.addDealership(ctx, actor, site.ID, "Toyota")
			return err
		},
		"grants": func(ctx context.Context, actor writeActor) error {
			_, err := db.replaceGrants(ctx, actor, target.version(), rootGrants())
			return err
		},
	}
	denials := []struct {
		writeActor
		want error
	}{
		{writeActor{"missing", a}, pgx.ErrNoRows},
		{writeActor{"outside", foreign}, pgx.ErrNoRows},
		{writeActor{"c", c}, errForbidden},
		{writeActor{"b", a}, errForbidden},
	}
	for name, write := range writes {
		for _, tc := range denials {
			err := write(t.Context(), tc.writeActor)
			checkDeniedWrite(t, db, before, name+"/"+tc.token, err, tc.want)
		}
		t.Run(name, func(t *testing.T) {
			startSession(t, db, identity{Name: "b", Verified: true, Subject: "b", Domain: domain, Email: testEmail}, name)
			var err error
			expireWhileWaiting(t, db, name, func(ctx context.Context) { err = write(ctx, writeActor{name, b}) })
			checkDeniedWrite(t, db, before, "expired during grant lock wait", err, pgx.ErrNoRows)
		})
	}
	if got := grantTarget(t, db, c); !reflect.DeepEqual(got, target) {
		t.Fatalf("denied writes changed grant target: %+v", got)
	}
}
