package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"reflect"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
	"golang.org/x/oauth2"
)

const writeAddress = "j.stone@example.test"
const writePath = "/Stores/Findlay Toyota"
const writeOffice = "Findlay Toyota"
const writePassword = "LocalTestValue2!"

func providerDB(t *testing.T, transport http.RoundTripper) (postgres, writeActor, placement) {
	t.Helper()
	db, actor := administrationDB(t)
	db.syncMode = syncEnabled
	db.sources = testDirectorySources(t)
	db.sources.transport = tokenTransport(func(r *http.Request) (*http.Response, error) {
		switch r.URL.String() {
		case "https://oauth2.googleapis.com/token", "https://login.microsoftonline.com/" + readerTenant + "/oauth2/v2.0/token":
			r.Body.Close()
			return sourceResponse(200, readerToken), nil
		default:
			return transport.RoundTrip(r)
		}
	})
	execSQL(t, db.pool, `
		WITH owner AS (INSERT INTO users(name) VALUES ('Sample') RETURNING id)
		INSERT INTO user_accounts(user_id,provider,external_id,display_name,email,upn,user_type,state,last_seen_at)
		SELECT id,provider,gen_random_uuid()::text,'Sample',
			CASE WHEN provider='google' THEN 'sample@EXAMPLE.TEST' END,
			CASE WHEN provider='entra' THEN 'sample@example.test' END,
			CASE WHEN provider='entra' THEN 'Member' END,'active',now()
		FROM owner CROSS JOIN (VALUES ('google'),('entra')) p(provider)`)
	execSQL(t, db.pool, "UPDATE directory_state SET google_customer_id=$1,entra_tenant_id=$2", readerCustomer, readerTenant)
	site := registerRooftop(t, db, actor, "Findlay")
	store := registerDealer(t, db, actor, site.ID, "Toyota")
	who := writeActor{"a", actor}
	p, err := db.setPlacement(t.Context(), who, placement{store.ID, 0, writePath, writeOffice})
	if err != nil || p.Revision != 1 {
		t.Fatal(p, err)
	}
	return db, who, p
}

func TestAccountDomains(t *testing.T) {
	db, actor, mapping := providerDB(t, tokenTransport(func(*http.Request) (*http.Response, error) {
		t.Fatal("unexpected provider request")
		return nil, nil
	}))
	execSQL(t, db.pool, `
		INSERT INTO user_accounts(user_id,provider,external_id,display_name,email,upn,user_type,state,last_seen_at,missing_since)
		SELECT $1,'entra',gen_random_uuid()::text,'Other','other@ignored.test',upn,kind,state,now(),
			CASE WHEN missing THEN now() END
		FROM (VALUES
			('member@Department.Test','Member','active',false),
			('second@department.test','Member','active',false),
			('guest@outside.test','Guest','active',false),
			('unknown@unknown.test','unknown','active',false),
			('partner_site.test#EXT#@external.test','Member','active',false),
			('old@disabled.test','Member','disabled',false),
			('gone@removed.test','Member','active',true),
			('invalid@part@malformed.test','Member','active',false),
			('invalid@.test','Member','active',false)
		) AS people(upn,kind,state,missing)`, actor.expectedID)
	want := []accountDomain{{"entra", "department.test"}, {"entra", "example.test"}, {"google", "example.test"}}
	if got := readDirectory(t, db).Domains; !reflect.DeepEqual(got, want) {
		t.Fatal(got)
	}
	input := newAccount{"google", "department.test", "j.stone", "Jordan", "Stone", writePassword, storeTarget{mapping.DealershipID, mapping.Revision}}
	if _, err := db.createAccount(t.Context(), actor, input); err != errDomainChanged {
		t.Fatal("domain from another provider", err)
	}
	input.provider = "entra"
	execSQL(t, db.pool, `UPDATE user_accounts SET missing_since=now() WHERE upn ILIKE '%@department.test'`)
	if _, err := db.createAccount(t.Context(), actor, input); err != errDomainChanged {
		t.Fatal("domain disappeared", err)
	}
	input.domain = "example.test"
	for _, mode := range []directoryMode{syncDisabled, syncConfiguration} {
		db.syncMode = mode
		if readDirectory(t, db).Domains != nil {
			t.Fatal("disabled directory offered domains", mode)
		}
		if _, err := db.createAccount(t.Context(), actor, input); err != errSyncUnavailable {
			t.Fatal(mode, err)
		}
	}
	db.syncMode = syncEnabled
	db.sources.entraTenantID = readerClient
	if readDirectory(t, db).Domains != nil {
		t.Fatal("wrong tenant offered domains")
	}
	if _, err := db.createAccount(t.Context(), actor, input); err != errSyncUnavailable {
		t.Fatal("wrong tenant", err)
	}
}

func TestProviderLifecycle(t *testing.T) {
	const googleID = "78945"
	google := workspaceResult{ID: googleID, CustomerID: readerCustomer, PrimaryEmail: writeAddress, OrgUnitPath: writePath, Archived: json.RawMessage("false"), Suspended: new(bool)}
	graph := map[string]any{"id": fixtureEntra, "userPrincipalName": writeAddress, "officeLocation": writeOffice, "accountEnabled": true}
	var mutations []string
	db, actor, p := providerDB(t, tokenTransport(func(r *http.Request) (*http.Response, error) {
		if r.Header.Get("Authorization") != "Bearer directory-token" || r.URL.Scheme != "https" {
			t.Fatal("unauthorized request")
		}
		var body map[string]any
		if r.Body != nil {
			defer r.Body.Close()
			if json.NewDecoder(r.Body).Decode(&body) != nil {
				t.Fatal("bad body")
			}
		}
		if r.Method != "GET" {
			mutations = append(mutations, r.Method+" "+r.URL.Host)
		}
		status := 200
		var response any
		switch r.Method + " " + r.URL.String() {
		case "GET " + directoryURL + "/customer/" + readerCustomer + "/orgunits/Stores/Findlay%20Toyota":
			response = map[string]string{"orgUnitPath": writePath}
		case "GET " + directoryURL + "/customer/" + readerCustomer + "/orgunits/Stores/Akron":
			response = map[string]string{"orgUnitPath": "/Stores/Akron"}
		case "POST " + workspaceUsers:
			want := map[string]any{"name": map[string]any{"givenName": "Jordan", "familyName": "Stone"}, "primaryEmail": writeAddress,
				"orgUnitPath": writePath, "password": writePassword, "changePasswordAtNextLogin": true}
			if !reflect.DeepEqual(body, want) {
				t.Fatal("incorrect Google create")
			}
			response = google
		case "GET " + workspaceUsers + "/" + googleID:
			response = google
		case "PUT " + workspaceUsers + "/" + googleID:
			if len(body) != 1 {
				t.Fatal("expected single-field update")
			}
			if path, ok := body["orgUnitPath"].(string); ok {
				google.OrgUnitPath = path
			} else if archived, ok := body["archived"].(bool); ok {
				google.Archived, _ = json.Marshal(archived)
				*google.Suspended = !archived
			} else {
				t.Fatal("unexpected Google operation")
			}
			response = google
		case "POST " + graphUsers:
			profile := map[string]any{"password": writePassword, "forceChangePasswordNextSignIn": true}
			if body["userPrincipalName"] != writeAddress || body["mailNickname"] != "j.stone" || body["officeLocation"] != writeOffice ||
				body["accountEnabled"] != true || !reflect.DeepEqual(profile, body["passwordProfile"]) {
				t.Fatal("incorrect Entra create")
			}
			status, response = 201, graph
		case "GET " + graphUsers + "/" + fixtureEntra + "?$select=id,userPrincipalName,officeLocation,accountEnabled":
			response = graph
		case "DELETE " + graphUsers + "/" + fixtureEntra:
			if r.Body != nil {
				t.Fatal("unexpected delete body")
			}
			status = 204
		default:
			t.Fatal(r.Method, r.URL)
		}
		data, _ := json.Marshal(response)
		return &http.Response{StatusCode: status, Body: io.NopCloser(strings.NewReader(string(data)))}, nil
	}))
	ctx := t.Context()
	catalog := readDirectory(t, db)
	if !reflect.DeepEqual(catalog.Domains, []accountDomain{{"entra", "example.test"}, {"google", "example.test"}}) ||
		!reflect.DeepEqual(catalog.Placements, []placement{p}) {
		t.Fatal(catalog)
	}
	h := hub{origin: testOrigin, store: db}
	app := h.routes()
	create := func(provider string) selection {
		body := fmt.Sprintf(`{"expectedActorId":%q,"provider":%q,"givenName":"Jordan","familyName":"Stone","domain":"example.test","username":"J.Stone","password":%q,"dealershipId":%q,"placementRevision":1}`, actor.expectedID, provider, writePassword, p.DealershipID)
		r := serveRequest(app, adminRequest("POST", "/api/accounts", body, h.cookie(sessionCookie, "a", 0)))
		var result decisionResult
		if r.Code != 201 || json.Unmarshal(r.Body.Bytes(), &result) != nil || result.ActorID != actor.expectedID {
			t.Fatal(r.Code, r.Body)
		}
		u := grantTarget(t, db, result.UserID)
		if len(u.Grants) != 0 || len(u.StoreIDs) != 1 || u.StoreIDs[0] != p.DealershipID {
			t.Fatal(u)
		}
		accounts, err := db.accounts(ctx, "a", result.UserID, 1)
		if err != nil || len(accounts.Items) != 1 || accounts.Items[0].Location == nil {
			t.Fatal(accounts, err)
		}
		r = serveRequest(app, adminRequest("POST", "/api/accounts", body, h.cookie(sessionCookie, "a", 0)))
		checkResponse(t, r, 409, map[string]conflict{"error": errDuplicateAccount})
		return selection{accounts.Items[0].ID, u.version()}
	}
	g := create("google")
	e := create("entra")
	if latest := selectAccount(t, db, googleID); latest.AccountRevision != g.AccountRevision+1 {
		t.Fatal("matching creation must refresh review", g, latest)
	}
	if _, err := db.changeAccount(ctx, actor, accountChange{selection: g, kind: "archive"}); err != errStaleAccounts {
		t.Fatal("stale selection", err)
	}
	checkResponse(t, perform(app, "GET", "/api/placements", "", h.cookie(sessionCookie, "a", 0)), 200,
		placementOptions{actor.expectedID, []string{writePath}, []string{writeOffice}, []observedPair{}})
	for _, filter := range []userFilters{{Query: "findlay"}, {Store: p.DealershipID}, {Query: writeAddress}} {
		filter.Page = 1
		rows, err := db.users(ctx, "a", filter)
		if err != nil || rows.Total != 2 {
			t.Fatal(rows, err)
		}
	}
	startSession(t, db, identity{Subject: googleID, Name: "Jordan Stone", Domain: domain, Email: writeAddress, Verified: true}, "jordan")
	change := func(external, kind, state string) {
		t.Helper()
		s := selectAccount(t, db, external)
		command := map[string]any{"expectedActorId": actor.expectedID, "kind": kind, "accountId": s.AccountID,
			"userId": s.UserID, "revision": s.Revision, "accountRevision": s.AccountRevision}
		if kind == "delete" {
			command["confirmedUpn"] = strings.ToUpper(writeAddress)
			wrong, _ := json.Marshal(command)
			r := serveRequest(app, adminRequest("POST", "/api/account-changes", string(wrong), h.cookie(sessionCookie, "a", 0)))
			checkResponse(t, r, 409, map[string]conflict{"error": errStaleAccounts})
			command["confirmedUpn"] = writeAddress
		}
		encoded, _ := json.Marshal(command)
		body := string(encoded)
		r := serveRequest(app, adminRequest("POST", "/api/account-changes", body, h.cookie(sessionCookie, "a", 0)))
		checkResponse(t, r, 200, decisionResult{actor.expectedID, s.UserID})
		accounts, err := db.accounts(ctx, "a", s.UserID, 1)
		if err != nil || accounts.Items[0].State != state || (accounts.Items[0].MissingSince != nil) != (kind == "delete") {
			t.Fatal(accounts, err)
		}
		if _, err := db.changeAccount(ctx, actor, accountChange{selection: s, kind: kind}); err != errStaleAccounts {
			t.Fatal(err)
		}
	}
	change(googleID, "archive", "archived")
	if _, err := db.current(ctx, "jordan"); !errors.Is(err, pgx.ErrNoRows) {
		t.Fatal(err)
	}
	if users, err := db.users(ctx, "a", userFilters{State: "archived", Page: 1}); err != nil || users.Total != 1 || !reflect.DeepEqual(users.Items[0].Statuses, []stateCount{{"archived", 1}}) {
		t.Fatal(users, err)
	}
	change(googleID, "unarchive", "suspended")
	second := registerDealer(t, db, actor.expectedID, catalog.Rooftops[0].ID, "Honda")
	target, err := db.setPlacement(ctx, actor, placement{second.ID, 0, "/Stores/Akron", ""})
	if err != nil {
		t.Fatal(err)
	}
	_, err = db.changeAccount(ctx, actor, accountChange{selection: selectAccount(t, db, googleID), kind: "move", store: storeTarget{target.DealershipID, target.Revision}})
	if err != nil || google.OrgUnitPath != "/Stores/Akron" {
		t.Fatal(err)
	}
	before := selectAccount(t, db, googleID)
	change(fixtureEntra, "delete", "active")
	if latest := selectAccount(t, db, googleID); latest.AccountRevision != before.AccountRevision+1 {
		t.Fatal("address reuse evidence must refresh review", before, latest)
	}
	checkResponse(t, perform(app, "GET", "/api/placements", "", h.cookie(sessionCookie, "a", 0)), 200,
		placementOptions{actor.expectedID, []string{"/Stores/Akron"}, []string{}, []observedPair{}})
	for account, count := range map[accountID]int{g.AccountID: 4, e.AccountID: 2} {
		history, err := db.history(ctx, "a", account, 1)
		if err != nil || history.Total != count || history.Items[count-1].Kind != "created" ||
			history.Items[0].ActorName == nil || *history.Items[0].ActorName != "A" {
			t.Fatal(history, err)
		}
	}
	if !reflect.DeepEqual(mutations, []string{"POST admin.googleapis.com", "POST graph.microsoft.com", "PUT admin.googleapis.com", "PUT admin.googleapis.com", "PUT admin.googleapis.com", "DELETE graph.microsoft.com"}) {
		t.Fatal(mutations)
	}
}

func TestPlacementRefusals(t *testing.T) {
	db, actor, p := providerDB(t, tokenTransport(func(*http.Request) (*http.Response, error) { t.Fatal("unexpected network"); return nil, nil }))
	ctx := t.Context()
	other := registerDealer(t, db, actor.expectedID, readDirectory(t, db).Rooftops[0].ID, "Honda")
	if _, err := db.setPlacement(ctx, actor, placement{other.ID, 0, strings.ToLower(writePath), ""}); err != errDestinationTaken {
		t.Fatal(err)
	}
	if _, err := db.setPlacement(ctx, actor, placement{other.ID, 0, "", writeOffice}); err != errDestinationTaken {
		t.Fatal(err)
	}
	next, err := db.setPlacement(ctx, actor, placement{p.DealershipID, 1, "/New", ""})
	if err != nil || next.Revision != 2 {
		t.Fatal(next, err)
	}
	if _, err := db.setPlacement(ctx, actor, p); err != errPlacement {
		t.Fatal(err)
	}
	a := newAccount{provider: "entra", domain: "example.test", store: storeTarget{p.DealershipID, 2}}
	if _, err := db.createAccount(ctx, actor, a); err != errPlacement {
		t.Fatal(err)
	}
	a.provider = "google"
	a.store.revision = 1
	if _, err := db.createAccount(ctx, actor, a); err != errPlacement {
		t.Fatal(err)
	}
	a.store.revision = 2
	execSQL(t, db.pool, `UPDATE user_accounts SET last_seen_at=now(),state='active'`)
	s := selectAccount(t, db, "a")
	for kind, want := range map[string]error{"archive": errProtectedAccount, "unarchive": errStaleAccounts, "delete": errStaleAccounts, "suspend": errInvalidRequest} {
		if _, err := db.changeAccount(ctx, actor, accountChange{selection: s, kind: kind}); err != want {
			t.Fatal(kind, err)
		}
	}
	execSQL(t, db.pool, `DELETE FROM hub_role_actions WHERE role='root' AND action='hub.google.create'`)
	if _, err := db.createAccount(ctx, actor, a); err != errForbidden {
		t.Fatal(err)
	}
	execSQL(t, db.pool, schema)
	db.sources.googleCustomerID = "OTHER"
	if _, err := db.createAccount(ctx, actor, a); err != errSyncUnavailable {
		t.Fatal(err)
	}
	db.sources.googleCustomerID = readerCustomer
	claimedRun(t, db)
	if _, err := db.createAccount(ctx, actor, a); err != errSyncBusy {
		t.Fatal(err)
	}
}

func TestProviderFailureIsNotRetried(t *testing.T) {
	for status, want := range map[int]error{400: errProviderRejected, 403: errProviderDenied, 409: errDuplicateAccount, 429: errProviderRejected, 500: errUnconfirmed, 307: errUnconfirmed, 201: errUnconfirmed} {
		calls := 0
		transport := tokenTransport(func(r *http.Request) (*http.Response, error) {
			calls++
			r.Body.Close()
			return &http.Response{StatusCode: status, Body: io.NopCloser(strings.NewReader("private provider failure"))}, nil
		})
		s := providerSession{&oauth2.Token{AccessToken: "test"}, transport, readerCustomer}
		_, err := s.create(t.Context(), newAccount{provider: "entra"}, writeOffice)
		if err != want || calls != 1 {
			t.Fatalf("status %d: %v, %d calls", status, err, calls)
		}
	}
}

func TestPlacementSync(t *testing.T) {
	db, _ := administrationDB(t)
	snapshot := directoryFixture()
	g := snapshot.Google["g"]
	e := snapshot.Entra[fixtureEntra]
	g.OrgUnitPath = writePath
	e.OfficeLocation = writeOffice
	snapshot.Google["g"], snapshot.Entra[fixtureEntra] = g, e
	publishSnapshot(t, db, snapshot)
	options, err := db.placementOptions(t.Context(), "a")
	if err != nil || !reflect.DeepEqual(options.Pairs, []observedPair{{writePath, writeOffice, 1}}) {
		t.Fatal(options, err)
	}
	before := selectAccount(t, db, "g")
	accounts, err := db.accounts(t.Context(), "a", before.UserID, 1)
	if err != nil || len(accounts.Items) != 2 || *accounts.Items[0].Location != writePath || *accounts.Items[1].Location != writeOffice {
		t.Fatal(accounts, err)
	}
	g.OrgUnitPath = "/New"
	e.OfficeLocation = ""
	snapshot.Google["g"], snapshot.Entra[fixtureEntra] = g, e
	publishSnapshot(t, db, snapshot)
	options, err = db.placementOptions(t.Context(), "a")
	if err != nil || len(options.Pairs) != 0 {
		t.Fatal(options, err)
	}
	after := selectAccount(t, db, "g")
	accounts, err = db.accounts(t.Context(), "a", before.UserID, 1)
	if err != nil || after.AccountRevision != before.AccountRevision+1 || *accounts.Items[0].Location != "/New" || accounts.Items[1].Location != nil {
		t.Fatal(accounts, err)
	}
}

func TestLinkedDestinations(t *testing.T) {
	db, _ := administrationDB(t)
	execSQL(t, db.pool, `
		WITH people AS (
			INSERT INTO users(name) VALUES ('north-a'),('north-b'),('south'),('guest'),('disabled'),('archived'),
				('missing'),('root-unit'),('two-offices') RETURNING id,name
		), accounts AS (
			INSERT INTO user_accounts(user_id,provider,external_id,display_name,email,upn,user_type,state,missing_since)
			SELECT id,provider,gen_random_uuid()::text,name,
				CASE WHEN provider='google' THEN name||'@example.test' END,
				CASE WHEN provider='entra' THEN name||'@example.test' END,
				CASE WHEN provider='entra' THEN CASE WHEN name='guest' THEN 'Guest' ELSE 'Member' END END,
				CASE WHEN provider='entra' AND name='disabled' THEN 'disabled'
				     WHEN provider='google' AND name='archived' THEN 'archived' ELSE 'active' END,
				CASE WHEN provider='entra' AND name='missing' THEN now() END
			FROM people CROSS JOIN LATERAL (
				VALUES ('google'),('entra'),(CASE WHEN name='two-offices' THEN 'entra' END)
			) p(provider) WHERE provider IS NOT NULL RETURNING id,provider,display_name
		)
		INSERT INTO account_locations(account_id,location)
		SELECT id, CASE provider
			WHEN 'google' THEN CASE display_name WHEN 'root-unit' THEN '/' WHEN 'south' THEN '/South' ELSE '/North' END
			WHEN 'entra' THEN CASE display_name WHEN 'south' THEN 'South' ELSE 'North' END END
		FROM accounts`)
	options, err := db.placementOptions(t.Context(), "a")
	want := []observedPair{{"/North", "North", 2}, {"/South", "South", 1}}
	if err != nil || !reflect.DeepEqual(options.Pairs, want) {
		t.Fatal(options, err)
	}
}

func TestProviderCommitAfterDisconnect(t *testing.T) {
	ctx, disconnect := context.WithCancel(t.Context())
	defer disconnect()
	calls := 0
	db, actor, store := providerDB(t, tokenTransport(func(r *http.Request) (*http.Response, error) {
		defer r.Body.Close()
		calls++
		disconnect()
		return &http.Response{StatusCode: 201, Body: io.NopCloser(strings.NewReader(
			`{"id":"` + fixtureEntra + `","userPrincipalName":"j.stone@example.test","officeLocation":"Findlay Toyota"}`))}, nil
	}))
	input := newAccount{"entra", "example.test", "j.stone", "Jordan", "Stone", writePassword, storeTarget{store.DealershipID, store.Revision}}
	result, err := db.createAccount(ctx, actor, input)
	if err != nil || calls != 1 || selectAccount(t, db, fixtureEntra).UserID != result.UserID {
		t.Fatal(result, err)
	}
	if _, err := db.createAccount(ctx, actor, input); !errors.Is(err, context.Canceled) || calls != 1 {
		t.Fatal("canceled request", calls, err)
	}
}

func TestProviderRequests(t *testing.T) {
	db, actor, p := providerDB(t, tokenTransport(func(*http.Request) (*http.Response, error) {
		t.Fatal("unexpected provider request")
		return nil, nil
	}))
	h := hub{origin: testOrigin, store: db}
	app := h.routes()
	session := h.cookie(sessionCookie, "a", 0)
	data := func(value any) string {
		t.Helper()
		encoded, err := json.Marshal(value)
		if err != nil {
			t.Fatal(err)
		}
		return string(encoded)
	}
	mapping := map[string]any{"expectedActorId": actor.expectedID, "dealershipId": p.DealershipID, "googlePath": writePath, "entraOffice": writeOffice, "revision": p.Revision}
	create := map[string]any{"expectedActorId": actor.expectedID, "provider": "entra", "username": "j.stone", "domain": "example.test", "password": writePassword,
		"givenName": "Jordan", "familyName": "Stone", "dealershipId": p.DealershipID, "placementRevision": p.Revision}
	change := map[string]any{"expectedActorId": actor.expectedID, "userId": testActorID, "accountId": testTargetID, "revision": 1, "accountRevision": 1, "kind": "archive"}
	for _, tc := range []struct {
		path    string
		body    map[string]any
		invalid map[string][]any
	}{
		{"/api/placements", mapping, map[string][]any{
			"googlePath":  {nil, "/", "stores/invalid", "//", "/A//B", "/A/../B", "/./B", "/A/ ", "/A/\nB", "/" + strings.Repeat("a", maxPathBytes)},
			"entraOffice": {" Finder", strings.Repeat("A", maxOfficeRunes+1), false},
			"revision":    {"1", -1},
		}},
		{"/api/accounts", create, map[string][]any{
			"provider": {"workspace", "", nil}, "googlePath": {"/Override"}, "placementRevision": {0, -1, 1.5},
			"domain": {"example.test/path", ""}, "givenName": {" ", strings.Repeat("a", 101)}, "familyName": {"A\nB"},
			"username": {"j.stone@test", "bad..name", "-name", strings.Repeat("a", 65)}, "password": {"short", "no spaces here", strings.Repeat("p", 101)},
		}},
		{"/api/account-changes", change, map[string][]any{
			"kind": {"suspend", "remove", "move", "delete", false}, "accountId": {"not-an-id"}, "revision": {-1, "1"}, "archived": {true}, "confirmedUpn": {writeAddress},
		}},
	} {
		for field, values := range tc.invalid {
			for _, invalid := range values {
				body := make(map[string]any)
				for key, value := range tc.body {
					body[key] = value
				}
				body[field] = invalid
				w := serveRequest(app, adminRequest("POST", tc.path, data(body), session))
				if w.Code != http.StatusBadRequest || w.Body.Len() != 0 {
					t.Errorf("%s field %s: status %d", tc.path, field, w.Code)
				}
			}
		}
		body := data(tc.body)
		checkResponse(t, serveRequest(app, adminRequest("POST", tc.path, body, nil)), 401, nil)
		r := adminRequest("POST", tc.path, body, session)
		r.Header.Set("Origin", "https://elsewhere.example.test")
		checkResponse(t, serveRequest(app, r), 403, nil)
		checkResponse(t, serveRequest(app, adminRequest("POST", tc.path, strings.Replace(body, string(actor.expectedID), testSiteID, 1), session)), 403, nil)
	}
	execSQL(t, db.pool, "DELETE FROM hub_role_actions WHERE role='root' AND action<>'hub.access.view'")
	for path, body := range map[string]any{"/api/placements": mapping, "/api/accounts": create, "/api/account-changes": change} {
		checkResponse(t, serveRequest(app, adminRequest("POST", path, data(body), session)), 403, nil)
	}
	checkResponse(t, perform(app, "GET", "/api/placements", "", session), 403, nil)
}
