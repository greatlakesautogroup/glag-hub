package main

import (
	"encoding/json"
	"net/url"
	"strings"
	"testing"
)

func TestUsersHTTP(t *testing.T) {
	db, actor := administrationDB(t)
	execSQL(t, db.pool, `
		INSERT INTO user_accounts (user_id,provider,external_id,display_name,state,upn,user_type,aliases,last_seen_at)
		VALUES ($1,'entra',$2,'Other Name','disabled','guest@tenant.test','Guest',ARRAY['hidden@example.test'],clock_timestamp())`, actor, fixtureEntra)
	h := hub{origin: testOrigin, store: db}
	app := h.routes()
	cookie := h.cookie(sessionCookie, "a", 0)
	detail := "/api/users/" + strings.ToUpper(string(actor))
	get := func(path string) []byte {
		t.Helper()
		w := perform(app, "GET", path, "", cookie)
		body := w.Body.String()
		if w.Code != 200 || w.Header().Get("Cache-Control") != "no-store" {
			t.Fatalf("%s: %d %s", path, w.Code, body)
		}
		for _, private := range []string{fixtureEntra, "hidden@example.test", "aliases", "externalId", "providerId", "lastLoginAt"} {
			if strings.Contains(body, private) {
				t.Fatalf("unexpected field on %s: %s", path, private)
			}
		}
		return w.Body.Bytes()
	}
	var catalog map[string]json.RawMessage
	if err := json.Unmarshal(get("/api/access"), &catalog); err != nil || len(catalog) != 6 || string(catalog["domains"]) != "null" || catalog["users"] != nil {
		t.Fatal(catalog, err)
	}
	var p page[user]
	if err := json.Unmarshal(get("/api/users?provider=both&role=role%3Aroot&q=%20hidden%20"), &p); err != nil || p.Total != 1 || p.Page != 1 || p.ActorID != actor || len(p.Items) != 1 || p.Items[0].ID != actor {
		t.Fatal(p, err)
	}
	var d userDetail
	if err := json.Unmarshal(get(detail), &d); err != nil || d.ActorID != actor || d.User.ID != actor || d.CreatedAt.IsZero() || d.FirstSignedInAt == nil {
		t.Fatal(d, err)
	}
	var accounts page[map[string]any]
	if err := json.Unmarshal(get(detail+"/accounts"), &accounts); err != nil || accounts.Total != 2 || len(accounts.Items) != 2 {
		t.Fatal(accounts, err)
	}
	g, e := accounts.Items[0], accounts.Items[1]
	if len(g) != 10 || g["provider"] != "google" || g["verifiedForLogin"] != true || g["lastSeenAt"] != nil || len(e) != 12 ||
		e["provider"] != "entra" || e["userType"] != "Guest" || e["email"] != nil || e["upn"] != "guest@tenant.test" || e["verifiedForLogin"] != false {
		t.Fatal(accounts)
	}
	get("/api/users?page=1000000&q=" + url.QueryEscape(strings.Repeat("界", maxSearchRunes)))
	for _, path := range []string{"/api/users", detail, detail + "/accounts"} {
		checkResponse(t, perform(app, "GET", path, "", nil), 401, nil)
		checkResponse(t, perform(app, "GET", path, "", h.cookie(sessionCookie, "unknown", 0)), 401, nil)
	}
	for _, suffix := range []string{"", "/accounts"} {
		checkResponse(t, perform(app, "GET", "/api/users/"+testTargetID+suffix, "", cookie), 404, nil)
	}
	startSession(t, db, identity{Subject: "viewer", Name: "Viewer", Domain: domain, Verified: true, Email: "viewer@" + domain}, "viewer")
	for _, path := range []string{"/api/users", "/api/users/" + testTargetID, "/api/users/" + testTargetID + "/accounts"} {
		checkResponse(t, perform(app, "GET", path, "", h.cookie(sessionCookie, "viewer", 0)), 403, nil)
	}
}

func TestUsersRequestBounds(t *testing.T) {
	db, actor := administrationDB(t)
	h := hub{origin: testOrigin, store: db}
	app := h.routes()
	cookie := h.cookie(sessionCookie, "a", 0)
	for _, suffix := range []string{"?page=0", "?page=-1", "?page=1.5", "?page=1000001", "?page=1&page=1", "?page=",
		"?q=a&q=b", "?q=%FF", "?q=%00", "?q=" + url.QueryEscape(strings.Repeat("界", maxSearchRunes+1)),
		"?review=false", "?review=1", "?provider=", "?provider=unknown", "?role=root", "?role=role:missing", "?role=",
		"?size=0", "?size=101", "?state=unknown", "?store=abc", "?store=", "?state=", "?unknown=1", "/invalid", "/invalid/accounts", "/" + string(actor) + "?page=1", "/" + string(actor) + "/accounts?review=true"} {
		w := perform(app, "GET", "/api/users"+suffix, "", cookie)
		if w.Code != 400 {
			t.Errorf("%s: %d", suffix, w.Code)
		}
	}
	checkResponse(t, perform(app, "GET", "/api/users?q="+strings.Repeat("a", maxQueryBytes), "", cookie), 414, nil)
	checkResponse(t, serveRequest(app, adminRequest("PUT", "/api/access", strings.Repeat(" ", maxBodyBytes+1), cookie)), 413, nil)
	execSQL(t, db.pool, "UPDATE users SET name=repeat('x',$1) WHERE id=$2", maxResponseBytes, actor)
	checkResponse(t, perform(app, "GET", "/api/users/"+string(actor), "", cookie), 503, nil)
	checkResponse(t, perform(app, "GET", "/api/users", "", cookie), 503, nil)
}
