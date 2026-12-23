package main

import (
	"context"
	"errors"
	"reflect"
	"testing"

	"github.com/jackc/pgx/v5"
)

func selectAccount(t *testing.T, db postgres, externalID string) selection {
	t.Helper()
	var s selection
	err := db.pool.QueryRow(t.Context(), `
		SELECT a.id, u.id, u.grant_revision, u.account_revision
		FROM user_accounts a JOIN users u ON u.id=a.user_id
		WHERE a.external_id=$1 AND u.retired_at IS NULL`, externalID).
		Scan(&s.AccountID, &s.UserID, &s.Revision, &s.AccountRevision)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func decisionState(t *testing.T, db postgres) string {
	t.Helper()
	var state string
	err := db.pool.QueryRow(t.Context(), `
		SELECT jsonb_build_array(
			(SELECT jsonb_agg(u ORDER BY id) FROM users u),
			(SELECT jsonb_agg(a ORDER BY id) FROM user_accounts a),
			(SELECT jsonb_agg(s ORDER BY token_hash) FROM hub_sessions s),
			(SELECT jsonb_agg(g ORDER BY g) FROM hub_grants g),
			(SELECT jsonb_agg(p ORDER BY low_id, high_id) FROM account_separations p),
			(SELECT jsonb_agg(e ORDER BY id) FROM account_events e)
		)::text`).Scan(&state)
	if err != nil {
		t.Fatal(err)
	}
	return state
}

func TestAccountDecisionGoogle(t *testing.T) {
	db, actor := administrationDB(t)
	ctx := t.Context()
	sibling := identity{Subject: "sibling", Name: "Sibling", Email: "other@" + domain, Domain: domain, Verified: true}
	startSession(t, db, sibling, "sibling")
	s := selectAccount(t, db, sibling.Subject)
	execSQL(t, db.pool, `
		INSERT INTO user_accounts (user_id,provider,external_id,display_name,email,state)
		VALUES ($1,'google','moved','Moved','move@example.test','active')`, s.UserID)
	moved := identity{Subject: "moved", Name: "Moved", Email: "move@" + domain, Domain: domain, Verified: true}
	startSession(t, db, moved, "old")
	startSession(t, db, moved, "another")
	source, target := selectAccount(t, db, moved.Subject), selectAccount(t, db, "a")
	if p, err := db.matches(ctx, "a", source.AccountID, 1); err != nil || p.Total != 0 || p.Items == nil {
		t.Fatalf("unexpected suggestions: %+v %v", p, err)
	}
	checkSession(t, db, "old", false)
	result, err := db.decide(ctx, writeActor{"a", actor}, linkDecision{source, target})
	if err != nil || result != (decisionResult{actor, target.UserID}) {
		t.Fatalf("link: %+v %v", result, err)
	}
	for _, token := range []string{"old", "another"} {
		if _, err := db.current(ctx, token); !errors.Is(err, pgx.ErrNoRows) {
			t.Fatalf("old session %s: %v", token, err)
		}
	}
	checkSession(t, db, "sibling", false)
	checkSession(t, db, "a", true)
	if left, right := selectAccount(t, db, "sibling"), selectAccount(t, db, "moved"); left.AccountRevision != source.AccountRevision+1 ||
		right.UserID != target.UserID || right.AccountRevision != target.AccountRevision+1 {
		t.Fatalf("owner revisions after transfer: %+v %+v", left, right)
	}
	startSession(t, db, moved, "new")
	if profile := checkSession(t, db, "new", true); profile.ID != actor || profile.Name != "A" || profile.Email != moved.Email {
		t.Fatal(profile)
	}
	var linked accountEvent
	for _, id := range []accountID{source.AccountID, target.AccountID} {
		p, err := db.history(ctx, "a", id, 1)
		if err != nil || p.ActorID != actor || len(p.Items) == 0 {
			t.Fatal(p, err)
		}
		event := p.Items[0]
		if event.Kind != "linked" || event.AccountID != source.AccountID || *event.OtherAccountID != target.AccountID ||
			*event.FromUserID != source.UserID || *event.ToUserID != target.UserID || *event.ActorID != actor ||
			event.RunID != nil || linked.ID != "" && !reflect.DeepEqual(linked, event) {
			t.Fatal(event)
		}
		linked = event
	}
}

func TestAccountDecisionSplit(t *testing.T) {
	db, actor := administrationDB(t)
	ctx := t.Context()
	snapshot := directoryFixture()
	snapshot.Google["a"] = googleRecord{Email: testEmail, DisplayName: "A", State: "active"}
	publishSnapshot(t, db, snapshot)
	g := selectAccount(t, db, "g")
	e := selectAccount(t, db, fixtureEntra)
	result, err := db.decide(ctx, writeActor{"a", actor}, splitDecision{e})
	if err != nil || result.UserID == e.UserID || result.ActorID != actor {
		t.Fatalf("split: %+v %v", result, err)
	}
	detail, err := db.userDetail(ctx, "a", result.UserID)
	if err != nil || detail.FirstSignedInAt != nil || detail.User.Name != "Graph Profile" || len(detail.User.Grants) != 0 ||
		detail.User.AccountRevision != 1 || detail.User.Revision != 0 || detail.User.NeedsReview {
		t.Fatalf("split destination: %+v %v", detail, err)
	}
	if counts := publishSnapshot(t, db, snapshot); counts.AutoLinked != 0 || counts.ReviewUsers != 0 {
		t.Fatal(counts)
	}
	execSQL(t, db.pool, schema)
	after := selectAccount(t, db, fixtureEntra)
	if after.UserID != result.UserID || after.AccountRevision != 1 || selectAccount(t, db, "g").AccountRevision != g.AccountRevision+1 {
		t.Fatalf("changed split after sync: %+v", after)
	}
	p, err := db.history(ctx, "a", e.AccountID, 1)
	if err != nil || p.Total != 2 || p.Items[0].Kind != "split" || p.Items[0].OtherAccountID != nil ||
		*p.Items[0].ToUserID != result.UserID || p.Items[1].Kind != "autoLinked" || p.Items[1].RunID == nil {
		t.Fatalf("split history: %+v %v", p, err)
	}
	before := decisionState(t, db)
	current := selectAccount(t, db, "g")
	repeat, err := db.decide(ctx, writeActor{"a", actor}, separateDecision{current, after})
	if err != nil || repeat.UserID != current.UserID || before != decisionState(t, db) {
		t.Fatalf("repeated separation: %+v %v", repeat, err)
	}
	linked, err := db.decide(ctx, writeActor{"a", actor}, linkDecision{after, current})
	if err != nil || linked.UserID != current.UserID {
		t.Fatalf("explicit reversal: %+v %v", linked, err)
	}
	if _, err := db.userDetail(ctx, "a", after.UserID); !errors.Is(err, errNotFound) {
		t.Fatalf("retired owner: %v", err)
	}
	var restored bool
	err = db.pool.QueryRow(ctx, `SELECT NOT account_separated($1,$2)
		AND EXISTS (SELECT FROM users WHERE id=$3 AND retired_at IS NOT NULL)`, e.AccountID, g.AccountID, after.UserID).Scan(&restored)
	if err != nil || !restored || selectAccount(t, db, fixtureEntra).UserID != g.UserID {
		t.Fatalf("separation reversal: %v %v", restored, err)
	}
}

func TestAccountDecisionRefusals(t *testing.T) {
	db, actor := administrationDB(t)
	ctx := t.Context()
	startSession(t, db, identity{Subject: "other", Name: "Other", Email: testEmail, Domain: domain, Verified: true}, "other")
	root, other := selectAccount(t, db, "a"), selectAccount(t, db, "other")
	refuse := func(d accountDecision, want error) {
		t.Helper()
		before := decisionState(t, db)
		if _, err := db.decide(ctx, writeActor{"a", actor}, d); !errors.Is(err, want) {
			t.Fatalf("%T: got %v want %v", d, err, want)
		}
		if before != decisionState(t, db) {
			t.Fatalf("%T changed state on %v", d, want)
		}
	}
	refuse(linkDecision{root, root}, errInvalidLink)
	refuse(separateDecision{other, other}, errInvalidLink)
	refuse(splitDecision{other}, errInvalidLink)
	refuse(linkDecision{root, other}, errSourceGrants)
	stale := other
	stale.AccountRevision++
	refuse(linkDecision{stale, root}, errStaleAccounts)
	stale = root
	stale.Revision++
	refuse(separateDecision{other, stale}, errStaleAccounts)
	execSQL(t, db.pool, "INSERT INTO hub_roles (code,label,department) VALUES ('hidden','Hidden','Accounts')")
	execSQL(t, db.pool, "INSERT INTO hub_grants (user_id,role,scope_kind) VALUES ($1,'hidden','global')", other.UserID)
	if len(grantTarget(t, db, other.UserID).Grants) != 0 {
		t.Fatal("inactive grant visible")
	}
	refuse(linkDecision{other, root}, errSourceGrants)
	execSQL(t, db.pool, `
		DELETE FROM hub_grants WHERE role='hidden';
		INSERT INTO user_accounts (user_id,provider,external_id,display_name,upn,user_type,state)
		SELECT user_id,'entra',gen_random_uuid()::text,'Entra','guest@example.test','Guest','active'
		FROM hub_grants WHERE role='root'`)
	refuse(linkDecision{root, other}, errLastRoot)
	refuse(splitDecision{root}, errLastRoot)
	if _, err := db.decide(ctx, writeActor{"a", actor}, separateDecision{other, root}); err != nil {
		t.Fatal(err)
	}
	refuse(linkDecision{other, root}, errStaleAccounts)
	checkFailure := rejectNextWrite(t, db.pool, "account_events")
	before := decisionState(t, db)
	_, err := db.decide(ctx, writeActor{"a", actor}, linkDecision{selectAccount(t, db, "other"), selectAccount(t, db, "a")})
	checkFailure(err)
	if decisionState(t, db) != before {
		t.Fatal("failed event write changed the decision state")
	}
}

func TestAccountDecisionConcurrentMoves(t *testing.T) {
	db, actor := administrationDB(t)
	ctx, cancel := context.WithTimeout(t.Context(), postgresTestTimeout)
	defer cancel()
	for _, sub := range []string{"from", "alternative"} {
		startSession(t, db, identity{Subject: sub, Name: sub, Email: sub + "@" + domain, Domain: domain, Verified: true}, sub)
	}
	source := selectAccount(t, db, "from")
	tx := holdGrants(t, ctx, db)
	results := make(chan error, 2)
	for _, sub := range []string{"a", "alternative"} {
		target := selectAccount(t, db, sub)
		go func() {
			_, err := db.decide(ctx, writeActor{"a", actor}, linkDecision{source, target})
			results <- err
		}()
	}
	waitForWriters(t, ctx, tx, 2)
	if err := tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	one, two := <-results, <-results
	if !(one == nil && errors.Is(two, errStaleAccounts) || two == nil && errors.Is(one, errStaleAccounts)) {
		t.Fatalf("concurrent decisions: %v %v", one, two)
	}
	var count int
	err := db.pool.QueryRow(ctx, "SELECT count(*) FROM account_events WHERE kind='linked'").Scan(&count)
	if err != nil || count != 1 {
		t.Fatal(count, err)
	}
}

func TestAccountDecisionLockWait(t *testing.T) {
	db, actor := administrationDB(t)
	second := promoteRoot(t, db, actor, "second")
	ctx, cancel := context.WithTimeout(t.Context(), postgresTestTimeout)
	defer cancel()
	for _, tc := range []struct {
		change string
		want   error
	}{
		{`WITH assigned AS (
			INSERT INTO hub_grants (user_id,role,scope_kind) VALUES ($1,'it','corporate') RETURNING user_id
		)
		UPDATE users SET grant_revision=grant_revision+1 WHERE id IN (SELECT user_id FROM assigned)`, errStaleAccounts},
		{`UPDATE hub_sessions s SET account_id=a.id,user_id=a.user_id FROM user_accounts a
			WHERE a.user_id=$1 AND s.user_id<>a.user_id`, errForbidden},
	} {
		d := separateDecision{selectAccount(t, db, "a"), selectAccount(t, db, "second")}
		tx := holdGrants(t, ctx, db)
		done := make(chan error, 1)
		go func() {
			_, err := db.decide(ctx, writeActor{"a", actor}, d)
			done <- err
		}()
		waitForWriters(t, ctx, tx, 1)
		if _, err := tx.Exec(ctx, tc.change, second); err != nil {
			t.Fatal(err)
		}
		if err := tx.Commit(ctx); err != nil {
			t.Fatal(err)
		}
		if err := <-done; !errors.Is(err, tc.want) {
			t.Fatalf("waiting decision: got %v want %v", err, tc.want)
		}
	}
	var untouched bool
	err := db.pool.QueryRow(ctx, `SELECT NOT EXISTS (SELECT FROM account_separations)
		AND NOT EXISTS (SELECT FROM account_events WHERE kind='separated')`).Scan(&untouched)
	if err != nil || !untouched {
		t.Fatal(untouched, err)
	}
}

func TestDecisionSessionExpiresDuringAccountLock(t *testing.T) {
	db, actor := administrationDB(t)
	promoteRoot(t, db, actor, "second")
	d := separateDecision{selectAccount(t, db, "a"), selectAccount(t, db, "second")}
	expireDuringTargetLock(t, db, "SELECT FROM user_accounts FOR UPDATE", func(ctx context.Context) error {
		_, err := db.decide(ctx, writeActor{"a", actor}, d)
		return err
	})
	var changed bool
	err := db.pool.QueryRow(t.Context(), `SELECT EXISTS (SELECT FROM account_separations)
		OR EXISTS (SELECT FROM account_events WHERE kind='separated')`).Scan(&changed)
	if err != nil || changed {
		t.Fatalf("expired decision changed ownership evidence: %t, %v", changed, err)
	}
}
