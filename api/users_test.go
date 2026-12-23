package main

import (
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
)

func TestUserFilters(t *testing.T) {
	db, actor := administrationDB(t)
	execSQL(t, db.pool, `
		INSERT INTO users (name) VALUES ('Guest owner'), ('Multi'), ('Empty');
		INSERT INTO hub_roles (code,label,department) VALUES ('none','Named None','Accounts');
		INSERT INTO hub_role_scopes VALUES ('none','global');
		INSERT INTO hub_grants (user_id,role,scope_kind) SELECT id,'none','global' FROM users WHERE name='Multi';
		INSERT INTO hub_grants (user_id,role,scope_kind) SELECT id,'it','global' FROM users WHERE name='Guest owner';
		INSERT INTO user_accounts (user_id,provider,external_id,display_name,email,aliases,state,missing_since)
		SELECT id,'google','provider-private','Somebody','Zulu@example.test',ARRAY['multi%_@test','hidden@test'],'archived',now()
		FROM users WHERE name='Multi';
		INSERT INTO user_accounts (user_id,provider,external_id,display_name,email,aliases,state)
		SELECT id,'google','provider-private-b','Second','Beta@example.test',ARRAY['multi%_@test'],'active'
		FROM users WHERE name='Multi';
		INSERT INTO user_accounts (user_id,provider,external_id,display_name,email,upn,user_type,state,last_seen_at)
		SELECT id,'entra',gen_random_uuid()::text,name,CASE WHEN name='Multi' THEN 'alpha@test' END,
			name||'#EXT#@tenant.test','Guest','disabled',now()
		FROM users WHERE name IN ('Guest owner','Multi')`)
	for _, tc := range []struct {
		filters userFilters
		names   []string
	}{
		{userFilters{}, []string{"A", "Empty", "Guest owner", "Multi"}},
		{userFilters{Query: "SOMEBODY"}, []string{"Multi"}},
		{userFilters{Query: "%_"}, []string{"Multi"}},
		{userFilters{Query: "multi%_"}, []string{"Multi"}},
		{userFilters{Query: "alpha@"}, []string{"Multi"}},
		{userFilters{Query: "hidden@"}, []string{"Multi"}},
		{userFilters{Query: "Guest owner#ext#"}, []string{"Guest owner"}},
		{userFilters{State: "missing"}, []string{"Multi"}},
		{userFilters{State: "archived"}, []string{}},
		{userFilters{State: "disabled", Provider: "google"}, []string{}},
		{userFilters{State: "disabled", Provider: "entra"}, []string{"Guest owner", "Multi"}},
		{userFilters{Provider: "both"}, []string{"Multi"}},
		{userFilters{Provider: "entra"}, []string{"Guest owner", "Multi"}},
		{userFilters{Provider: "google"}, []string{"A", "Multi"}},
		{userFilters{Role: "none"}, []string{"Empty", "Guest owner"}},
		{userFilters{Role: "role:none"}, []string{"Multi"}},
		{userFilters{Role: "role:root"}, []string{"A"}},
		{userFilters{Role: "role:it"}, []string{}},
		{userFilters{Review: true}, []string{"Multi"}},
		{userFilters{Query: "multi", Provider: "both", Review: true, Role: "role:none"}, []string{"Multi"}},
	} {
		f := tc.filters
		f.Page = 1
		got, err := db.users(t.Context(), "a", f)
		if err != nil || got.Items == nil || got.ActorID != actor || got.Total != len(tc.names) || len(got.Items) != len(tc.names) {
			t.Fatalf("filters %+v: %+v %v", f, got, err)
		}
		for i, u := range got.Items {
			if u.Name != tc.names[i] || u.Grants == nil {
				t.Fatalf("user %+v for %+v", u, f)
			}
			if u.Name == "Multi" && (u.Email == nil || *u.Email != "Beta@example.test" || u.GoogleCount != 2 || u.EntraCount != 1 || u.MissingCount != 1 || !u.NeedsReview) {
				t.Fatal(u)
			}
			if u.Name == "Guest owner" && (u.Email != nil || len(u.Grants) != 0) {
				t.Fatal(u)
			}
		}
	}
}

func TestDirectorySearchVolume(t *testing.T) {
	if testing.Short() {
		t.Skip("directory volume")
	}
	db, _ := administrationDB(t)
	const count = 10000
	db.syncMode, db.sources = syncEnabled, testDirectorySources(t)
	execSQL(t, db.pool, "UPDATE directory_state SET google_customer_id=$1,entra_tenant_id=$2", readerCustomer, readerTenant)
	execSQL(t, db.pool, `
		WITH added AS (
			INSERT INTO users(name) SELECT 'Employee '||lpad(n::text,5,'0') FROM generate_series(1,$1::int) n
			RETURNING id,name
		)
		INSERT INTO user_accounts(user_id,provider,external_id,display_name,email,aliases,state,last_seen_at)
		SELECT id,'google',id::text,name,'employee-'||right(name,5)||'@example.test',
		       ARRAY['alias-'||right(name,5)||'@example.test'],'active',now() FROM added`, count)
	execSQL(t, db.pool, "ANALYZE users; ANALYZE user_accounts; ANALYZE account_keys")
	start := time.Now()
	if domains := readDirectory(t, db).Domains; !slices.Equal(domains, []accountDomain{{"google", "example.test"}}) {
		t.Fatal(domains)
	}
	t.Logf("catalog with synced domains: %s", time.Since(start))
	start = time.Now()
	review, err := db.users(t.Context(), "a", userFilters{Review: true, Page: 1})
	if err != nil || review.Total != 0 {
		t.Fatalf("review: %d matches, %v", review.Total, err)
	}
	t.Logf("review: %s", time.Since(start))
	for _, tc := range []struct {
		query             string
		page, size, total int
	}{
		{"", 1, 25, count + 1}, {"", 100, 100, count + 1}, {"alias-08357", 1, 25, 1}, {"Employee 02", 1, 50, 1000}, {"employee-", 1, 10, count},
	} {
		var elapsed []time.Duration
		for range 15 {
			start := time.Now()
			found, err := db.users(t.Context(), "a", userFilters{Query: tc.query, Page: tc.page, Size: tc.size})
			elapsed = append(elapsed, time.Since(start))
			if err != nil || found.Total != tc.total || len(found.Items) != min(tc.size, tc.total-(tc.page-1)*tc.size) {
				t.Fatalf("query %q: total %d rows %d err %v", tc.query, found.Total, len(found.Items), err)
			}
		}
		slices.Sort(elapsed)
		t.Logf("%q page %d size %d, %d matches, 15 reads median %s max %s", tc.query, tc.page, tc.size, tc.total, elapsed[len(elapsed)/2], elapsed[len(elapsed)-1])
	}
}

func TestUsersPagination(t *testing.T) {
	db, actor := administrationDB(t)
	execSQL(t, db.pool, "INSERT INTO users(name) SELECT 'Equal' FROM generate_series(1,11)")
	execSQL(t, db.pool, `
		INSERT INTO user_accounts (user_id,provider,external_id,display_name,email,state)
		SELECT $1,'google',n::text,'Equal','equal@example.test','active' FROM generate_series(1,11) n`, actor)
	var ids []userID
	var accounts []accountID
	for n := 1; n <= 3; n++ {
		rows, err := db.users(t.Context(), "a", userFilters{Query: "equal", Page: n, Role: "none"})
		if err != nil || rows.Total != 11 || rows.Items == nil || rows.Page != n || len(rows.Items) != min(pageSize, max(0, 11-(n-1)*pageSize)) {
			t.Fatal(rows, err)
		}
		for _, u := range rows.Items {
			ids = append(ids, u.ID)
		}
		items, err := db.accounts(t.Context(), "a", actor, n)
		if err != nil || items.Total != 12 || items.Items == nil || items.ActorID != actor || items.Page != n {
			t.Fatal(items, err)
		}
		for _, a := range items.Items {
			if a.DisplayName == "Equal" {
				accounts = append(accounts, a.ID)
			}
		}
	}
	if len(slices.Compact(ids)) != 11 || !slices.IsSorted(ids) || len(slices.Compact(accounts)) != 11 || !slices.IsSorted(accounts) {
		t.Fatal(ids, accounts)
	}
	detail, err := db.userDetail(t.Context(), "a", ids[10])
	if err != nil || detail.FirstSignedInAt != nil || detail.User.ID != ids[10] || detail.User.Email != nil {
		t.Fatal(detail, err)
	}
	execSQL(t, db.pool, "UPDATE users SET retired_at=now() WHERE id=$1", ids[10])
	if _, err := db.userDetail(t.Context(), "a", ids[10]); !errors.Is(err, errNotFound) {
		t.Fatal(err)
	}
	if _, err := db.accounts(t.Context(), "a", ids[10], 1); !errors.Is(err, errNotFound) {
		t.Fatal(err)
	}
	if _, err := db.userDetail(t.Context(), "unknown", ids[10]); !errors.Is(err, pgx.ErrNoRows) {
		t.Fatal(err)
	}
}

func TestUserReadSnapshot(t *testing.T) {
	db, actor := administrationDB(t)
	ctx := t.Context()
	got, err := adminRead(ctx, db, "a", []action{actionHubAccessView}, func(tx pgx.Tx, id userID) (string, error) {
		execSQL(t, db.pool, "UPDATE users SET name='Changed' WHERE id=$1", actor)
		var name string
		err := tx.QueryRow(ctx, "SELECT name FROM users WHERE id=$1", id).Scan(&name)
		return name, err
	})
	if err != nil || got != "A" {
		t.Fatal(got, err)
	}
}
