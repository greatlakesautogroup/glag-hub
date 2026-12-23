package main

import (
	"context"
	"errors"

	"github.com/jackc/pgx/v5"
)

func (db postgres) writable(ctx context.Context, tx pgx.Tx) error {
	if db.syncMode != syncEnabled || !db.sources.configured() {
		return errSyncUnavailable
	}
	var pinned, busy bool
	err := tx.QueryRow(ctx, `
		SELECT `+directoryPinned+`,
			EXISTS(SELECT FROM directory_runs WHERE finished_at IS NULL)
		FROM directory_state WHERE id=1 FOR UPDATE`, db.sources.googleCustomerID, db.sources.entraTenantID).Scan(&pinned, &busy)
	if err != nil {
		return err
	}
	if !pinned {
		return errSyncUnavailable
	}
	if busy {
		return errSyncBusy
	}
	return nil
}

func providerWrite(ctx context.Context, db postgres, actor writeActor, permission action, apply func(context.Context, pgx.Tx) (userID, error)) (decisionResult, error) {
	write, cancel := context.WithTimeout(context.WithoutCancel(ctx), writeTimeout)
	defer cancel()
	actions := []action{actionHubAccessView, permission}
	return adminWrite(write, db, actor, actions, func(tx pgx.Tx) (decisionResult, error) {
		if err := db.writable(write, tx); err != nil {
			return decisionResult{}, err
		}
		if err := ctx.Err(); err != nil {
			return decisionResult{}, err
		}
		if err := actor.authorize(write, tx, actions); err != nil {
			return decisionResult{}, err
		}
		id, err := apply(write, tx)
		return decisionResult{ActorID: actor.expectedID, UserID: id}, err
	})
}

func (db postgres) createAccount(ctx context.Context, actor writeActor, a newAccount) (decisionResult, error) {
	permission := actionHubGoogleCreate
	if a.provider == "entra" {
		permission = actionHubEntraCreate
	}
	return providerWrite(ctx, db, actor, permission, func(ctx context.Context, tx pgx.Tx) (userID, error) {
		location, err := a.store.destination(ctx, tx, a.provider)
		if err != nil {
			return "", err
		}
		address := a.username + "@" + a.domain
		var known, exists bool
		err = tx.QueryRow(ctx, `
			SELECT EXISTS(SELECT FROM account_domains WHERE provider=$2 AND name=$3),
			       EXISTS(SELECT FROM user_accounts a JOIN account_keys k ON k.account_id=a.id
			              WHERE k.value='address:'||lower($1) AND a.provider=$2 AND a.missing_since IS NULL)`,
			address, a.provider, a.domain).Scan(&known, &exists)
		if err != nil {
			return "", err
		}
		if !known {
			return "", errDomainChanged
		}
		if exists {
			return "", errDuplicateAccount
		}
		client, err := db.sources.connect(ctx, permission)
		if err != nil {
			return "", err
		}
		id, err := client.create(ctx, a, location)
		if err != nil {
			return "", err
		}
		name := a.givenName + " " + a.familyName
		if _, err := tx.Exec(ctx, accountEvidence, id, address, name, a.provider); err != nil {
			return "", errUnconfirmed
		}
		var owner userID
		err = tx.QueryRow(ctx, `
			WITH owner AS (
				INSERT INTO users (name,account_revision) VALUES ($1,1) RETURNING id,name
			), added AS (
				INSERT INTO user_accounts (user_id,provider,external_id,display_name,email,upn,user_type,state,last_seen_at)
				SELECT id,$2,$3,name,CASE WHEN $2='google' THEN $4::text END,CASE WHEN $2='entra' THEN $4::text END,
					CASE WHEN $2='entra' THEN 'Member' END,'active',clock_timestamp()
				FROM owner RETURNING id,user_id
			), placed AS (
				INSERT INTO account_locations (account_id,location) SELECT id,$5 FROM added
			), recorded AS (
				INSERT INTO provider_events (actor_id,account_id,kind) SELECT $6,id,'created' FROM added
			)
			SELECT user_id FROM added`, name, a.provider, id, address, location, actor.expectedID).Scan(&owner)
		if err != nil {
			return "", errUnconfirmed
		}
		return owner, nil
	})
}

type providerOperation struct {
	provider   string
	permission action
	event      string
}

func (c accountChange) operation() (providerOperation, error) {
	switch c.kind {
	case "archive":
		return providerOperation{"google", actionHubGoogleArchive, "archived"}, nil
	case "unarchive":
		return providerOperation{"google", actionHubGoogleUnarchive, "unarchived"}, nil
	case "move":
		return providerOperation{"google", actionHubGoogleMove, "moved"}, nil
	case "delete":
		return providerOperation{"entra", actionHubEntraDelete, "deleted"}, nil
	default:
		return providerOperation{}, errInvalidRequest
	}
}

func (db postgres) changeAccount(ctx context.Context, actor writeActor, c accountChange) (decisionResult, error) {
	op, err := c.operation()
	if err != nil {
		return decisionResult{}, err
	}
	return providerWrite(ctx, db, actor, op.permission, func(ctx context.Context, tx pgx.Tx) (userID, error) {
		var current observedAccount
		err := tx.QueryRow(ctx, `
			SELECT a.external_id, COALESCE(a.upn,a.email), a.state, COALESCE(l.location,'')
			FROM user_accounts a JOIN users u ON u.id=a.user_id
			LEFT JOIN account_locations l ON l.account_id=a.id
			WHERE a.id=$1 AND a.provider=$2 AND a.missing_since IS NULL AND a.last_seen_at IS NOT NULL
			  AND u.id=$3 AND u.grant_revision=$4 AND u.account_revision=$5 AND u.retired_at IS NULL
			FOR UPDATE OF u,a`, c.AccountID, op.provider, c.UserID, c.Revision, c.AccountRevision).Scan(&current.id, &current.address, &current.state, &current.location)
		if errors.Is(err, pgx.ErrNoRows) {
			return "", errStaleAccounts
		}
		if err != nil {
			return "", err
		}
		if c.kind == "delete" && current.address != c.confirmedUPN {
			return "", errStaleAccounts
		}
		state := current.state
		if (state == "archived") != (c.kind == "unarchive") || state == "unobserved" {
			return "", errStaleAccounts
		}
		if c.kind == "archive" {
			if c.UserID == actor.expectedID {
				return "", errProtectedAccount
			}
			var protected bool
			err = tx.QueryRow(ctx, `SELECT bool_and(id=$2) IS TRUE FROM (`+usableRoots+`) roots`, domain, c.UserID).Scan(&protected)
			if err != nil {
				return "", err
			}
			if protected {
				return "", errLastRoot
			}
		}
		var location string
		if c.kind == "move" {
			location, err = c.store.destination(ctx, tx, op.provider)
			if err != nil {
				return "", err
			}
		}
		client, err := db.sources.connect(ctx, op.permission)
		if err != nil {
			return "", err
		}
		if op.provider == "entra" {
			err = client.deleteEntra(ctx, current)
		} else {
			state, err = client.updateGoogle(ctx, current, c.kind, location)
		}
		if err != nil {
			return "", err
		}
		_, err = tx.Exec(ctx, `
			WITH updated AS (
				UPDATE user_accounts SET state=$2,
					missing_since=CASE WHEN $3='deleted' THEN clock_timestamp() END,
					last_seen_at=CASE WHEN $3='deleted' THEN last_seen_at ELSE clock_timestamp() END
				WHERE id=$1 RETURNING user_id
			), affected AS (
				SELECT user_id FROM updated
				UNION ALL
				SELECT a.user_id FROM account_keys k
				JOIN account_keys peer ON peer.value=k.value AND peer.account_id<>k.account_id
				JOIN user_accounts a ON a.id=peer.account_id
				WHERE $3='deleted' AND k.account_id=$1 AND 'exact'=ANY(k.origins) AND 'exact'=ANY(peer.origins)
			), revised AS (
				UPDATE users SET account_revision=account_revision+1 WHERE id IN (SELECT user_id FROM affected)
			), revoked AS (
				DELETE FROM hub_sessions WHERE account_id=$1 AND $2 IN ('archived','suspended')
			), placed AS (
				INSERT INTO account_locations (account_id,location) SELECT $1,$4 WHERE $3='moved'
				ON CONFLICT (account_id) DO UPDATE SET location=excluded.location
			)
			INSERT INTO provider_events (actor_id,account_id,kind) VALUES ($5,$1,$3)`,
			c.AccountID, state, op.event, location, actor.expectedID)
		if err != nil {
			return "", errUnconfirmed
		}
		return c.UserID, nil
	})
}
