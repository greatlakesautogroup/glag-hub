package main

import (
	"context"
	"encoding/json"
	"strings"
	"unicode/utf8"
)

func locationName(raw json.RawMessage) string {
	name := strings.TrimSpace(readString(raw))
	if utf8.RuneCountInString(name) > 100 || strings.ContainsRune(name, 0) {
		return ""
	}
	return name
}

func (h hub) addRooftop(ctx context.Context, actor writeActor, fields jsonFields) (any, error) {
	name := locationName(fields["name"])
	if len(fields) != 2 || name == "" {
		return nil, errInvalidRequest
	}
	return h.store.addRooftop(ctx, actor, name)
}

func (h hub) addDealership(ctx context.Context, actor writeActor, fields jsonFields) (any, error) {
	name := locationName(fields["name"])
	parent := readID(fields["rooftopId"])
	if len(fields) != 3 || name == "" || parent == "" {
		return nil, errInvalidRequest
	}
	return h.store.addDealership(ctx, actor, parent, name)
}

func (h hub) replaceGrants(ctx context.Context, actor writeActor, fields jsonFields) (any, error) {
	target, ok := readVersion(fields)
	if len(fields) != 5 || !ok {
		return nil, errInvalidRequest
	}
	after := readGrants(fields["after"])
	if after == nil || len(grantSet(after)) != len(after) {
		return nil, errInvalidRequest
	}
	return h.store.replaceGrants(ctx, actor, target, after)
}

func readGrants(raw json.RawMessage) []grant {
	var rows []json.RawMessage
	if json.Unmarshal(raw, &rows) != nil || rows == nil {
		return nil
	}
	grants := make([]grant, 0, len(rows))
	for _, row := range rows {
		fields := jsonObject(row)
		code := readString(fields["role"])
		target := readScope(fields["scope"])
		if len(fields) != 2 || code == "" || strings.ContainsRune(code, 0) || target.Kind == "" {
			return nil
		}
		grants = append(grants, grant{roleCode(code), target})
	}
	return grants
}

func readScope(raw json.RawMessage) scope {
	fields := jsonObject(raw)
	kind := scopeKind(readString(fields["kind"]))
	if len(fields) == 1 && kind.acceptsID(false) {
		return scope{Kind: kind}
	}
	if id := readID(fields["id"]); len(fields) == 2 && id != "" && kind.acceptsID(true) {
		return scope{kind, id}
	}
	return scope{}
}
