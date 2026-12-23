package main

import (
	"context"
	"encoding/json"
)

func readSelection(id, snapshot json.RawMessage) (selection, bool) {
	fields := jsonObject(snapshot)
	account := accountID(readID(id))
	version, ok := readVersion(fields)
	return selection{account, version}, len(fields) == 3 && account != "" && ok
}

func (h hub) decide(ctx context.Context, actor writeActor, fields jsonFields) (any, error) {
	source, ok := readSelection(fields["accountId"], fields["source"])
	if !ok {
		return nil, errInvalidRequest
	}
	kind := readString(fields["kind"])
	if kind == "split" && len(fields) == 4 {
		return h.store.decide(ctx, actor, splitDecision{source})
	}
	target, ok := readSelection(fields["otherAccountId"], fields["target"])
	if !ok || len(fields) != 6 {
		return nil, errInvalidRequest
	}
	switch kind {
	case "separate":
		return h.store.decide(ctx, actor, separateDecision{source, target})
	case "link":
		return h.store.decide(ctx, actor, linkDecision{source, target})
	default:
		return nil, errInvalidRequest
	}
}
