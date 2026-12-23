package main

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
	"golang.org/x/oauth2"
)

const (
	testOrigin = "https://hub.example.test"
	testEmail  = "test@" + domain
)

type stubGoogle struct {
	user identity
}

func (g stubGoogle) loginURL(verifier, domain string) string {
	return "https://accounts.google.com/?state=" + binding("state", verifier) + "&hd=" + domain
}

func (g stubGoogle) exchange(ctx context.Context, code, verifier string) (identity, error) {
	if code != "ok" {
		return identity{}, errors.New("exchange failed")
	}
	return g.user, nil
}

type memoryStore struct {
	hubStore
	token   string
	user    identity
	data    directory
	failure error
}

func (s *memoryStore) start(ctx context.Context, user identity, token, previous string) error {
	s.token, s.user = token, user
	return nil
}

func (s *memoryStore) current(ctx context.Context, token string) (profile, error) {
	if token == "" || token != s.token || s.user.Domain != domain {
		return profile{}, pgx.ErrNoRows
	}
	actions := map[string][]action{}
	if s.data.ActorID != "" {
		actions["global"] = []action{actionHubAccessView}
	}
	return profile{ID: s.data.ActorID, Email: s.user.Email, Actions: actions}, nil
}

func (s *memoryStore) end(ctx context.Context, token string) error {
	if s.token == token {
		s.token = ""
	}
	return nil
}

func (s *memoryStore) authorize(ctx context.Context, actor writeActor) error {
	p, err := s.current(ctx, actor.token)
	if err != nil {
		return err
	}
	if !slices.Contains(p.Actions["global"], actionHubAccessView) || s.data.ActorID != actor.expectedID {
		return errForbidden
	}
	return s.failure
}

func (s *memoryStore) directory(ctx context.Context, token string) (directory, error) {
	return s.data, s.authorize(ctx, writeActor{token, s.data.ActorID})
}

func (s *memoryStore) addRooftop(ctx context.Context, actor writeActor, name string) (rooftop, error) {
	return rooftop{Name: name}, s.authorize(ctx, actor)
}

func (s *memoryStore) addDealership(ctx context.Context, actor writeActor, rooftopID, name string) (dealership, error) {
	return dealership{RooftopID: rooftopID, Name: name}, s.authorize(ctx, actor)
}

func (s *memoryStore) replaceGrants(ctx context.Context, actor writeActor, target userVersion, after []grant) (user, error) {
	return user{ID: target.UserID, Revision: target.Revision, AccountRevision: target.AccountRevision, Grants: after}, s.authorize(ctx, actor)
}

func testHub(user identity) http.Handler {
	h := hub{testOrigin, stubGoogle{user}, &memoryStore{}}
	return h.routes()
}

func perform(app http.Handler, method, target, origin string, cookie *http.Cookie) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, testOrigin+target, nil)
	if origin != "" {
		r.Header.Set("Origin", origin)
	}
	if cookie != nil {
		r.AddCookie(cookie)
	}
	w := httptest.NewRecorder()
	app.ServeHTTP(w, r)
	return w
}

func findCookie(t *testing.T, w *httptest.ResponseRecorder, name string) *http.Cookie {
	t.Helper()
	for _, c := range w.Result().Cookies() {
		if c.Name == "__Host-"+name && c.HttpOnly && c.Secure && c.SameSite == http.SameSiteLaxMode && c.Path == "/" && c.Value != "" {
			return c
		}
	}
	t.Fatalf("missing or unsafe cookie %s", name)
	return nil
}

func TestAPIRoutes(t *testing.T) {
	app := hub{}.routes()
	for _, tc := range []struct {
		method, path string
		want         int
	}{
		{"GET", "/healthz", 204},
		{"HEAD", "/healthz", 204},
		{"POST", "/healthz", 405},
		{"GET", "/", 404},
		{"GET", "/api/missing", 404},
		{"HEAD", "/api/missing", 404},
		{"POST", "/api/me", 405},
	} {
		w := perform(app, tc.method, tc.path, "", nil)
		if w.Code != tc.want {
			t.Errorf("%s %s: got %d, want %d", tc.method, tc.path, w.Code, tc.want)
		}
	}
}

func TestAuthenticatedQueryPolicy(t *testing.T) {
	app, session := signedInHub(t, &memoryStore{data: directory{ActorID: testActorID}})
	for _, route := range []struct{ method, path string }{
		{"GET", "/api/me"},
		{"GET", "/api/access"},
		{"GET", "/api/directory-sync"},
		{"GET", "/api/users"},
		{"GET", "/api/users/" + testTargetID},
		{"GET", "/api/users/" + testTargetID + "/accounts"},
		{"GET", "/api/accounts/" + testSiteID + "/matches"},
		{"GET", "/api/accounts/" + testSiteID + "/history"},
		{"POST", "/api/directory-sync"},
		{"POST", "/api/account-decisions"},
		{"POST", "/api/rooftops"},
		{"POST", "/api/dealerships"},
		{"PUT", "/api/access"},
	} {
		path := route.path + "?unknown=x"
		checkResponse(t, perform(app, route.method, path, "", nil), 401, nil)
		checkResponse(t, perform(app, route.method, path, "", session), 400, nil)
	}
}

func TestLoginProfileAndLogout(t *testing.T) {
	user := identity{Subject: "123", Domain: domain, Email: testEmail, Verified: true}
	app := testHub(user)
	first := perform(app, "GET", "/api/auth/google", "", nil)
	flow := findCookie(t, first, flowCookie)
	redirect, err := url.Parse(first.Header().Get("Location"))
	if err != nil || redirect.Query().Get("state") != binding("state", flow.Value) {
		t.Fatal("bad Google redirect")
	}
	path := callbackPath + "?code=ok&state=" + redirect.Query().Get("state")
	done := perform(app, "GET", path, "", flow)
	session := findCookie(t, done, sessionCookie)
	if done.Code != 303 || done.Header().Get("Location") != "/" || session.MaxAge != 0 {
		t.Fatal("callback must redirect home with a session cookie")
	}

	view := perform(app, "GET", "/api/me", "", session)
	var p profile
	if view.Code != 200 || view.Header().Get("Cache-Control") != "no-store" ||
		json.Unmarshal(view.Body.Bytes(), &p) != nil || p.Email != user.Email || p.Actions == nil || len(p.Actions) != 0 {
		t.Fatal("expected a private profile")
	}
	if perform(app, "GET", "/api/me", "", nil).Code != 401 {
		t.Fatal("missing cookie accepted")
	}
	if perform(app, "POST", "/api/logout", "https://other.example.test", session).Code != 403 {
		t.Fatal("foreign origin accepted")
	}
	if perform(app, "POST", "/api/logout", testOrigin, session).Code != 204 ||
		perform(app, "GET", "/api/me", "", session).Code != 401 {
		t.Fatal("logout did not revoke the session")
	}
}

func TestRejectedLogin(t *testing.T) {
	valid := identity{Subject: "1", Email: testEmail, Verified: true, Domain: domain}
	flow := findCookie(t, perform(testHub(valid), "GET", "/api/auth/google", "", nil), flowCookie)
	state := "state=" + binding("state", flow.Value)
	success := state + "&code=ok"
	for _, tc := range []struct {
		name, query string
		user        identity
		reason      string
	}{
		{"state", "state=invalid&code=ok", valid, "expired"},
		{"provider", state + "&code=bad", valid, "signin"},
		{"cancelled", state + "&error=access_denied", valid, "cancelled"},
		{"provider error", success + "&error=server_error", valid, "signin"},
		{"missing code", state, valid, "signin"},
		{"personal account", success, identity{Subject: "1", Email: testEmail, Verified: true}, "workspace"},
		{"different workspace", success, identity{Subject: "1", Email: testEmail, Verified: true, Domain: "other.test"}, "workspace"},
		{"unverified", success, identity{Subject: "1", Email: testEmail, Domain: domain}, "workspace"},
		{"no subject", success, identity{Email: testEmail, Verified: true, Domain: domain}, "workspace"},
		{"no email", success, identity{Subject: "1", Verified: true, Domain: domain}, "workspace"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := perform(testHub(tc.user), "GET", callbackPath+"?"+tc.query, "", flow)
			if got := w.Header().Get("Location"); got != "/?error="+tc.reason {
				t.Fatalf("got redirect %q, want /?error=%s", got, tc.reason)
			}
			for _, cookie := range w.Result().Cookies() {
				if cookie.Name == "__Host-"+sessionCookie {
					t.Fatal("rejected login created a session")
				}
			}
		})
	}
}

func TestWorkspaceBinding(t *testing.T) {
	const stale = "other.test"
	t.Setenv("GOOGLE_WORKSPACE_DOMAIN", stale)
	pool := testPostgres(t)
	execSQL(t, pool, schema)
	db := postgres{pool: pool, bootstrapRootEmail: testEmail}
	signIn := func(hd string) *httptest.ResponseRecorder {
		t.Helper()
		user := identity{Subject: "1", Email: testEmail, Verified: true, Domain: hd}
		app := hub{testOrigin, stubGoogle{user}, db}.routes()
		start := perform(app, "GET", "/api/auth/google", "", nil)
		flow := findCookie(t, start, flowCookie)
		redirect, err := url.Parse(start.Header().Get("Location"))
		if err != nil || redirect.Query().Get("hd") != "egreatlakes.com" {
			t.Fatalf("unexpected Workspace hint in %q", start.Header().Get("Location"))
		}
		return perform(app, "GET", callbackPath+"?code=ok&state="+redirect.Query().Get("state"), "", flow)
	}
	for _, hd := range []string{"", stale} {
		w := signIn(hd)
		if w.Code != http.StatusSeeOther || w.Header().Get("Location") != "/?error=workspace" {
			t.Fatalf("hd %q got %d %q", hd, w.Code, w.Header().Get("Location"))
		}
	}
	var users int
	if err := pool.QueryRow(t.Context(), "SELECT count(*) FROM users").Scan(&users); err != nil || users != 0 {
		t.Fatalf("rejected claims created %d users: %v", users, err)
	}
	session := findCookie(t, signIn(domain), sessionCookie)
	app := hub{origin: testOrigin, store: db}.routes()
	view := perform(app, "GET", "/api/me", "", session)
	var p profile
	if view.Code != 200 || json.Unmarshal(view.Body.Bytes(), &p) != nil || !slices.Contains(p.Actions["global"], actionHubGrantsReplace) || p.Domain != domain || p.ID == "" {
		t.Fatalf("expected Root profile, got %d %s", view.Code, view.Body)
	}
	for _, state := range []string{"suspended", "archived"} {
		execSQL(t, pool, "UPDATE user_accounts SET state = $1", state)
		if w := signIn(domain); w.Header().Get("Location") != "/?error=workspace" {
			t.Fatalf("%s sign-in redirect = %q", state, w.Header().Get("Location"))
		}
		if w := perform(app, "GET", "/api/me", "", session); w.Code != 401 {
			t.Fatalf("%s session got %d", state, w.Code)
		}
	}
	execSQL(t, pool, "UPDATE user_accounts SET state = 'active', verified_domain = $1", stale)
	if w := perform(app, "GET", "/api/me", "", session); w.Code != 401 {
		t.Fatalf("wrong workspace got %d", w.Code)
	}
}

func TestWorkspaceIdentity(t *testing.T) {
	const photo = "https://lh3.googleusercontent.com/photo"
	for _, tc := range []struct {
		name, picture, wantName, wantPicture string
	}{
		{" Taylor ", photo, "Taylor", photo},
		{"  ", "", "test", ""},
		{"Taylor", "http://lh3.googleusercontent.com/photo", "Taylor", ""},
		{"Taylor", "https://user@lh3.googleusercontent.com/photo", "Taylor", ""},
		{"Taylor", "https://othergoogleusercontent.com/photo", "Taylor", ""},
	} {
		claims := identity{
			Subject: "1", Email: testEmail, Verified: true, Domain: strings.ToUpper(domain),
			Name: tc.name, Picture: tc.picture,
		}
		user, ok := claims.forDomain(domain)
		if !ok || user.Domain != domain || user.Name != tc.wantName || user.Picture != tc.wantPicture {
			t.Errorf("unexpected identity for %+v: %+v", claims, user)
		}
	}
}

func TestGoogleRequest(t *testing.T) {
	g := googleLogin{client: oauth2.Config{
		ClientID: "client", Endpoint: oauth2.Endpoint{AuthURL: "https://accounts.google.com/"},
		RedirectURL: testOrigin + callbackPath,
	}}
	secret := oauth2.GenerateVerifier()
	u, err := url.Parse(g.loginURL(secret, domain))
	if err != nil {
		t.Fatal(err)
	}
	q := u.Query()
	if strings.Contains(u.String(), secret) || q.Get("code_challenge_method") != "S256" ||
		q.Get("code_challenge") != oauth2.S256ChallengeFromVerifier(secret) ||
		q.Get("nonce") != binding("nonce", secret) || q.Get("state") != binding("state", secret) ||
		q.Get("prompt") != "select_account" || q.Get("hd") != domain {
		t.Fatal("unexpected Google authorization parameters")
	}
}

func TestOrigin(t *testing.T) {
	for _, value := range []string{testOrigin, testOrigin + ":8443", "http://localhost:8080", "http://127.0.0.1:443"} {
		if err := validateOrigin(value); err != nil {
			t.Errorf("rejected %s: %v", value, err)
		}
	}
	for _, value := range []string{"https://hub.example.test/", "http://hub.example.test", "https://example.test?x", "https://user@example.test", ""} {
		if validateOrigin(value) == nil {
			t.Errorf("accepted invalid origin %s", value)
		}
	}
}

func TestOriginDefaultPort(t *testing.T) {
	for value, corrected := range map[string]string{
		testOrigin + ":443":   testOrigin,
		testOrigin + ":0443":  testOrigin,
		"https://[::1]:443":   "https://[::1]",
		"http://localhost:80": "http://localhost",
		"http://127.0.0.1:80": "http://127.0.0.1",
	} {
		err := validateOrigin(value)
		if err == nil || !strings.HasSuffix(err.Error(), "APP_ORIGIN="+corrected) {
			t.Errorf("expected correction for %s to %s, got %v", value, corrected, err)
		}
		if err := validateOrigin(corrected); err != nil {
			t.Errorf("rejected correction %s: %v", corrected, err)
		}
	}
}
