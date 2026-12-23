package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"
)

func directoryResponse[T any](t *testing.T, response *httptest.ResponseRecorder, status int) T {
	t.Helper()
	var result T
	if response.Code != status || response.Header().Get("Cache-Control") != "no-store" ||
		json.Unmarshal(response.Body.Bytes(), &result) != nil {
		t.Fatalf("expected %d and private JSON, got %d %s", status, response.Code, response.Body)
	}
	return result
}

const (
	tripleOne = "00000000-0000-4000-8000-000000000021"
	tripleTwo = "00000000-0000-4000-8000-000000000022"
)

func importSources(t *testing.T, sources directorySources, missing, failEntra bool) directorySources {
	t.Helper()
	return fakeDirectory(t, sources, func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		switch {
		case r.Host == graphHost && !q.Has("$skiptoken"):
			fmt.Fprintf(w, `{"value":[%s],"@odata.nextLink":%q}`, graphUser, graphContinuation)
		case r.Host == graphHost && failEntra:
			http.Error(w, "second page refused", http.StatusForbidden)
		case r.Host == graphHost:
			fmt.Fprintf(w, `{"value":[
				{"id":%q,"userPrincipalName":"one@tenant.test","mail":"triple@example.test","userType":"Member","accountEnabled":true},
				{"id":%q,"userPrincipalName":"two@tenant.test","mail":"triple@example.test","accountEnabled":false}
			]}`, tripleOne, tripleTwo)
		case !q.Has("pageToken"):
			fmt.Fprintf(w, `{"nextPageToken":"next","users":[%s,
				{"id":"admin","customerId":%q,"primaryEmail":%q,"suspended":false}
			]}`, workspaceUser, readerCustomer, testEmail)
		default:
			fmt.Fprintf(w, `{"users":[{"id":"triple","customerId":%q,"primaryEmail":"triple@example.test","suspended":false}`, readerCustomer)
			if !missing {
				fmt.Fprintf(w, `,{"id":"seasonal","customerId":%q,"primaryEmail":"seasonal@example.test","suspended":false}`, readerCustomer)
			}
			io.WriteString(w, `]}`)
		}
	})
}

func TestDirectoryIntegration(t *testing.T) {
	pool := testPostgres(t)
	execSQL(t, pool, schema)
	initial := postgres{pool: pool, bootstrapRootEmail: testEmail, syncMode: syncDisabled}
	root := identity{Subject: "admin", Name: "Administrator", Email: testEmail, Domain: domain, Verified: true}
	start := func(store postgres) http.Handler {
		return hub{origin: testOrigin, store: store, login: stubGoogle{root}}.routes()
	}
	app := start(initial)
	session := loginCookie(t, app)
	actor := userAtRevision(t, pool, root.Subject, 1)
	checkRoot := func(cookie *http.Cookie) {
		t.Helper()
		p := directoryResponse[profile](t, perform(app, "GET", "/api/me", "", cookie), 200)
		actions := p.Actions["global"]
		if p.ID != actor || !slices.Contains(actions, actionHubDirectorySync) ||
			!slices.Contains(actions, actionHubAccountsManage) || !slices.Contains(actions, actionHubGrantsReplace) {
			t.Fatalf("wrong profile for Root: %+v", p)
		}
	}
	checkRoot(session)
	checkResponse(t, perform(app, "GET", "/api/directory-sync", "", session), 200,
		syncStatus{ActorID: actor, Mode: syncDisabled, UsableRoots: 1})
	execSQL(t, pool, schema)
	app = start(postgres{pool: pool, syncMode: syncDisabled})
	checkRoot(session)
	fresh := loginCookie(t, app)
	checkRoot(fresh)
	if fresh.Value == session.Value {
		t.Fatal("new sign-in reused a session token")
	}

	sources := testDirectorySources(t)
	db := postgres{pool: pool, syncMode: syncEnabled, sources: importSources(t, sources, false, true)}
	app = start(db)
	domains := func() []accountDomain {
		t.Helper()
		return directoryResponse[directory](t, perform(app, "GET", "/api/access", "", fresh), 200).Domains
	}
	users := func(query string, total int) {
		t.Helper()
		list := directoryResponse[page[user]](t, perform(app, "GET", "/api/users"+query, "", fresh), 200)
		if list.ActorID != actor || list.Total != total || len(list.Items) != total {
			t.Fatalf("users%s: %+v, want total %d", query, list, total)
		}
	}
	users("", 1)
	before := decisionState(t, db)
	failed := runImport(t, db, app, actor, session)
	if failed.State != "failed" || failed.ErrorCode == nil || *failed.ErrorCode != entraFailure ||
		failed.Counts != nil || decisionState(t, db) != before {
		t.Fatalf("partial publication after Entra failure: %+v", failed)
	}
	users("", 1)
	input := newAccount{"google", "example.test", "j.stone", "Jordan", "Stone", writePassword, storeTarget{testSiteID, 1}}
	if _, err := db.createAccount(t.Context(), writeActor{fresh.Value, actor}, input); err != errSyncUnavailable || domains() != nil {
		t.Fatal("failed first import exposed provider changes", err)
	}

	db.sources = importSources(t, sources, false, false)
	app = start(db)
	complete := runImport(t, db, app, actor, fresh)
	want := syncCounts{Google: 4, Entra: 3, UsersCreated: 5, AutoLinked: 1, ReviewUsers: 3}
	if complete.Counts == nil || *complete.Counts != want || complete.State != "succeeded" {
		t.Fatalf("complete retry: %+v, want %+v", complete.Counts, want)
	}
	users("", 6)
	wantDomains := []accountDomain{{"entra", "tenant.test"}, {"google", domain}, {"google", "example.test"}}
	if got := domains(); !slices.Equal(got, wantDomains) {
		t.Fatal("published domains", got)
	}
	users("?review=true", 3)
	users("?provider=both", 1)
	auto := selectAccount(t, db, "0123")
	accounts := directoryResponse[page[account]](t, perform(app, "GET", "/api/users/"+string(auto.UserID)+"/accounts", "", session), 200)
	if accounts.ActorID != actor || accounts.Total != 2 || len(accounts.Items) != 2 ||
		accounts.Items[0].ID != auto.AccountID || accounts.Items[1].Provider != "entra" {
		t.Fatalf("automatic pair: %+v", accounts)
	}
	resolveTriple(t, db, app, actor, session)
	users("", 5)
	users("?review=true", 0)
	users("?provider=both", 2)
	db.sources = importSources(t, sources, true, false)
	app = start(db)
	absent := runImport(t, db, app, actor, fresh)
	want = syncCounts{Google: 3, Entra: 3, NewlyMissing: 1, ReviewUsers: 1}
	if absent.Counts == nil || *absent.Counts != want {
		t.Fatalf("missing account: %+v, want %+v", absent.Counts, want)
	}
	users("?review=true", 1)
	data := decisionState(t, db)
	execSQL(t, pool, schema)
	restarted := postgres{pool: pool, syncMode: syncEnabled, sources: db.sources}
	app = start(restarted)
	if data != decisionState(t, restarted) {
		t.Fatal("schema replay changed account ownership, grants, history or sessions")
	}
	checkRoot(session)
	checkRoot(fresh)
	if got := domains(); !slices.Equal(got, wantDomains) {
		t.Fatal("domains after restart", got)
	}
	replay := runImport(t, restarted, app, actor, session)
	want.NewlyMissing = 0
	if replay.Counts == nil || *replay.Counts != want {
		t.Fatalf("repeated import: %+v, want %+v", replay.Counts, want)
	}
	users("", 5)
	users("?review=true", 1)
	var ok bool
	err := pool.QueryRow(t.Context(), `SELECT
		(SELECT count(*) FROM hub_grants) = 1
		AND EXISTS (SELECT FROM hub_grants WHERE user_id=$3 AND role='root' AND scope_kind='global')
		AND (SELECT count(*) FROM hub_sessions s JOIN user_accounts a
			ON (s.account_id,s.user_id)=(a.id,a.user_id) WHERE s.user_id=$3 AND a.external_id=$6) = 2
		AND (SELECT count(*) FROM account_events) = 11
		AND (SELECT count(*) FROM account_events WHERE kind='discovered' AND actor_id=$3 AND to_user_id=$3) = 1
		AND (SELECT count(*) FROM account_events WHERE kind='discovered' AND run_id=$1) = 5
		AND (SELECT count(*) FROM account_events WHERE kind='autoLinked' AND run_id=$1) = 1
		AND (SELECT count(*) FROM account_events WHERE kind='missing' AND run_id=$2) = 1
		AND (SELECT count(*) FROM account_events WHERE kind='linked' AND actor_id=$3) = 1
		AND (SELECT count(*) FROM account_events WHERE kind='separated' AND actor_id=$3) = 2
		AND (SELECT count(*) FROM account_separations) = 2
		AND (SELECT count(*) FROM users WHERE retired_at IS NULL) = 5
		AND (SELECT count(*) FROM user_accounts) = 7
		AND (SELECT missing_since IS NOT NULL FROM user_accounts WHERE external_id='seasonal')
		AND (SELECT count(*) FROM directory_runs WHERE finished_at IS NOT NULL) = 4
		AND (SELECT google_customer_id=$4 AND entra_tenant_id=$5 FROM directory_state WHERE id=1)`,
		complete.ID, absent.ID, actor, readerCustomer, readerTenant, root.Subject).Scan(&ok)
	if err != nil || !ok || selectAccount(t, restarted, "0123") != auto {
		t.Fatalf("publication records or automatic pair changed: %v, %v", ok, err)
	}
}

func runImport(t *testing.T, db postgres, app http.Handler, actor userID, cookie *http.Cookie) syncRun {
	t.Helper()
	const path = "/api/directory-sync"
	body := `{"expectedActorId":"` + string(actor) + `"}`
	request := adminRequest("POST", path, body, cookie)
	accepted := directoryResponse[syncAccepted](t, serveRequest(app, request), 202)
	ctx, cancel := context.WithTimeout(t.Context(), postgresTestTimeout)
	defer cancel()
	id, remaining, err := db.claimDirectory(ctx, true)
	if err != nil || id == "" || id != accepted.Run.ID || accepted.ActorID != actor || accepted.Run.State != "queued" {
		t.Fatalf("manual claim %s: %+v, %v", id, accepted, err)
	}
	db.runDirectory(ctx, id, remaining)
	status := directoryResponse[syncStatus](t, perform(app, "GET", path, "", cookie), 200)
	if status.ActorID != actor || status.Current != nil || status.Latest == nil ||
		status.Latest.ID != id || status.UsableRoots != 1 || status.Latest.Trigger != "manual" {
		t.Fatalf("status for %s: %+v", id, status)
	}
	return *status.Latest
}

func resolveTriple(t *testing.T, db postgres, app http.Handler, actor userID, cookie *http.Cookie) {
	t.Helper()
	triple := selectAccount(t, db, "triple")
	path := "/api/accounts/" + string(triple.AccountID)
	matches := directoryResponse[page[candidate]](t, perform(app, "GET", path+"/matches", "", cookie), 200)
	if matches.ActorID != actor || matches.Total != 2 || len(matches.Items) != 2 {
		t.Fatalf("triple suggestions: %+v", matches)
	}
	for _, item := range matches.Items {
		if !slices.Contains(item.Reasons, "multiple") || !slices.Contains(item.Reasons, "exact") {
			t.Fatalf("missing review evidence: %+v", item)
		}
	}
	for _, step := range []struct{ kind, from, to string }{
		{"link", tripleOne, "triple"},
		{"separate", "triple", tripleTwo},
		{"separate", tripleOne, tripleTwo},
	} {
		source := selectAccount(t, db, step.from)
		target := selectAccount(t, db, step.to)
		body := pairRequest(t, actor, step.kind, source, target)
		request := adminRequest("POST", decisionsPath, body, cookie)
		checkResponse(t, serveRequest(app, request), 200, decisionResult{actor, triple.UserID})
	}
	history := directoryResponse[page[accountEvent]](t, perform(app, "GET", path+"/history", "", cookie), 200)
	if history.ActorID != actor || history.Total != 3 || selectAccount(t, db, tripleOne).UserID != triple.UserID ||
		selectAccount(t, db, tripleTwo).UserID == triple.UserID {
		t.Fatalf("reviewed triple: %+v", history)
	}
}
