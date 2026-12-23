package main

import (
	"context"
	"errors"
	"maps"

	"github.com/jackc/pgx/v5"
)

type accountDomain struct {
	Provider string `json:"provider"`
	Name     string `json:"name"`
}

const maxDirectoryDomains = 2000
const directoryPinned = `(google_customer_id = $1 AND entra_tenant_id::text = $2) IS TRUE`

type directory struct {
	ActorID     userID          `json:"actorId"`
	Roles       []roleOption    `json:"roles"`
	Rooftops    []rooftop       `json:"rooftops"`
	Dealerships []dealership    `json:"dealerships"`
	Placements  []placement     `json:"placements"`
	Domains     []accountDomain `json:"domains"`
}

func (db postgres) directory(ctx context.Context, token string) (directory, error) {
	return adminRead(ctx, db, token, []action{actionHubAccessView}, func(tx pgx.Tx, actor userID) (directory, error) {
		d := directory{ActorID: actor}
		err := tx.QueryRow(ctx, `
			SELECT ARRAY(SELECT ROW(code, label, department, array_agg(kind ORDER BY display_order),
			                 ARRAY(SELECT action FROM hub_role_actions WHERE role = code ORDER BY action))
			             FROM hub_roles JOIN hub_role_scopes ON role = code JOIN hub_scope_kinds USING (kind)
			             GROUP BY code ORDER BY department, label, code),
			       ARRAY(SELECT ROW(id, name) FROM hub_rooftops ORDER BY name),
			       ARRAY(SELECT ROW(d.id, d.rooftop_id, d.name)
			             FROM hub_dealerships d JOIN hub_rooftops r ON r.id = d.rooftop_id
			             ORDER BY r.name, d.name),
			       ARRAY(SELECT ROW(dealership_id, revision, COALESCE(google_path,''), COALESCE(entra_office,''))
			             FROM store_placements ORDER BY dealership_id),
			       CASE WHEN $3 AND `+directoryPinned+` THEN ARRAY(
			           WITH domains AS MATERIALIZED (SELECT provider, name FROM account_domains)
			           SELECT ROW(provider, name) FROM domains
			           WHERE octet_length(name) <= $4 AND name COLLATE "C" ~ $5
			           ORDER BY provider, name LIMIT $6) END
			FROM directory_state WHERE id = 1`, db.sources.googleCustomerID, db.sources.entraTenantID,
			db.syncMode == syncEnabled && db.sources.configured(), maxDomainBytes, domainName.String(), maxDirectoryDomains).
			Scan(&d.Roles, &d.Rooftops, &d.Dealerships, &d.Placements, &d.Domains)
		return d, err
	})
}

func (db postgres) addRooftop(ctx context.Context, actor writeActor, name string) (rooftop, error) {
	return adminWrite(ctx, db, actor, []action{actionHubRooftopsCreate}, func(tx pgx.Tx) (rooftop, error) {
		var site rooftop
		err := tx.QueryRow(ctx, `
			INSERT INTO hub_rooftops (name) VALUES ($1)
			ON CONFLICT (lower(name)) DO UPDATE SET name = hub_rooftops.name
			RETURNING id, name`, name).Scan(&site.ID, &site.Name)
		return site, err
	})
}

func (db postgres) addDealership(ctx context.Context, actor writeActor, rooftopID, name string) (dealership, error) {
	return adminWrite(ctx, db, actor, []action{actionHubDealershipsCreate}, func(tx pgx.Tx) (dealership, error) {
		var dealer dealership
		err := tx.QueryRow(ctx, `
			INSERT INTO hub_dealerships (rooftop_id, name) VALUES ($1, $2)
			ON CONFLICT (rooftop_id, lower(name)) DO UPDATE SET name = hub_dealerships.name
			RETURNING id, rooftop_id, name`, rooftopID, name).Scan(&dealer.ID, &dealer.RooftopID, &dealer.Name)
		return dealer, err
	})
}

func (db postgres) replaceGrants(ctx context.Context, actor writeActor, target userVersion, after []grant) (user, error) {
	required := []action{actionHubGrantsReplace}
	return adminWrite(ctx, db, actor, required, func(tx pgx.Tx) (user, error) {
		var current user
		var invalid bool
		err := tx.QueryRow(ctx, `
			SELECT `+userRecord+`,
			   EXISTS (
			       SELECT role, scope->>'kind' FROM jsonb_to_recordset($2) AS g(role text, scope jsonb)
			       EXCEPT SELECT role, kind FROM hub_role_scopes
			   )
			FROM users e WHERE e.id = $1 AND e.retired_at IS NULL FOR UPDATE OF e`,
			target.UserID, after).Scan(&current, &invalid)
		if errors.Is(err, pgx.ErrNoRows) {
			return user{}, errNotFound
		}
		if err != nil {
			return user{}, err
		}
		if err := actor.authorize(ctx, tx, required); err != nil {
			return user{}, err
		}
		if target.AccountRevision != current.AccountRevision {
			return user{}, errStaleAccounts
		}
		if invalid {
			return user{}, errInvalidRequest
		}
		before, next := grantSet(current.Grants), grantSet(after)
		if maps.Equal(before, next) {
			return current, nil
		}
		if target.Revision != current.Revision {
			return user{}, errStaleGrants
		}
		root := grant{"root", scope{Kind: scopeGlobal}}
		if before[root] && !next[root] {
			var lastRoot bool
			err := tx.QueryRow(ctx, `
				SELECT NOT EXISTS (SELECT FROM hub_grants WHERE role = 'root' AND user_id <> $2)
				    OR bool_and(id = $2) IS TRUE
				FROM (`+usableRoots+`) roots`,
				domain, target.UserID).Scan(&lastRoot)
			if err != nil {
				return user{}, err
			}
			if lastRoot {
				return user{}, errLastRoot
			}
		}
		if _, err := tx.Exec(ctx, "DELETE FROM hub_active_grants WHERE user_id = $1", target.UserID); err != nil {
			return user{}, err
		}
		_, err = tx.Exec(ctx, `
			INSERT INTO hub_grants (user_id, role, scope_kind, rooftop_id, dealership_id)
			SELECT $1, role, scope->>'kind',
			       CASE WHEN scope->>'kind' = 'rooftop' THEN (scope->>'id')::uuid END,
			       CASE WHEN scope->>'kind' = 'dealership' THEN (scope->>'id')::uuid END
			FROM jsonb_to_recordset($2) AS g(role text, scope jsonb)`, target.UserID, after)
		if err != nil {
			return user{}, err
		}
		var updated user
		err = tx.QueryRow(ctx, `
			UPDATE users e SET grant_revision = grant_revision + 1 WHERE id = $1
			RETURNING `+userRecord, target.UserID).Scan(&updated)
		return updated, err
	})
}
