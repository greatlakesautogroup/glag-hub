package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net/http"
	"regexp"
	"strings"
	"unicode/utf8"
)

var uuidPattern = regexp.MustCompile(`(?i)^[0-9a-f]{8}(-[0-9a-f]{4}){3}-[0-9a-f]{12}$`)

type jsonFields = map[string]json.RawMessage

func (h hub) write(status int, save func(context.Context, writeActor, jsonFields) (any, error)) http.HandlerFunc {
	return h.withToken(func(w http.ResponseWriter, r *http.Request, token string) {
		if r.URL.RawQuery != "" {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		if len(r.Header.Values("Origin")) != 1 || r.Header.Get("Origin") != h.origin {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		media, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
		if err != nil || media != "application/json" || len(r.Header.Values("Content-Type")) != 1 {
			w.WriteHeader(http.StatusUnsupportedMediaType)
			return
		}
		body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxBodyBytes))
		if _, exceeded := errors.AsType[*http.MaxBytesError](err); exceeded {
			w.WriteHeader(http.StatusRequestEntityTooLarge)
			return
		}
		if err != nil || !utf8.Valid(body) {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		fields := jsonObject(body)
		actorID := userID(readID(fields["expectedActorId"]))
		if actorID == "" {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		result, err := save(r.Context(), writeActor{token, actorID}, fields)
		respond(w, status, result, err)
	})
}

func jsonObject(data []byte) jsonFields {
	dec := json.NewDecoder(bytes.NewReader(data))
	if start, _ := dec.Token(); start != json.Delim('{') {
		return nil
	}
	fields := make(jsonFields)
	for dec.More() {
		key, err := dec.Token()
		name, ok := key.(string)
		if err != nil || !ok || fields[name] != nil {
			return nil
		}
		var raw json.RawMessage
		if dec.Decode(&raw) != nil || string(raw) == "null" {
			return nil
		}
		fields[name] = raw
	}
	if end, _ := dec.Token(); end != json.Delim('}') {
		return nil
	}
	if _, err := dec.Token(); err != io.EOF {
		return nil
	}
	return fields
}

func readString(raw json.RawMessage) string {
	var value string
	if json.Unmarshal(raw, &value) != nil {
		return ""
	}
	return value
}

func readID(raw json.RawMessage) string {
	return canonicalUUID(readString(raw))
}

func canonicalUUID(id string) string {
	if !uuidPattern.MatchString(id) {
		return ""
	}
	return strings.ToLower(id)
}

func readRevision(raw json.RawMessage) (int, bool) {
	var value int32
	err := json.Unmarshal(raw, &value)
	return int(value), err == nil && value >= 0
}

func readVersion(fields jsonFields) (userVersion, bool) {
	id := userID(readID(fields["userId"]))
	grants, validGrants := readRevision(fields["revision"])
	accounts, validAccounts := readRevision(fields["accountRevision"])
	return userVersion{id, grants, accounts}, id != "" && validGrants && validAccounts
}
