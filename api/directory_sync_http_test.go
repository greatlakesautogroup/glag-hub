package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestDirectorySyncHTTP(t *testing.T) {
	db, actor := administrationDB(t)
	const path = "/api/directory-sync"
	body := `{"expectedActorId":"` + strings.ToUpper(string(actor)) + `"}`
	cookie := hub{origin: testOrigin}.cookie(sessionCookie, "a", 0)
	for _, mode := range []directoryMode{syncDisabled, syncConfiguration} {
		db.syncMode = mode
		h := hub{origin: testOrigin, store: db, login: stubGoogle{identity{Subject: "a", Name: "A", Email: testEmail, Domain: domain, Verified: true}}}
		app := h.routes()
		flow := findCookie(t, perform(app, "GET", "/api/auth/google", "", nil), flowCookie)
		callback := callbackPath + "?code=ok&state=" + binding("state", flow.Value)
		session := findCookie(t, perform(app, "GET", callback, "", flow), sessionCookie)
		checkResponse(t, perform(app, "GET", path, "", session), 200, syncStatus{ActorID: actor, Mode: mode, UsableRoots: 1})
		checkResponse(t, serveRequest(app, adminRequest("POST", path, body, cookie)), 409, map[string]string{"error": "sync_unavailable"})
	}
	db.syncMode = syncEnabled
	h := hub{origin: testOrigin, store: db}
	app := h.routes()
	post := func() *http.Request { return adminRequest("POST", path, body, cookie) }
	for _, method := range []string{"GET", "POST"} {
		checkResponse(t, serveRequest(app, adminRequest(method, path, body, nil)), 401, nil)
		checkResponse(t, serveRequest(app, adminRequest(method, path+"?q=x", body, cookie)), 400, nil)
	}
	checkWriteHeaders(t, app, post)
	for _, invalid := range []string{`{}`, `{"expectedActorId":null}`, strings.Replace(body, "}", `,"extra":1}`, 1), body + body} {
		checkResponse(t, serveRequest(app, adminRequest("POST", path, invalid, cookie)), 400, nil)
	}
	checkResponse(t, serveRequest(app, adminRequest("POST", path, `{"expectedActorId":"`+testTargetID+`"}`, cookie)), 403, nil)
	for _, permission := range []action{actionHubAccessView, actionHubDirectorySync} {
		execSQL(t, db.pool, `DELETE FROM hub_role_actions WHERE role='root' AND action=$1`, permission)
		checkResponse(t, perform(app, "GET", path, "", cookie), 403, nil)
		checkResponse(t, serveRequest(app, post()), 403, nil)
		execSQL(t, db.pool, `INSERT INTO hub_role_actions(role,action) VALUES ('root',$1)`, permission)
	}
	read := func() syncStatus {
		t.Helper()
		w := perform(app, "GET", path, "", cookie)
		var status syncStatus
		if err := json.Unmarshal(w.Body.Bytes(), &status); err != nil {
			t.Fatal(w.Code, err)
		}
		checkResponse(t, w, 200, status)
		if status.ActorID != actor || status.Mode != syncEnabled || status.NextDueAt == nil {
			t.Fatal(status)
		}
		return status
	}
	if status := read(); status.Current != nil || status.Latest != nil || status.UsableRoots != 1 || status.LastSuccessAt != nil {
		t.Fatal(status)
	}
	w := serveRequest(app, post())
	var accepted syncAccepted
	if err := json.Unmarshal(w.Body.Bytes(), &accepted); err != nil {
		t.Fatal(w.Code, err)
	}
	checkResponse(t, w, 202, accepted)
	current := read().Current
	if accepted.ActorID != actor || current == nil || current.ID == "" || current.ID != accepted.Run.ID || current.State != "queued" ||
		current.Trigger != "manual" || current.QueuedAt.IsZero() || current.StartedAt != nil || current.FinishedAt != nil || current.Counts != nil || current.ErrorCode != nil {
		t.Fatal(accepted, current)
	}
	checkResponse(t, serveRequest(app, post()), 409, map[string]string{"error": "sync_busy"})
	id, _, err := db.claimDirectory(t.Context(), true)
	if err != nil || id != current.ID || read().Current.State != "running" {
		t.Fatal(id, err)
	}
	counts, err := db.publish(t.Context(), id, directoryFixture())
	if err != nil {
		t.Fatal(err)
	}
	status := read()
	if status.Current != nil || status.Latest.State != "succeeded" || *status.Latest.Counts != counts ||
		!status.LastSuccessAt.Equal(*status.Latest.FinishedAt) || status.UsableRoots != 0 {
		t.Fatal(status)
	}
	id = claimedRun(t, db)
	if err := db.failRun(t.Context(), id, invalidDirectoryData); err != nil {
		t.Fatal(err)
	}
	failed := read()
	if failed.Latest.State != "failed" || *failed.Latest.ErrorCode != invalidDirectoryData || failed.Latest.Counts != nil ||
		!failed.LastSuccessAt.Equal(*status.LastSuccessAt) {
		t.Fatal(failed)
	}
	var denied *httptest.ResponseRecorder
	expireWhileWaiting(t, db, "a", func(ctx context.Context) { denied = serveRequest(app, post().WithContext(ctx)) })
	checkResponse(t, denied, 401, nil)
}
