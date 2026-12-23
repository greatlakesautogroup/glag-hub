package main

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"golang.org/x/oauth2"
)

const (
	sessionTTL       = 8 * time.Hour
	sessionCookie    = "glag_session"
	flowCookie       = "glag_login"
	maxBodyBytes     = 64 << 10
	maxQueryBytes    = 4 << 10
	maxResponseBytes = 1 << 20
)

type hub struct {
	origin string
	login  loginProvider
	store  hubStore
}

func (h hub) routes() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	})
	mux.HandleFunc("GET /api/auth/google", h.signIn)
	mux.HandleFunc("GET "+callbackPath, h.callback)
	mux.HandleFunc("GET /api/me", get(h, hubStore.current))
	mux.HandleFunc("GET /api/access", get(h, hubStore.directory))
	mux.HandleFunc("GET /api/users", h.withToken(h.users))
	mux.HandleFunc("GET /api/users/{id}", h.withToken(h.userDetail))
	mux.HandleFunc("GET /api/users/{id}/accounts", getPage(h, hubStore.accounts))
	mux.HandleFunc("GET /api/accounts/{id}/matches", getPage(h, hubStore.matches))
	mux.HandleFunc("GET /api/accounts/{id}/history", getPage(h, hubStore.history))
	mux.HandleFunc("POST /api/account-decisions", h.write(http.StatusOK, h.decide))
	mux.HandleFunc("POST /api/rooftops", h.write(http.StatusOK, h.addRooftop))
	mux.HandleFunc("POST /api/dealerships", h.write(http.StatusOK, h.addDealership))
	mux.HandleFunc("GET /api/placements", get(h, hubStore.placementOptions))
	mux.HandleFunc("POST /api/placements", h.write(http.StatusOK, h.setPlacement))
	mux.HandleFunc("POST /api/accounts", h.write(http.StatusCreated, h.createAccount))
	mux.HandleFunc("POST /api/account-changes", h.write(http.StatusOK, h.changeAccount))
	mux.HandleFunc("PUT /api/access", h.write(http.StatusOK, h.replaceGrants))
	mux.HandleFunc("GET /api/directory-sync", get(h, hubStore.syncStatus))
	mux.HandleFunc("POST /api/directory-sync", h.write(http.StatusAccepted, h.enqueueSync))
	mux.HandleFunc("POST /api/logout", h.signOut)

	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		if len(r.URL.RawQuery) > maxQueryBytes {
			w.WriteHeader(http.StatusRequestURITooLong)
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
		defer cancel()
		mux.ServeHTTP(w, r.WithContext(ctx))
	})
}

func (h hub) cookie(name, value string, age int) *http.Cookie {
	secure := strings.HasPrefix(h.origin, "https://")
	if secure {
		name = "__Host-" + name
	}
	return &http.Cookie{
		Name: name, Value: value, Path: "/", MaxAge: age,
		SameSite: http.SameSiteLaxMode, Secure: secure, HttpOnly: true,
	}
}

func (h hub) read(r *http.Request, name string) string {
	c, err := r.Cookie(h.cookie(name, "", 0).Name)
	if err != nil {
		return ""
	}
	return c.Value
}

func (h hub) signIn(w http.ResponseWriter, r *http.Request) {
	verifier := oauth2.GenerateVerifier()
	http.SetCookie(w, h.cookie(flowCookie, verifier, 600))
	http.Redirect(w, r, h.login.loginURL(verifier, domain), http.StatusSeeOther)
}

func (h hub) callback(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	verifier := h.read(r, flowCookie)
	http.SetCookie(w, h.cookie(flowCookie, "", -1))
	fail := func(reason string) {
		http.Redirect(w, r, "/?error="+reason, http.StatusSeeOther)
	}
	if verifier == "" || subtle.ConstantTimeCompare([]byte(q.Get("state")), []byte(binding("state", verifier))) != 1 {
		fail("expired")
		return
	}
	code, providerError := q.Get("code"), q.Get("error")
	if providerError == "access_denied" {
		fail("cancelled")
		return
	}
	if providerError != "" || code == "" {
		fail("signin")
		return
	}
	claims, err := h.login.exchange(r.Context(), code, verifier)
	if err != nil {
		fail("signin")
		return
	}
	user, ok := claims.forDomain(domain)
	if !ok {
		fail("workspace")
		return
	}
	token := oauth2.GenerateVerifier()
	err = h.store.start(r.Context(), user, token, h.read(r, sessionCookie))
	if errors.Is(err, errWorkspace) {
		fail("workspace")
		return
	}
	if err != nil {
		fail("unavailable")
		return
	}
	http.SetCookie(w, h.cookie(sessionCookie, token, 0))
	http.Redirect(w, r, "/", http.StatusSeeOther)
}

func (h hub) withToken(next func(http.ResponseWriter, *http.Request, string)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		token := h.read(r, sessionCookie)
		if token == "" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		next(w, r, token)
	}
}

func get[T any](h hub, load func(hubStore, context.Context, string) (T, error)) http.HandlerFunc {
	return h.withToken(func(w http.ResponseWriter, r *http.Request, token string) {
		if r.URL.RawQuery != "" {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		result, err := load(h.store, r.Context(), token)
		respond(w, http.StatusOK, result, err)
	})
}

func encodedResponse(value any) ([]byte, error) {
	data, err := json.Marshal(value)
	if len(data) > maxResponseBytes {
		return nil, errors.New("response too large")
	}
	return data, err
}

func sendJSON(w http.ResponseWriter, status int, value any) {
	data, err := encodedResponse(value)
	if err != nil {
		w.WriteHeader(http.StatusServiceUnavailable)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	w.Write(data)
}

func respond(w http.ResponseWriter, status int, result any, err error) {
	switch {
	case err == nil:
		sendJSON(w, status, result)
	case errors.Is(err, errInvalidRequest):
		w.WriteHeader(http.StatusBadRequest)
	case errors.Is(err, pgx.ErrNoRows):
		w.WriteHeader(http.StatusUnauthorized)
	case errors.Is(err, errForbidden):
		w.WriteHeader(http.StatusForbidden)
	case errors.Is(err, errNotFound):
		w.WriteHeader(http.StatusNotFound)
	default:
		if code, ok := errors.AsType[conflict](err); ok {
			sendJSON(w, http.StatusConflict, map[string]conflict{"error": code})
			return
		}
		w.WriteHeader(http.StatusServiceUnavailable)
	}
}

func (h hub) signOut(w http.ResponseWriter, r *http.Request) {
	if r.Header.Get("Origin") != h.origin {
		w.WriteHeader(http.StatusForbidden)
		return
	}
	if token := h.read(r, sessionCookie); token != "" {
		if err := h.store.end(r.Context(), token); err != nil {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
	}
	http.SetCookie(w, h.cookie(sessionCookie, "", -1))
	http.SetCookie(w, h.cookie(flowCookie, "", -1))
	w.WriteHeader(http.StatusNoContent)
}
