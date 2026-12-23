package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
)

const (
	testActorID  = "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa"
	testTargetID = "bbbbbbbb-bbbb-4bbb-8bbb-bbbbbbbbbbbb"
	testSiteID   = "cccccccc-cccc-4ccc-8ccc-cccccccccccc"
)

func signedInHub(t *testing.T, store *memoryStore) (http.Handler, *http.Cookie) {
	t.Helper()
	user := identity{Subject: "a", Name: "A", Domain: domain, Email: testEmail, Verified: true}
	app := hub{testOrigin, stubGoogle{user}, store}.routes()
	return app, loginCookie(t, app)
}

func loginCookie(t *testing.T, app http.Handler) *http.Cookie {
	t.Helper()
	flow := findCookie(t, perform(app, "GET", "/api/auth/google", "", nil), flowCookie)
	path := callbackPath + "?code=ok&state=" + binding("state", flow.Value)
	return findCookie(t, perform(app, "GET", path, "", flow), sessionCookie)
}

func adminRequest(method, path, body string, session *http.Cookie) *http.Request {
	r := httptest.NewRequest(method, testOrigin+path, strings.NewReader(body))
	r.Header.Set("Origin", testOrigin)
	r.Header.Set("Content-Type", "application/json; charset=utf-8")
	if session != nil {
		r.AddCookie(session)
	}
	return r
}

func serveRequest(app http.Handler, r *http.Request) *httptest.ResponseRecorder {
	w := httptest.NewRecorder()
	app.ServeHTTP(w, r)
	return w
}

func checkResponse(t *testing.T, w *httptest.ResponseRecorder, status int, want any) {
	t.Helper()
	if w.Code != status || w.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("got %d %s %s, want %d no-store", w.Code, w.Header(), w.Body, status)
	}
	if want == nil {
		if w.Body.Len() != 0 {
			t.Fatalf("unexpected body %q", w.Body.String())
		}
		return
	}
	body, err := json.Marshal(want)
	if err != nil || w.Header().Get("Content-Type") != "application/json" || strings.TrimSpace(w.Body.String()) != string(body) {
		t.Fatalf("got %s %q, want JSON %s: %v", w.Header(), w.Body.String(), body, err)
	}
}

func TestAdministrationHTTP(t *testing.T) {
	const rooftopBody = `{"expectedActorId":"` + testActorID + `","name":"West"}`
	const dealerBody = `{"expectedActorId":"` + testActorID + `","rooftopId":"` + testSiteID + `","name":"Toyota"}`
	const accessBody = `{"expectedActorId":"` + testActorID + `","userId":"` + testTargetID + `","revision":1,"accountRevision":1,"after":[]}`
	for _, tc := range []struct{ method, path, body string }{
		{"GET", "/api/access", ""},
		{"POST", "/api/rooftops", rooftopBody},
		{"POST", "/api/dealerships", dealerBody},
		{"PUT", "/api/access", accessBody},
	} {
		t.Run(tc.method+tc.path, func(t *testing.T) {
			store := &memoryStore{}
			app, cookie := signedInHub(t, store)
			request := func() *http.Request { return adminRequest(tc.method, tc.path, tc.body, cookie) }
			checkResponse(t, serveRequest(app, request()), 403, nil)
			store.data.ActorID = testActorID
			checkResponse(t, serveRequest(app, adminRequest(tc.method, tc.path, tc.body, nil)), 401, nil)
			store.user.Domain = "other.test"
			checkResponse(t, serveRequest(app, request()), 401, nil)
			store.user.Domain = domain
			store.failure = pgx.ErrNoRows
			checkResponse(t, serveRequest(app, request()), 401, nil)
			store.failure = errors.New("store unavailable")
			checkResponse(t, serveRequest(app, request()), 503, nil)
			checkResponse(t, perform(app, "POST", "/api/logout", testOrigin, cookie), 204, nil)
			checkResponse(t, serveRequest(app, request()), 401, nil)
		})
		if tc.method != "GET" {
			app, cookie := signedInHub(t, &memoryStore{data: directory{ActorID: testTargetID}})
			checkResponse(t, serveRequest(app, adminRequest(tc.method, tc.path, tc.body, cookie)), 403, nil)
			app, cookie = signedInHub(t, &memoryStore{data: directory{ActorID: testActorID}})
			checkWriteHeaders(t, app, func() *http.Request { return adminRequest(tc.method, tc.path, tc.body, cookie) })
		}
	}
	for _, tc := range []struct {
		err    error
		status int
		body   any
	}{
		{errNotFound, 404, nil},
		{errLastRoot, 409, map[string]string{"error": "last_root"}},
		{errStaleGrants, 409, map[string]string{"error": "stale_grants"}},
		{errStaleAccounts, 409, map[string]string{"error": "stale_accounts"}},
		{errInvalidLink, 409, map[string]string{"error": "invalid_link"}},
		{errSourceGrants, 409, map[string]string{"error": "source_grants"}},
		{errSyncBusy, 409, map[string]string{"error": "sync_busy"}},
		{errSyncUnavailable, 409, map[string]string{"error": "sync_unavailable"}},
		{errors.New("stale_grants"), 503, nil},
	} {
		app, cookie := signedInHub(t, &memoryStore{data: directory{ActorID: testActorID}, failure: fmt.Errorf("private detail: %w", tc.err)})
		r := adminRequest("PUT", "/api/access", accessBody, cookie)
		checkResponse(t, serveRequest(app, r), tc.status, tc.body)
	}
}

func checkWriteHeaders(t *testing.T, app http.Handler, request func() *http.Request) {
	t.Helper()
	for _, tc := range []struct {
		key, value string
		status     int
	}{
		{"Origin", "", 403},
		{"Origin", "https://other.example.test", 403},
		{"Content-Type", "", 415},
		{"Content-Type", "text/plain", 415},
		{"Content-Type", "application/json; invalid", 415},
	} {
		r := request()
		r.Header.Del(tc.key)
		if tc.value != "" {
			r.Header.Set(tc.key, tc.value)
		}
		checkResponse(t, serveRequest(app, r), tc.status, nil)
	}
}

func TestInvalidWrites(t *testing.T) {
	data := directory{ActorID: testActorID, Rooftops: []rooftop{{testSiteID, "East"}}}
	store := &memoryStore{data: data, failure: errors.New("invalid request reached storage")}
	app, cookie := signedInHub(t, store)
	reject := func(method, path, body string) {
		t.Helper()
		r := adminRequest(method, path, body, cookie)
		checkResponse(t, serveRequest(app, r), 400, nil)
	}
	const actor = `"expectedActorId":"` + testActorID + `"`
	const parent = `"rooftopId":"` + testSiteID + `"`
	const site = `{` + actor + `,"name":"West"}`
	for _, body := range []string{
		"", `null`, `[]`, `{}`, site + `{}`, site + `!`, `{"name":"West"}`, `{` + actor + `}`,
		strings.Replace(site, "West", "\xff", 1), strings.Replace(site, "}", ",}", 1),
		`{` + actor + `,` + actor + `,"name":"West"}`, `{"expectedActorId":null,"name":"West"}`,
		`{"expectedActorID":"` + testActorID + `","name":"West"}`, `{"expectedActorId":"bad","name":"West"}`,
		`{` + actor + `,"name":"West","name":"West"}`, `{` + actor + `,"name":"West","\u006eame":"West"}`,
		`{` + actor + `,"Name":"West"}`, `{` + actor + `,"name":"West","extra":0}`,
	} {
		reject("POST", "/api/rooftops", body)
	}
	for _, name := range []string{`null`, `1`, `""`, `" \n\t"`, `"A\u0000B"`, `"` + strings.Repeat("界", 101) + `"`} {
		reject("POST", "/api/rooftops", `{`+actor+`,"name":`+name+`}`)
		reject("POST", "/api/dealerships", `{`+actor+`,`+parent+`,"name":`+name+`}`)
	}
	for _, field := range []string{`"rooftopId":null`, `"rooftopId":"invalid"`, parent + `,` + parent, `"rooftopID":"` + testSiteID + `"`} {
		reject("POST", "/api/dealerships", `{`+actor+`,`+field+`,"name":"Toyota"}`)
	}
	const target = `"userId":"` + testTargetID + `"`
	const edit = `{` + actor + `,` + target + `,"revision":0,"accountRevision":0,"after":`
	for _, body := range []string{
		`{` + actor + `,` + target + `,"revision":0,"after":[]}`,
		`{` + actor + `,` + target + `,"accountRevision":0,"after":[]}`,
		`{` + actor + `,` + target + `,"revision":0,"accountRevision":0}`,
		`{` + actor + `,"revision":0,"accountRevision":0,"after":[]}`,
		`{` + target + `,"revision":0,"accountRevision":0,"after":[]}`,
		strings.Replace(edit, "userId", "accountId", 1) + `[]}`,
		strings.Replace(edit, "accountRevision", "AccountRevision", 1) + `[]}`,
		edit + `[],"revision":0}`, edit + `[],"after":[]}`, edit + `[],"x":1}`,
		edit + `[],"accountRevision":1}`,
		edit + `null}`, edit + `{}}`, edit + `[null]}`, edit + `[{}]}`,
		strings.Replace(edit, testTargetID, "invalid", 1) + `[]}`,
	} {
		reject("PUT", "/api/access", body)
	}
	for _, revision := range []string{`null`, `"0"`, `-1`, `1.5`, `true`, `2147483648`} {
		for _, field := range []string{`"revision":`, `"accountRevision":`} {
			reject("PUT", "/api/access", strings.Replace(edit, field+"0", field+revision, 1)+`[]}`)
		}
	}
	const global = `{"kind":"corporate"}`
	const scoped = `{"kind":"rooftop","id":"` + testSiteID + `"}`
	const it = `{"role":"it","scope":` + global + `}`
	const local = `{"role":"it","scope":` + scoped + `}`
	for _, row := range []string{
		it + `,` + it, local + `,` + strings.Replace(local, testSiteID, strings.ToUpper(testSiteID), 1),
		`{"role":1,"scope":` + global + `}`, `{"role":"it"}`, `{"scope":` + global + `}`,
		`{"role":"it","role":"it","scope":` + global + `}`,
		`{"role":null,"scope":` + global + `}`, `{"role":"it","scope":null}`,
		`{"role":"it","scope":` + global + `,"levels":null}`, `{"role":"it","scope":` + global + `,"levels":[]}`,
		`{"role":"it","scope":` + global + `,"extra":false}`,
		`{"role":"it","scope":` + global + `,"levels":{"unknown":"view"}}`,
		strings.Replace(it, `"it"`, `""`, 1), strings.Replace(local, `"it"`, `"it\u0000"`, 1),
	} {
		reject("PUT", "/api/access", edit+`[`+row+`]}`)
	}
	for _, invalid := range []string{
		`{"kind":"global","id":null}`, `{"kind":"global","id":""}`, `{"kind":"global","x":0}`,
		`{"kind":"global","kind":"global"}`, `{"Kind":"global"}`, `{"kind":null}`, `{"kind":"region"}`,
		`{"kind":"rooftop"}`, `{"kind":"dealership","id":null}`, `{"kind":"dealership","id":"invalid"}`,
	} {
		reject("PUT", "/api/access", edit+`[`+strings.Replace(it, global, invalid, 1)+`]}`)
	}
}

func TestAdministrationPostgres(t *testing.T) {
	db, a := administrationDB(t)
	startSession(t, db, identity{Verified: true, Subject: "b", Name: "B", Domain: domain, Email: testEmail}, "b")
	b := userAtRevision(t, db.pool, "b", 0)
	execSQL(t, db.pool, "INSERT INTO users (id, name, retired_at) VALUES ($1, 'Retired', now())", testTargetID)
	h := hub{origin: testOrigin, store: db}
	app := h.routes()
	session := h.cookie(sessionCookie, "a", 0)
	checkResponse(t, perform(app, "GET", "/api/access", "", session), 200, readDirectory(t, db))
	write := func(method, path, body string) *httptest.ResponseRecorder {
		return serveRequest(app, adminRequest(method, path, body, session))
	}
	actor := strings.ToUpper(string(a))
	name := strings.Repeat("界", 100)
	body := fmt.Sprintf(`{"expectedActorId":"%s","name":"  %s\t"}`, actor, name)
	w := write("POST", "/api/rooftops", body)
	var site rooftop
	if err := json.Unmarshal(w.Body.Bytes(), &site); err != nil || site.ID == "" || site.Name != name {
		t.Fatalf("rooftop %d %s: %v", w.Code, w.Body, err)
	}
	checkResponse(t, w, 200, site)
	dealerBody := fmt.Sprintf(`{"expectedActorId":"%s","rooftopId":"%s","name":" Toyota "}`, actor, strings.ToUpper(site.ID))
	w = write("POST", "/api/dealerships", dealerBody)
	var dealer dealership
	if err := json.Unmarshal(w.Body.Bytes(), &dealer); err != nil || dealer.ID == "" || dealer.Name != "Toyota" || dealer.RooftopID != site.ID {
		t.Fatalf("dealership %d %s: %v", w.Code, w.Body, err)
	}
	checkResponse(t, w, 200, dealer)
	want := grantTarget(t, db, b)
	edit := fmt.Sprintf(`{"expectedActorId":"%s","userId":"%s","revision":0,"accountRevision":%d,"after":[
		{"role":"root","scope":{"kind":"global"}},
		{"role":"sales_manager","scope":{"kind":"dealership","id":"%s"}},
		{"role":"general_manager","scope":{"kind":"rooftop","id":"%s"}}
	]}`, actor, strings.ToUpper(string(b)), want.AccountRevision, strings.ToUpper(dealer.ID), strings.ToUpper(site.ID))
	want.Revision = 1
	want.Grants = []grant{
		{"general_manager", scope{scopeRooftop, site.ID}},
		{"root", scope{Kind: scopeGlobal}},
		{"sales_manager", scope{scopeDealership, dealer.ID}},
	}
	for _, invalid := range []string{
		strings.Replace(edit, `"sales_manager"`, `"it"`, 1),
		strings.Replace(edit, `"general_manager"`, `"it_director"`, 1),
		strings.Replace(edit, `"sales_manager"`, `"unknown"`, 1),
		strings.Replace(edit, `"sales_manager"`, `"root"`, 1),
		strings.Replace(edit, `"global"`, `"corporate"`, 1),
	} {
		checkResponse(t, write("PUT", "/api/access", invalid), 400, nil)
	}
	checkResponse(t, write("PUT", "/api/access", edit), 200, want)
	const revokeBody = `{"expectedActorId":"%s","userId":"%s","revision":1,"accountRevision":%d,"after":[]}`
	revoke := fmt.Sprintf(revokeBody, a, b, want.AccountRevision)
	want.Revision = 2
	want.Grants = []grant{}
	checkResponse(t, write("PUT", "/api/access", revoke), 200, want)
	before := readDirectory(t, db)
	checkResponse(t, perform(app, "GET", "/api/access", "", session), 200, before)
	checkResponse(t, perform(app, "GET", "/api/access", "", h.cookie(sessionCookie, "b", 0)), 403, nil)
	checkResponse(t, write("PUT", "/api/access", edit), 409, map[string]string{"error": "stale_grants"})
	demote := fmt.Sprintf(revokeBody, a, a, grantTarget(t, db, a).AccountRevision)
	checkResponse(t, write("PUT", "/api/access", demote), 409, map[string]string{"error": "last_root"})
	checkResponse(t, write("PUT", "/api/access", strings.Replace(revoke, string(b), site.ID, 1)), 404, nil)
	checkResponse(t, write("PUT", "/api/access", strings.Replace(revoke, string(b), testTargetID, 1)), 404, nil)
	checkResponse(t, write("POST", "/api/dealerships", strings.Replace(dealerBody, strings.ToUpper(site.ID), string(b), 1)), 404, nil)
	checkUnchanged(t, db, before)
}

func checkUnchanged(t *testing.T, db postgres, before directory) {
	t.Helper()
	if got := readDirectory(t, db); !reflect.DeepEqual(got, before) {
		t.Fatalf("denial changed directory: %+v", got)
	}
}

func TestGrantDraftAfterMove(t *testing.T) {
	db, actor := administrationDB(t)
	execSQL(t, db.pool, "INSERT INTO users (id, name) VALUES ($1, 'Target')", testTargetID)
	execSQL(t, db.pool, `
		INSERT INTO user_accounts (user_id, provider, external_id, display_name, state, upn, user_type)
		VALUES ($1, 'entra', gen_random_uuid()::text, 'Guest', 'active', 'guest@example.test', 'Guest')`, actor)
	before := grantTarget(t, db, testTargetID)
	execSQL(t, db.pool, `
		WITH moved AS (
			UPDATE user_accounts SET user_id=$1 WHERE provider='entra' RETURNING user_id
		)
		UPDATE users SET account_revision=account_revision+1 WHERE id=$2 OR id IN (SELECT user_id FROM moved)`,
		testTargetID, actor)
	target := grantTarget(t, db, testTargetID)
	if target.EntraCount != 1 || target.Email != nil || target.AccountRevision == before.AccountRevision {
		t.Fatalf("post-move target: %+v", target)
	}
	h := hub{origin: testOrigin, store: db}
	app := h.routes()
	cookie := h.cookie(sessionCookie, "a", 0)
	save := func(snapshot user, after []grant) *httptest.ResponseRecorder {
		t.Helper()
		raw, err := json.Marshal(after)
		if err != nil {
			t.Fatal(err)
		}
		body := fmt.Sprintf(`{"expectedActorId":"%s","userId":"%s","revision":%d,"accountRevision":%d,"after":%s}`,
			actor, snapshot.ID, snapshot.Revision, snapshot.AccountRevision, raw)
		return serveRequest(app, adminRequest("PUT", "/api/access", body, cookie))
	}
	for _, after := range [][]grant{before.Grants, rootGrants(), {{"removed", scope{Kind: scopeGlobal}}}} {
		checkResponse(t, save(before, after), 409, map[string]string{"error": "stale_accounts"})
	}
	execSQL(t, db.pool, "UPDATE users SET name=repeat('x',$1) WHERE id=$2", maxResponseBytes, target.ID)
	checkResponse(t, save(target, rootGrants()), 503, nil)
	execSQL(t, db.pool, "UPDATE users SET name=$1 WHERE id=$2", target.Name, target.ID)
	if got := grantTarget(t, db, target.ID); !reflect.DeepEqual(got, target) {
		t.Fatalf("rejected save changed grant target: %+v", got)
	}
	saved := target
	saved.Grants = rootGrants()
	saved.Revision++
	for range 2 {
		checkResponse(t, save(target, saved.Grants), 200, saved)
	}
}

func TestAdministrativeSessionChanges(t *testing.T) {
	db, a := administrationDB(t)
	b := promoteRoot(t, db, a, "b")
	site := registerRooftop(t, db, a, "East")
	h := hub{origin: testOrigin, store: db}
	app := h.routes()
	before := readDirectory(t, db)
	checkResponse(t, perform(app, "GET", "/api/access", "", h.cookie(sessionCookie, "a", 0)), 200, before)
	for _, tc := range []struct{ method, path, body string }{
		{"POST", "/api/rooftops", `{"expectedActorId":"%s","name":"West"}`},
		{"POST", "/api/dealerships", `{"expectedActorId":"%s","rooftopId":"` + site.ID + `","name":"Toyota"}`},
		{"PUT", "/api/access", `{"expectedActorId":"%s","userId":"` + string(b) + `","revision":1,"accountRevision":1,"after":[]}`},
	} {
		write := func(ctx context.Context, token string, actor userID) *httptest.ResponseRecorder {
			r := adminRequest(tc.method, tc.path, fmt.Sprintf(tc.body, actor), h.cookie(sessionCookie, token, 0))
			return serveRequest(app, r.WithContext(ctx))
		}
		t.Run(tc.method+tc.path, func(t *testing.T) {
			checkResponse(t, write(t.Context(), "b", before.ActorID), 403, nil)
			checkUnchanged(t, db, before)
			const token = "expiring"
			startSession(t, db, identity{Name: "b", Verified: true, Subject: "b", Domain: domain, Email: testEmail}, token)
			var w *httptest.ResponseRecorder
			expireWhileWaiting(t, db, token, func(ctx context.Context) { w = write(ctx, token, b) })
			checkResponse(t, w, 401, nil)
			checkUnchanged(t, db, before)
		})
	}
}
