package main

import (
	"context"
	_ "embed"
	"errors"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

//go:embed schema.sql
var schema string

type userID string
type accountID string

var (
	errWorkspace      = errors.New("workspace")
	errInvalidRequest = errors.New("invalid request")
	errForbidden      = errors.New("forbidden")
	errNotFound       = errors.New("not found")
)

type conflict string

func (c conflict) Error() string { return string(c) }

const (
	errStaleGrants     conflict = "stale_grants"
	errStaleAccounts   conflict = "stale_accounts"
	errLastRoot        conflict = "last_root"
	errInvalidLink     conflict = "invalid_link"
	errSourceGrants    conflict = "source_grants"
	errSyncBusy        conflict = "sync_busy"
	errSyncUnavailable conflict = "sync_unavailable"
)

type writeActor struct {
	token      string
	expectedID userID
}

type hubStore interface {
	start(ctx context.Context, user identity, token, previous string) error
	current(ctx context.Context, token string) (profile, error)
	end(ctx context.Context, token string) error
	directory(ctx context.Context, token string) (directory, error)
	syncStatus(ctx context.Context, token string) (syncStatus, error)
	enqueueSync(ctx context.Context, actor writeActor) (syncAccepted, error)
	addRooftop(ctx context.Context, actor writeActor, name string) (rooftop, error)
	addDealership(ctx context.Context, actor writeActor, rooftopID, name string) (dealership, error)
	placementOptions(context.Context, string) (placementOptions, error)
	setPlacement(context.Context, writeActor, placement) (placement, error)
	createAccount(context.Context, writeActor, newAccount) (decisionResult, error)
	changeAccount(context.Context, writeActor, accountChange) (decisionResult, error)
	users(ctx context.Context, token string, filters userFilters) (page[user], error)
	userDetail(ctx context.Context, token string, id userID) (userDetail, error)
	accounts(ctx context.Context, token string, id userID, number int) (page[account], error)
	matches(ctx context.Context, token string, id accountID, number int) (page[candidate], error)
	history(ctx context.Context, token string, id accountID, number int) (page[accountEvent], error)
	decide(ctx context.Context, actor writeActor, decision accountDecision) (decisionResult, error)
	replaceGrants(ctx context.Context, actor writeActor, target userVersion, after []grant) (user, error)
}

type postgres struct {
	pool               *pgxpool.Pool
	bootstrapRootEmail string
	syncMode           directoryMode
	sources            directorySources
}

func lockGrants(ctx context.Context, tx pgx.Tx) error {
	_, err := tx.Exec(ctx, "LOCK TABLE hub_grants IN SHARE ROW EXCLUSIVE MODE")
	return err
}

func (db postgres) withGrantLock(ctx context.Context, apply func(pgx.Tx) error) error {
	return pgx.BeginTxFunc(ctx, db.pool, pgx.TxOptions{IsoLevel: pgx.ReadCommitted}, func(tx pgx.Tx) error {
		if err := lockGrants(ctx, tx); err != nil {
			return err
		}
		return apply(tx)
	})
}

var authorizedSession = `
	SELECT actor.id, NOT EXISTS (
		SELECT unnest($3::text[])
		EXCEPT SELECT action FROM hub_granted_actions
		WHERE user_id = actor.id AND kind = 'global'
	) AS allowed FROM (` + activeSession + `) actor`

func authorizedActor(ctx context.Context, tx pgx.Tx, token string, required []action) (userID, error) {
	var actor userID
	var allowed bool
	err := tx.QueryRow(ctx, authorizedSession, digest(token), domain, required).Scan(&actor, &allowed)
	if err != nil {
		return "", err
	}
	if len(required) == 0 || !allowed {
		return "", errForbidden
	}
	return actor, nil
}

func (a writeActor) authorize(ctx context.Context, tx pgx.Tx, required []action) error {
	id, err := authorizedActor(ctx, tx, a.token, required)
	if err != nil {
		return err
	}
	if id != a.expectedID {
		return errForbidden
	}
	return nil
}

func adminRead[T any](ctx context.Context, db postgres, token string, required []action, read func(pgx.Tx, userID) (T, error)) (T, error) {
	var result T
	opts := pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly}
	err := pgx.BeginTxFunc(ctx, db.pool, opts, func(tx pgx.Tx) error {
		actor, err := authorizedActor(ctx, tx, token, required)
		if err != nil {
			return err
		}
		result, err = read(tx, actor)
		if errors.Is(err, pgx.ErrNoRows) {
			return errNotFound
		}
		return err
	})
	return result, err
}

func adminWrite[T any](ctx context.Context, db postgres, actor writeActor, required []action, apply func(pgx.Tx) (T, error)) (T, error) {
	var result T
	err := db.withGrantLock(ctx, func(tx pgx.Tx) error {
		if err := actor.authorize(ctx, tx, required); err != nil {
			return err
		}
		var err error
		result, err = apply(tx)
		if pgErr, ok := errors.AsType[*pgconn.PgError](err); ok && pgErr.Code == "23503" &&
			(pgErr.TableName == "hub_grants" || pgErr.TableName == "hub_dealerships") {
			return errNotFound
		}
		if err != nil {
			return err
		}
		_, err = encodedResponse(result)
		return err
	})
	if err != nil {
		var zero T
		return zero, err
	}
	return result, nil
}
