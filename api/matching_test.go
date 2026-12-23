package main

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
)

func checkReasons(t *testing.T, db postgres, from, to string, want ...string) {
	t.Helper()
	var got []string
	err := db.pool.QueryRow(t.Context(), `
		SELECT m.reasons FROM account_matches m
		JOIN user_accounts a ON a.id = m.account_id
		JOIN user_accounts b ON b.id = m.other_account_id
		WHERE a.external_id = $1 AND b.external_id = $2`, from, to).Scan(&got)
	if len(want) == 0 && err == pgx.ErrNoRows {
		return
	}
	if err != nil || !slices.Equal(got, want) {
		t.Fatalf("%s to %s = %v, want %v: %v", from, to, got, want, err)
	}
}

func TestDirectEvidence(t *testing.T) {
	db := directoryDB(t)
	s := directoryFixture()
	mail := "s.h+tag@else.test"
	s.Google["g"] = googleRecord{
		Email: " S.H+Tag@Example.Test\t", DisplayName: " Ada\t Augusta    LOVELACE ", State: "active",
		Aliases: []string{"Alias@else.test", "alias@else.test"},
	}
	s.Entra[fixtureEntra] = entraRecord{
		Email: &mail, UPN: "s.h+tag@example.test", DisplayName: "Ada Lovelace",
		Aliases: []string{"alias@else.test"}, State: "disabled", UserType: "Guest",
	}
	if got := publishSnapshot(t, db, s); got.UsersCreated != 2 || got.AutoLinked != 0 || got.ReviewUsers != 2 {
		t.Fatal(got)
	}
	want := []string{"alias", "upn", "localPart", "name", "existingOwners"}
	checkReasons(t, db, "g", fixtureEntra, want...)
	checkReasons(t, db, fixtureEntra, "g", want...)
	var unchanged bool
	if err := db.pool.QueryRow(t.Context(), `
		SELECT email = $1 AND display_name = $2 FROM user_accounts WHERE external_id = 'g'`,
		s.Google["g"].Email, s.Google["g"].DisplayName).Scan(&unchanged); err != nil || !unchanged {
		t.Fatalf("lost display values: %v", err)
	}
	mail = "sh+tag@example.test"
	s.Entra[fixtureEntra] = entraRecord{Email: &mail, UPN: "s.h@example.test", DisplayName: "Ada Byron", State: "active", UserType: "Member"}
	if got := publishSnapshot(t, db, s); got.AutoLinked != 0 || got.ReviewUsers != 0 {
		t.Fatal(got)
	}
	checkReasons(t, db, "g", fixtureEntra)
	s = directoryFixture()
	if got := publishSnapshot(t, db, s); got.AutoLinked != 0 || got.ReviewUsers != 2 {
		t.Fatal(got)
	}
	checkReasons(t, db, "g", fixtureEntra, "exact", "localPart", "existingOwners")
}

func TestGoogleAttachment(t *testing.T) {
	for _, tc := range []struct {
		name                 string
		setup                string
		links, users, review int
		reasons              []string
	}{
		{"eligible", "", 1, 0, 0, nil},
		{"active grant", "INSERT INTO hub_grants (user_id,role,scope_kind) SELECT id,'root','global' FROM users",
			0, 1, 2, []string{"exact", "localPart", "existingOwners", "grants"}},
		{"inactive grant", "INSERT INTO hub_grants (user_id,role,scope_kind) SELECT id,'it','global' FROM users",
			0, 1, 2, []string{"exact", "localPart", "existingOwners", "grants"}},
		{"missing sibling", `INSERT INTO user_accounts (user_id,provider,external_id,email,display_name,state)
			SELECT id,'google','missing','absent@else.test','Absent','active' FROM users`,
			0, 1, 2, []string{"exact", "localPart", "existingOwners"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db := directoryDB(t)
			execSQL(t, db.pool, `
				WITH initial AS (INSERT INTO users(name) VALUES ('Stored') RETURNING id)
				INSERT INTO user_accounts (user_id,provider,external_id,upn,display_name,state,user_type)
				SELECT id,'entra',$1,'shared@example.test','Graph Profile','active','Member' FROM initial`, fixtureEntra)
			if tc.setup != "" {
				execSQL(t, db.pool, tc.setup)
			}
			s := directoryFixture()
			got := publishSnapshot(t, db, s)
			if got.AutoLinked != tc.links || got.UsersCreated != tc.users || got.ReviewUsers != tc.review {
				t.Fatal(got)
			}
			checkReasons(t, db, "g", fixtureEntra, tc.reasons...)
			checkReasons(t, db, fixtureEntra, "g", slices.DeleteFunc(slices.Clone(tc.reasons), func(reason string) bool { return reason == "grants" })...)
		})
	}
}

func TestMissingAddressEvidence(t *testing.T) {
	db := directoryDB(t)
	s := directoryFixture()
	execSQL(t, db.pool, `
		WITH initial AS (INSERT INTO users(name) VALUES ('Former') RETURNING id)
		INSERT INTO user_accounts (user_id,provider,external_id,email,display_name,state)
		SELECT id,'google','former','shared@example.test','Former','active' FROM initial`)
	if got := publishSnapshot(t, db, s); got.AutoLinked != 0 || got.ReviewUsers != 3 || got.NewlyMissing != 1 {
		t.Fatal(got)
	}
	checkReasons(t, db, "g", "former", "exact", "localPart", "multiple", "existingOwners", "reusedAddress")
	checkReasons(t, db, "g", fixtureEntra, "exact", "localPart", "multiple", "existingOwners")
	execSQL(t, db.pool, `
		INSERT INTO account_separations SELECT least(a.id,b.id), greatest(a.id,b.id)
		FROM user_accounts a CROSS JOIN user_accounts b WHERE a.external_id='g' AND b.external_id='former'`)
	checkReasons(t, db, "g", "former")
	checkReasons(t, db, "g", fixtureEntra, "exact", "localPart", "multiple", "existingOwners")
}

func TestLoginEvidence(t *testing.T) {
	db := directoryDB(t)
	a := identity{Subject: "a", Name: "One", Email: "first@one.test", Domain: domain, Verified: true}
	b := identity{Subject: "b", Name: "Two", Email: "first@two.test", Domain: domain, Verified: true}
	c := identity{Subject: "c", Name: "Two", Email: "last@three.test", Domain: domain, Verified: true}
	startSession(t, db, a, "a")
	startSession(t, db, b, "b")
	checkReasons(t, db, "a", "b", "localPart", "existingOwners")
	startSession(t, db, c, "c")
	startSession(t, db, c, "repeat")
	checkReasons(t, db, "a", "b", "localPart", "multiple", "existingOwners")
	checkReasons(t, db, "b", "c", "name", "multiple", "existingOwners")
	checkReasons(t, db, "a", "c")
	c.Name = "Three"
	startSession(t, db, c, "changed")
	checkReasons(t, db, "a", "b", "localPart", "existingOwners")
	checkReasons(t, db, "b", "c")
	var revisions []int
	var discoveries int
	err := db.pool.QueryRow(t.Context(), `
		SELECT array_agg(u.account_revision ORDER BY a.external_id),
		       (SELECT count(*) FROM account_events WHERE kind='discovered' AND actor_id=to_user_id AND run_id IS NULL)
		FROM users u JOIN user_accounts a ON a.user_id=u.id`).Scan(&revisions, &discoveries)
	if err != nil || !slices.Equal(revisions, []int{4, 3, 2}) || discoveries != 3 {
		t.Fatalf("revisions=%v discoveries=%d: %v", revisions, discoveries, err)
	}
}

func TestHighCollisionEvidence(t *testing.T) {
	db := directoryDB(t)
	s := directoryFixture()
	const accounts = 1200
	for n := 1; n < accounts; n++ {
		s.Google[fmt.Sprint(n)] = s.Google["g"]
	}
	if got := publishSnapshot(t, db, s); got.ReviewUsers != accounts+1 || got.AutoLinked != 0 {
		t.Fatal(got)
	}
	ctx, cancel := context.WithTimeout(t.Context(), postgresTestTimeout)
	defer cancel()
	var indexed, pairs int
	var index string
	err := db.pool.QueryRow(ctx, `
		SELECT (SELECT count(*) FROM account_keys), (SELECT count(*) FROM account_matches
			WHERE account_id=(SELECT id FROM user_accounts WHERE provider='entra')),
			pg_get_indexdef('account_keys_by_value'::regclass)`).Scan(&indexed, &pairs, &index)
	if err != nil || indexed != 3*(accounts+1) || pairs != accounts || !strings.Contains(index, "USING hash (value)") {
		t.Fatalf("indexed=%d pairs=%d index=%s: %v", indexed, pairs, index, err)
	}
}
