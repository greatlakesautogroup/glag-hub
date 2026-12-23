package main

import (
	"cmp"
	"context"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

const pageSize = 10

type userVersion struct {
	UserID          userID `json:"userId"`
	Revision        int    `json:"revision"`
	AccountRevision int    `json:"accountRevision"`
}

type stateCount struct {
	State string `json:"state"`
	Count int    `json:"count"`
}

type user struct {
	ID              userID       `json:"id"`
	Name            string       `json:"name"`
	Email           *string      `json:"email"`
	Revision        int          `json:"revision"`
	AccountRevision int          `json:"accountRevision"`
	Grants          []grant      `json:"grants"`
	GoogleCount     int          `json:"googleCount"`
	EntraCount      int          `json:"entraCount"`
	MissingCount    int          `json:"missingCount"`
	NeedsReview     bool         `json:"needsReview"`
	Statuses        []stateCount `json:"statuses"`
	StoreIDs        []string     `json:"storeIds"`
	Principal       *string      `json:"principal"`
}

type account struct {
	ID               accountID  `json:"id"`
	UserID           userID     `json:"userId"`
	Provider         string     `json:"provider"`
	DisplayName      string     `json:"displayName"`
	Email            *string    `json:"email"`
	State            string     `json:"state"`
	LastSeenAt       *time.Time `json:"lastSeenAt"`
	MissingSince     *time.Time `json:"missingSince"`
	VerifiedForLogin bool       `json:"verifiedForLogin"`
	UPN              *string    `json:"upn,omitempty"`
	UserType         *string    `json:"userType,omitempty"`
	Location         *string    `json:"location"`
}

type page[T any] struct {
	ActorID userID `json:"actorId"`
	Page    int    `json:"page"`
	Total   int    `json:"total"`
	Items   []T    `json:"items"`
}

func queryPage[T any](ctx context.Context, tx pgx.Tx, actor userID, number int, query string, args ...any) (page[T], error) {
	p := page[T]{ActorID: actor, Page: number}
	err := tx.QueryRow(ctx, query, append(args, pageSize, (number-1)*pageSize)...).Scan(&p.Total, &p.Items)
	return p, err
}

type userDetail struct {
	ActorID         userID     `json:"actorId"`
	User            user       `json:"user"`
	CreatedAt       time.Time  `json:"createdAt"`
	FirstSignedInAt *time.Time `json:"firstSignedInAt"`
}

type userFilters struct {
	Query, Role, Provider, State, Store string
	Size                                int
	Review                              bool
	Page                                int
}

const storeMatch = `JOIN account_locations l ON l.account_id = a.id
	JOIN store_placements s ON l.location = CASE a.provider WHEN 'google' THEN s.google_path ELSE s.entra_office END`

const userReview = `EXISTS (SELECT FROM accounts_needing_review r WHERE r.user_id = e.id)`

const userRecord = `ROW(e.id, e.name,
	(SELECT email FROM user_accounts WHERE user_id=e.id AND email IS NOT NULL
	 ORDER BY missing_since IS NOT NULL, provider='entra', comparison_value(email), id LIMIT 1),
	e.grant_revision, e.account_revision, ARRAY(
		SELECT ROW(role, ROW(scope_kind, COALESCE(rooftop_id::text, dealership_id::text, '')))
		FROM hub_active_grants WHERE user_id = e.id
		ORDER BY role, dealership_id NULLS FIRST, rooftop_id NULLS FIRST, scope_kind
	),
	(SELECT count(*) FROM user_accounts WHERE user_id=e.id AND provider='google'),
	(SELECT count(*) FROM user_accounts WHERE user_id=e.id AND provider='entra'),
	(SELECT count(*) FROM user_accounts WHERE user_id=e.id AND missing_since IS NOT NULL),
	` + userReview + `,
	ARRAY(SELECT ROW(state, count(*)) FROM user_accounts
		WHERE user_id=e.id AND state <> 'active' AND missing_since IS NULL GROUP BY state ORDER BY state),
	ARRAY(SELECT DISTINCT s.dealership_id::text FROM user_accounts a ` + storeMatch + `
		WHERE a.user_id=e.id AND a.missing_since IS NULL ORDER BY 1),
	(SELECT upn FROM user_accounts WHERE user_id=e.id AND upn IS NOT NULL ORDER BY missing_since IS NOT NULL, id LIMIT 1))`

const accountRecord = `ROW(a.id, a.user_id, a.provider, a.display_name, a.email, a.state,
	a.last_seen_at AT TIME ZONE 'UTC', a.missing_since AT TIME ZONE 'UTC',
	(` + loginAccount + `$2) IS TRUE, a.upn, a.user_type,
	(SELECT location FROM account_locations WHERE account_id=a.id))`

const usersQuery = `
	WITH matches(id) AS MATERIALIZED (
		SELECT id FROM users WHERE retired_at IS NULL AND lower(name) LIKE '%'||lower($1)||'%'
		UNION ALL
		SELECT user_id FROM user_accounts
		WHERE directory_terms(display_name,email,upn,aliases) LIKE '%'||lower($1)||'%'
		UNION ALL
		SELECT a.user_id FROM account_locations l JOIN user_accounts a ON a.id=l.account_id
		WHERE lower(l.location) LIKE '%'||lower($1)||'%'
	), filtered AS NOT MATERIALIZED (
		SELECT e.id, left(comparison_value(e.name), 256) AS sort_name FROM users e
		WHERE e.retired_at IS NULL AND ($1='' OR e.id IN (SELECT id FROM matches)) AND CASE $2::text
			WHEN '' THEN true
			WHEN 'none' THEN NOT EXISTS (SELECT FROM hub_active_grants WHERE user_id=e.id)
			ELSE EXISTS (SELECT FROM hub_active_grants WHERE user_id=e.id AND 'role:'||role=$2)
		END AND ($3 <> 'both' OR (EXISTS (SELECT FROM user_accounts WHERE user_id=e.id AND provider='google')
			AND EXISTS (SELECT FROM user_accounts WHERE user_id=e.id AND provider='entra')))
		AND (NOT $4 OR e.id IN (SELECT user_id FROM accounts_needing_review))
		AND (($3 IN ('','both') AND $5='' AND $6='') OR e.id IN (
			SELECT a.user_id FROM user_accounts a
			WHERE ($3 IN ('','both') OR a.provider=$3)
			  AND ($5='' OR CASE WHEN a.missing_since IS NOT NULL THEN 'missing' ELSE a.state END=$5)
			  AND ($6='' OR a.missing_since IS NULL AND a.id IN (
				SELECT a.id FROM user_accounts a ` + storeMatch + ` WHERE s.dealership_id=NULLIF($6,'')::uuid
			  ))
		))
	)
	SELECT count(*), ARRAY(
		SELECT ` + userRecord + ` FROM (
			SELECT * FROM filtered ORDER BY sort_name,id LIMIT $7 OFFSET $8
		) f JOIN users e USING (id) ORDER BY f.sort_name,e.id
	) FROM filtered`

func (db postgres) users(ctx context.Context, token string, f userFilters) (page[user], error) {
	return adminRead(ctx, db, token, []action{actionHubAccessView}, func(tx pgx.Tx, actor userID) (page[user], error) {
		if role, ok := strings.CutPrefix(f.Role, "role:"); ok {
			var known bool
			if err := tx.QueryRow(ctx, "SELECT EXISTS(SELECT FROM hub_role_scopes WHERE role=$1)", role).Scan(&known); err != nil {
				return page[user]{}, err
			}
			if !known {
				return page[user]{}, errInvalidRequest
			}
		}
		size := cmp.Or(f.Size, pageSize)
		q := strings.NewReplacer(`\`, `\\`, "%", `\%`, "_", `\_`).Replace(f.Query)
		p := page[user]{ActorID: actor, Page: f.Page}
		err := tx.QueryRow(ctx, usersQuery, q, f.Role, f.Provider, f.Review, f.State, f.Store, size, (f.Page-1)*size).Scan(&p.Total, &p.Items)
		return p, err
	})
}

func (db postgres) userDetail(ctx context.Context, token string, id userID) (userDetail, error) {
	return adminRead(ctx, db, token, []action{actionHubAccessView}, func(tx pgx.Tx, actor userID) (userDetail, error) {
		d := userDetail{ActorID: actor}
		err := tx.QueryRow(ctx, `SELECT `+userRecord+`, e.created_at AT TIME ZONE 'UTC',e.first_signed_in_at AT TIME ZONE 'UTC'
			FROM users e WHERE e.id=$1 AND e.retired_at IS NULL`, id).Scan(&d.User, &d.CreatedAt, &d.FirstSignedInAt)
		return d, err
	})
}

func (db postgres) accounts(ctx context.Context, token string, id userID, number int) (page[account], error) {
	return adminRead(ctx, db, token, []action{actionHubAccessView}, func(tx pgx.Tx, actor userID) (page[account], error) {
		return queryPage[account](ctx, tx, actor, number, `SELECT (SELECT count(*) FROM user_accounts WHERE user_id=e.id), ARRAY(
			SELECT `+accountRecord+` FROM user_accounts a WHERE a.user_id=e.id
			ORDER BY a.provider='entra',comparison_value(a.display_name),a.id LIMIT $3 OFFSET $4
		) FROM users e WHERE e.id=$1 AND e.retired_at IS NULL`, id, domain)
	})
}
