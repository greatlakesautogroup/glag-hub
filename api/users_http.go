package main

import (
	"context"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"
)

const (
	maxPage        = 1_000_000
	maxSearchRunes = 200
)

func pageQuery(r *http.Request, filters ...string) (url.Values, int, error) {
	values, err := url.ParseQuery(r.URL.RawQuery)
	if err != nil {
		return nil, 0, errInvalidRequest
	}
	for name, entries := range values {
		if (name != "page" && !slices.Contains(filters, name)) || len(entries) != 1 ||
			!utf8.ValidString(entries[0]) || strings.ContainsRune(entries[0], 0) {
			return nil, 0, errInvalidRequest
		}
	}
	if !values.Has("page") {
		return values, 1, nil
	}
	n, err := strconv.ParseUint(values.Get("page"), 10, 32)
	if err != nil || n < 1 || n > maxPage {
		return nil, 0, errInvalidRequest
	}
	return values, int(n), nil
}

func getPage[ID userID | accountID, T any](h hub, load func(hubStore, context.Context, string, ID, int) (page[T], error)) http.HandlerFunc {
	return h.withToken(func(w http.ResponseWriter, r *http.Request, token string) {
		id := canonicalUUID(r.PathValue("id"))
		_, n, err := pageQuery(r)
		if id == "" || err != nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		result, err := load(h.store, r.Context(), token, ID(id), n)
		respond(w, http.StatusOK, result, err)
	})
}

func (h hub) users(w http.ResponseWriter, r *http.Request, token string) {
	values, n, err := pageQuery(r, "q", "role", "provider", "review", "store", "state", "size")
	q := strings.TrimSpace(values.Get("q"))
	state, store := values.Get("state"), canonicalUUID(values.Get("store"))
	size, _ := strconv.Atoi(values.Get("size"))
	provider, role := values.Get("provider"), values.Get("role")
	if err != nil || utf8.RuneCountInString(q) > maxSearchRunes || strings.ContainsAny(q, "\r\n") ||
		values.Has("store") && store == "" ||
		values.Has("state") && !slices.Contains([]string{"active", "disabled", "suspended", "archived", "unobserved", "missing"}, state) ||
		values.Has("size") && !slices.Contains([]int{pageSize, 25, 50, 100}, size) ||
		values.Has("review") && values.Get("review") != "true" ||
		values.Has("provider") && !slices.Contains([]string{"google", "entra", "both"}, provider) ||
		values.Has("role") && role != "none" && !strings.HasPrefix(role, "role:") {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	result, err := h.store.users(r.Context(), token, userFilters{
		Query: q, Role: role, Provider: provider, State: state, Store: store, Review: values.Has("review"), Page: n, Size: size,
	})
	respond(w, http.StatusOK, result, err)
}

func (h hub) userDetail(w http.ResponseWriter, r *http.Request, token string) {
	id := canonicalUUID(r.PathValue("id"))
	if r.URL.RawQuery != "" || id == "" {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	result, err := h.store.userDetail(r.Context(), token, userID(id))
	respond(w, http.StatusOK, result, err)
}
