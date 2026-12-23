package main

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
)

type candidate struct {
	User    user     `json:"user"`
	Account account  `json:"account"`
	Reasons []string `json:"reasons"`
}

type accountEvent struct {
	ID             string     `json:"id"`
	OccurredAt     time.Time  `json:"occurredAt"`
	Kind           string     `json:"kind"`
	AccountID      accountID  `json:"accountId"`
	OtherAccountID *accountID `json:"otherAccountId"`
	FromUserID     *userID    `json:"fromUserId"`
	ToUserID       *userID    `json:"toUserId"`
	ActorID        *userID    `json:"actorId"`
	ActorName      *string    `json:"actorName"`
	RunID          *runID     `json:"runId"`
}

func manageAccounts() []action {
	return []action{actionHubAccessView, actionHubAccountsManage}
}

const accountTarget = `
	FROM user_accounts subject JOIN users u ON u.id = subject.user_id
	WHERE subject.id = $1 AND u.retired_at IS NULL`

func (db postgres) matches(ctx context.Context, token string, id accountID, number int) (page[candidate], error) {
	return adminRead(ctx, db, token, manageAccounts(), func(tx pgx.Tx, actor userID) (page[candidate], error) {
		return queryPage[candidate](ctx, tx, actor, number, `
			WITH candidates AS MATERIALIZED (
				SELECT a.id, m.reasons, 'exact' = ANY(m.reasons) AS exact, comparison_value(e.name) AS name
				FROM account_matches m JOIN user_accounts a ON a.id = m.other_account_id
				JOIN users e ON e.id = a.user_id
				WHERE m.account_id = $1 AND e.retired_at IS NULL
			)
			SELECT (SELECT count(*) FROM candidates), ARRAY(
				SELECT ROW(`+userRecord+`, `+accountRecord+`, c.reasons)
				FROM (SELECT * FROM candidates ORDER BY exact DESC, name, id LIMIT $3 OFFSET $4) c
				JOIN user_accounts a ON a.id = c.id JOIN users e ON e.id = a.user_id
				ORDER BY c.exact DESC, c.name, c.id
			) `+accountTarget, id, domain)
	})
}

func (db postgres) history(ctx context.Context, token string, id accountID, number int) (page[accountEvent], error) {
	return adminRead(ctx, db, token, manageAccounts(), func(tx pgx.Tx, actor userID) (page[accountEvent], error) {
		const events = ` FROM (
			SELECT id, occurred_at, kind, account_id, other_account_id, from_user_id, to_user_id, actor_id, run_id
			FROM account_events WHERE account_id = $1 OR other_account_id = $1
			UNION ALL
			SELECT id, occurred_at, kind, account_id, NULL, NULL, NULL, actor_id, NULL
			FROM provider_events WHERE account_id = $1
		) history`
		return queryPage[accountEvent](ctx, tx, actor, number, `
			SELECT (SELECT count(*)`+events+`), ARRAY(
				SELECT ROW(id, occurred_at AT TIME ZONE 'UTC', kind, account_id, other_account_id,
				           from_user_id, to_user_id, actor_id, (SELECT name FROM users WHERE id=history.actor_id), run_id)`+events+`
				ORDER BY occurred_at DESC, id DESC LIMIT $2 OFFSET $3
			) `+accountTarget, id)
	})
}

type selection struct {
	AccountID accountID `json:"accountId"`
	userVersion
}

type accountDecision interface {
	prepare() ([]selection, []action)
	apply(context.Context, pgx.Tx, userID) (userID, error)
}

type separateDecision struct{ source, target selection }
type linkDecision struct{ source, target selection }
type splitDecision struct{ source selection }

func (d separateDecision) prepare() ([]selection, []action) {
	return []selection{d.source, d.target}, manageAccounts()
}

func (d linkDecision) prepare() ([]selection, []action) {
	return []selection{d.source, d.target}, append(manageAccounts(), actionHubGrantsReplace)
}

func (d splitDecision) prepare() ([]selection, []action) {
	return []selection{d.source}, append(manageAccounts(), actionHubGrantsReplace)
}

type decisionResult struct {
	ActorID userID `json:"actorId"`
	UserID  userID `json:"userId"`
}

func (db postgres) decide(ctx context.Context, actor writeActor, decision accountDecision) (decisionResult, error) {
	selected, actions := decision.prepare()
	return adminWrite(ctx, db, actor, actions, func(tx pgx.Tx) (decisionResult, error) {
		var found, current bool
		err := tx.QueryRow(ctx, `
			WITH expected AS (
				SELECT * FROM jsonb_to_recordset($1) AS x("accountId" uuid, "userId" uuid, revision int, "accountRevision" int)
			), owners AS MATERIALIZED (
				SELECT id, grant_revision, account_revision FROM users
				WHERE id IN (SELECT "userId" FROM expected) AND retired_at IS NULL ORDER BY id FOR UPDATE
			), accounts AS MATERIALIZED (
				SELECT id, user_id FROM user_accounts
				WHERE user_id IN (SELECT id FROM owners) ORDER BY id FOR UPDATE
			)
			SELECT bool_and(EXISTS (SELECT FROM user_accounts a JOIN users u ON u.id=a.user_id
			                       WHERE a.id=x."accountId" AND u.retired_at IS NULL)),
			       bool_and(EXISTS (SELECT FROM accounts a JOIN owners u ON u.id=a.user_id
			                       WHERE (a.id, u.id, u.grant_revision, u.account_revision) =
			                             (x."accountId", x."userId", x.revision, x."accountRevision")))
			FROM expected x`, selected).Scan(&found, &current)
		if err != nil {
			return decisionResult{}, err
		}
		if err := actor.authorize(ctx, tx, actions); err != nil {
			return decisionResult{}, err
		}
		if !found {
			return decisionResult{}, errNotFound
		}
		if !current {
			return decisionResult{}, errStaleAccounts
		}
		if len(selected) == 2 && selected[0].UserID == selected[1].UserID {
			return decisionResult{}, errInvalidLink
		}
		result, err := decision.apply(ctx, tx, actor.expectedID)
		return decisionResult{actor.expectedID, result}, err
	})
}

func (d separateDecision) apply(ctx context.Context, tx pgx.Tx, actor userID) (userID, error) {
	_, err := tx.Exec(ctx, `
		WITH added AS (
			INSERT INTO account_separations (low_id, high_id)
			VALUES (least($1::uuid,$2::uuid), greatest($1,$2))
			ON CONFLICT DO NOTHING RETURNING low_id
		), revised AS (
			UPDATE users SET account_revision = account_revision + 1
			WHERE id IN ($3,$4) AND EXISTS (SELECT FROM added)
		)
		INSERT INTO account_events (kind, account_id, other_account_id, actor_id)
		SELECT 'separated', $1, $2, $5 FROM added`,
		d.source.AccountID, d.target.AccountID, d.source.UserID, d.target.UserID, actor)
	return d.source.UserID, err
}

func (d linkDecision) apply(ctx context.Context, tx pgx.Tx, actor userID) (userID, error) {
	var blocked bool
	err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT FROM hub_grants WHERE user_id=$1)
		AND NOT EXISTS (SELECT FROM user_accounts WHERE user_id=$1 AND id<>$2)`,
		d.source.UserID, d.source.AccountID).Scan(&blocked)
	if err != nil {
		return "", err
	}
	if blocked {
		return "", errSourceGrants
	}
	_, err = tx.Exec(ctx, `
		DELETE FROM account_separations s USING user_accounts a
		WHERE a.user_id=$1 AND (s.low_id,s.high_id)=(least(a.id,$2),greatest(a.id,$2))`,
		d.target.UserID, d.source.AccountID)
	if err != nil {
		return "", err
	}
	return moveAccount(ctx, tx, actor, d.source, d.target.UserID, &d.target.AccountID)
}

func (d splitDecision) apply(ctx context.Context, tx pgx.Tx, actor userID) (userID, error) {
	var destination userID
	err := tx.QueryRow(ctx, `
		INSERT INTO users (name)
		SELECT display_name FROM user_accounts WHERE id=$1
		  AND EXISTS (SELECT FROM user_accounts WHERE user_id=$2 AND id<>$1)
		RETURNING id`, d.source.AccountID, d.source.UserID).Scan(&destination)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", errInvalidLink
	}
	if err != nil {
		return "", err
	}
	_, err = tx.Exec(ctx, `
		INSERT INTO account_separations (low_id, high_id)
		SELECT least(id,$1), greatest(id,$1) FROM user_accounts WHERE user_id=$2 AND id<>$1
		ON CONFLICT DO NOTHING`, d.source.AccountID, d.source.UserID)
	if err != nil {
		return "", err
	}
	return moveAccount(ctx, tx, actor, d.source, destination, nil)
}

func moveAccount(ctx context.Context, tx pgx.Tx, actor userID, source selection, destination userID, other *accountID) (userID, error) {
	var before, after int
	if err := tx.QueryRow(ctx, usableRootsQuery, domain).Scan(&before); err != nil {
		return "", err
	}
	if _, err := tx.Exec(ctx, "DELETE FROM hub_sessions WHERE account_id=$1", source.AccountID); err != nil {
		return "", err
	}
	if _, err := tx.Exec(ctx, "UPDATE user_accounts SET user_id=$2 WHERE id=$1", source.AccountID, destination); err != nil {
		return "", err
	}
	_, err := tx.Exec(ctx, `
		UPDATE users u SET account_revision = account_revision+1,
		       retired_at = CASE WHEN NOT EXISTS (SELECT FROM user_accounts WHERE user_id=u.id)
		                         THEN clock_timestamp() END
		WHERE u.id IN ($1,$2)`, source.UserID, destination)
	if err != nil {
		return "", err
	}
	if err := tx.QueryRow(ctx, usableRootsQuery, domain).Scan(&after); err != nil {
		return "", err
	}
	if before > 0 && after == 0 {
		return "", errLastRoot
	}
	_, err = tx.Exec(ctx, `
		INSERT INTO account_events (kind, account_id, other_account_id, from_user_id, to_user_id, actor_id)
		VALUES (CASE WHEN $2::uuid IS NULL THEN 'split' ELSE 'linked' END, $1,$2,$3,$4,$5)`,
		source.AccountID, other, source.UserID, destination, actor)
	return destination, err
}
