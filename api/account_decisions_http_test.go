package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"
)

const decisionsPath = "/api/account-decisions"

func pairRequest(t *testing.T, actor userID, kind string, source, target selection) string {
	t.Helper()
	body, err := json.Marshal(map[string]any{
		"expectedActorId": strings.ToUpper(string(actor)), "kind": kind,
		"accountId": strings.ToUpper(string(source.AccountID)), "source": source.userVersion,
		"otherAccountId": target.AccountID, "target": target.userVersion,
	})
	if err != nil {
		t.Fatal(err)
	}
	return string(body)
}

func TestAccountDecisionHTTP(t *testing.T) {
	db, actor := administrationDB(t)
	startSession(t, db, identity{Subject: "b", Name: "Reviewer", Domain: domain, Email: testEmail, Verified: true}, "b")
	root, reviewer := selectAccount(t, db, "a"), selectAccount(t, db, "b")
	manager := reviewer.UserID
	h := hub{origin: testOrigin, store: db}
	app := h.routes()
	session, admin := h.cookie(sessionCookie, "b", 0), h.cookie(sessionCookie, "a", 0)
	base := "/api/accounts/" + strings.ToUpper(string(reviewer.AccountID))
	matches, history := base+"/matches", base+"/history"
	save := func(cookie *http.Cookie, body string) *httptest.ResponseRecorder {
		return serveRequest(app, adminRequest("POST", decisionsPath, body, cookie))
	}
	separate := pairRequest(t, manager, "separate", reviewer, root)
	checkWriteHeaders(t, app, func() *http.Request { return adminRequest("POST", decisionsPath, separate, session) })
	checkResponse(t, save(nil, separate), 401, nil)
	checkResponse(t, save(session, separate), 403, nil)
	for _, path := range []string{history, matches} {
		checkResponse(t, perform(app, "GET", path, "", nil), 401, nil)
		checkResponse(t, perform(app, "GET", path, "", session), 403, nil)
		missing := strings.Replace(path, strings.ToUpper(string(reviewer.AccountID)), testTargetID, 1)
		checkResponse(t, perform(app, "GET", missing, "", session), 403, nil)
		checkResponse(t, perform(app, "GET", missing, "", admin), 404, nil)
		for _, suffix := range []string{"?page=0", "?page=1&page=2", "?q=a"} {
			checkResponse(t, perform(app, "GET", path+suffix, "", admin), 400, nil)
		}
		checkResponse(t, perform(app, "GET", strings.Replace(path, base, "/api/accounts/not-a-uuid", 1), "", admin), 400, nil)
	}
	execSQL(t, db.pool, `
		INSERT INTO hub_roles (code,label,department) VALUES ('reviewer','Reviewer','Accounts');
		INSERT INTO hub_role_scopes (role,kind) VALUES ('reviewer','global');
		INSERT INTO hub_role_actions (role,action) VALUES ('reviewer','hub.accounts.manage')`)
	execSQL(t, db.pool, "INSERT INTO hub_grants (user_id,role,scope_kind) VALUES ($1,'reviewer','global')", manager)
	checkResponse(t, save(session, separate), 403, nil)
	checkResponse(t, perform(app, "GET", matches, "", session), 403, nil)
	execSQL(t, db.pool, "INSERT INTO hub_role_actions (role,action) VALUES ('reviewer','hub.access.view')")
	response := perform(app, "GET", matches, "", session)
	var matchesPage page[candidate]
	if err := json.Unmarshal(response.Body.Bytes(), &matchesPage); err != nil || matchesPage.Total != 1 || len(matchesPage.Items) != 1 ||
		matchesPage.ActorID != manager || matchesPage.Page != 1 {
		t.Fatalf("matches: %d %s %v", response.Code, response.Body, err)
	}
	checkResponse(t, response, 200, matchesPage)
	match := matchesPage.Items[0]
	if match.User.ID != actor || match.Account.ID != root.AccountID || match.Account.UserID != root.UserID || !match.Account.VerifiedForLogin ||
		!reflect.DeepEqual(match.User.Grants, rootGrants()) || !slices.Equal(match.Reasons, []string{"exact", "localPart", "existingOwners", "grants"}) {
		t.Fatal(match)
	}
	before := decisionState(t, db)
	checkResponse(t, save(session, pairRequest(t, manager, "link", reviewer, root)), 403, nil)
	split := fmt.Sprintf(`{"expectedActorId":"%s","kind":"split","source":{"userId":"%s","revision":%d,"accountRevision":%d},"accountId":"%s"}`,
		manager, reviewer.UserID, reviewer.Revision, reviewer.AccountRevision, reviewer.AccountID)
	checkResponse(t, save(session, split), 403, nil)
	checkResponse(t, save(admin, separate), 403, nil)
	checkResponse(t, save(admin, strings.Replace(split, string(manager), string(actor), 1)), 409, map[string]string{"error": "invalid_link"})
	checkResponse(t, save(admin, pairRequest(t, actor, "link", reviewer, root)), 409, map[string]string{"error": "source_grants"})
	if decisionState(t, db) != before {
		t.Fatal("denied decisions changed data")
	}
	expected := decisionResult{reviewer.UserID, reviewer.UserID}
	checkResponse(t, save(session, separate), 200, expected)
	checkResponse(t, save(session, separate), 409, map[string]string{"error": "stale_accounts"})
	checkResponse(t, perform(app, "GET", matches, "", session), 200, page[candidate]{ActorID: manager, Page: 1, Items: []candidate{}})
	events := perform(app, "GET", history, "", session)
	var eventPage page[accountEvent]
	if err := json.Unmarshal(events.Body.Bytes(), &eventPage); err != nil || eventPage.Total != 2 || len(eventPage.Items) != 2 ||
		eventPage.Items[0].Kind != "separated" || *eventPage.Items[0].ActorID != reviewer.UserID ||
		eventPage.Items[0].FromUserID != nil || eventPage.Items[0].ToUserID != nil || eventPage.Items[0].RunID != nil {
		t.Fatalf("history: %d %s %v", events.Code, events.Body, err)
	}
	checkResponse(t, events, 200, eventPage)
	reviewerNow, rootNow := selectAccount(t, db, "b"), selectAccount(t, db, "a")
	if reviewerNow.AccountRevision != reviewer.AccountRevision+1 || rootNow.AccountRevision != root.AccountRevision+1 {
		t.Fatal(reviewerNow, rootNow)
	}
	stable := decisionState(t, db)
	checkResponse(t, save(session, pairRequest(t, manager, "separate", rootNow, reviewerNow)), 200, decisionResult{reviewer.UserID, root.UserID})
	if decisionState(t, db) != stable {
		t.Fatal("reverse separation created a second event")
	}
	execSQL(t, db.pool, "DELETE FROM hub_grants WHERE role='reviewer'")
	checkResponse(t, save(admin, pairRequest(t, actor, "link", reviewerNow, rootNow)), 200, decisionResult{root.UserID, root.UserID})
	checkResponse(t, perform(app, "GET", "/api/me", "", session), 401, nil)
}

func TestAccountDecisionInvalidHTTP(t *testing.T) {
	db, actor := administrationDB(t)
	h := hub{origin: testOrigin, store: db}
	app := h.routes()
	admin := h.cookie(sessionCookie, "a", 0)
	a := selectAccount(t, db, "a")
	b := selection{accountID(testSiteID), userVersion{testTargetID, 0, 0}}
	pair := pairRequest(t, actor, "link", a, b)
	before := decisionState(t, db)
	save := func(body string) *httptest.ResponseRecorder {
		return serveRequest(app, adminRequest("POST", decisionsPath, body, admin))
	}
	checkResponse(t, save(pair), 404, nil)
	for _, change := range [][2]string{
		{`"link"`, `"split"`}, {`"link"`, `"merge"`}, {`"link"`, `"link","extra":1`},
		{`"accountId"`, `"AccountId"`}, {`"otherAccountId"`, `"otherAccountID"`},
		{`"source"`, `"owner"`}, {`"target"`, `"destination"`}, {`"target":{`, `"target":{"other":true,`},
		{`"source":{`, `"source":{"revision":9,`}, {`"userId"`, `"userID"`},
		{`"revision":0`, `"revision":null`}, {`"accountRevision":0`, `"accountRevision":-1`},
		{`"revision":0`, `"revision":1.5`}, {`"accountRevision":0`, `"accountRevision":"0"`},
		{testTargetID, "invalid"}, {testSiteID, "invalid"},
	} {
		body := strings.Replace(pair, change[0], change[1], 1)
		if body == pair {
			t.Fatalf("invalid fixture %v", change)
		}
		checkResponse(t, save(body), 400, nil)
	}
	if before != decisionState(t, db) {
		t.Fatal("invalid requests changed state")
	}
}

func TestAccountDecisionPagination(t *testing.T) {
	db, actor := administrationDB(t)
	source := selectAccount(t, db, "a")
	execSQL(t, db.pool, `
		INSERT INTO users(id,name) VALUES ($1,'Alpha'),($2,'Zulu')`, testTargetID, testSiteID)
	execSQL(t, db.pool, `
		INSERT INTO user_accounts (user_id,provider,external_id,display_name,email,state)
		SELECT $1,'google','candidate-'||i,'A','unrelated-'||i||'@example.test','active'
		FROM generate_series(1,$2::int) i`, testTargetID, pageSize)
	execSQL(t, db.pool, `
		INSERT INTO user_accounts (user_id,provider,external_id,display_name,email,state)
		VALUES ($1,'google','exact','Zulu',$2,'active')`, testSiteID, testEmail)
	execSQL(t, db.pool, `
		INSERT INTO account_events(kind,account_id,other_account_id,actor_id,occurred_at)
		SELECT 'separated',id,$1,$2,statement_timestamp() FROM user_accounts WHERE id<>$1`, source.AccountID, actor)
	var matches []accountID
	var history []string
	for n := 1; n <= 3; n++ {
		p, err := db.matches(t.Context(), "a", source.AccountID, n)
		if err != nil || p.Page != n || p.Total != pageSize+1 || p.Items == nil || len(p.Items) != min(pageSize, max(0, p.Total-(n-1)*pageSize)) {
			t.Fatal(p, err)
		}
		for _, c := range p.Items {
			matches = append(matches, c.Account.ID)
		}
		events, err := db.history(t.Context(), "a", source.AccountID, n)
		if err != nil || events.Page != n || events.Total != pageSize+2 || events.Items == nil || len(events.Items) != min(pageSize, max(0, events.Total-(n-1)*pageSize)) {
			t.Fatal(events, err)
		}
		for _, event := range events.Items {
			if event.OccurredAt.Location() != time.UTC {
				t.Fatal(event.OccurredAt)
			}
			if event.Kind == "separated" {
				history = append(history, event.ID)
			}
		}
	}
	if matches[0] != selectAccount(t, db, "exact").AccountID || !slices.IsSorted(matches[1:]) || len(slices.Compact(matches)) != pageSize+1 {
		t.Fatal(matches)
	}
	slices.Reverse(history)
	if !slices.IsSorted(history) || len(slices.Compact(history)) != pageSize+1 {
		t.Fatal(history)
	}
}
