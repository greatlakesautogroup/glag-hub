package main

import "context"

func (h hub) enqueueSync(ctx context.Context, actor writeActor, fields jsonFields) (any, error) {
	if len(fields) != 1 {
		return nil, errInvalidRequest
	}
	return h.store.enqueueSync(ctx, actor)
}
