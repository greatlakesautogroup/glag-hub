package main

import (
	"cmp"
	"context"
	"errors"
	"log"
	"maps"
	"slices"
	"time"

	"github.com/jackc/pgx/v5"
)

const (
	publicationTimeout = time.Minute
	publicationBatch   = 500
)

func stageSource[T any](ctx context.Context, tx pgx.Tx, records map[string]T, row func(string, T) []any) error {
	columns := []string{"provider", "external_id", "display_name", "email", "upn", "user_type", "aliases", "state", "location"}
	for ids := range slices.Chunk(slices.Collect(maps.Keys(records)), publicationBatch) {
		_, err := tx.CopyFrom(ctx, pgx.Identifier{"directory_input"}, columns, pgx.CopyFromSlice(len(ids), func(i int) ([]any, error) {
			return row(ids[i], records[ids[i]]), nil
		}))
		if err != nil {
			return err
		}
	}
	return nil
}

const pendingAccounts = `
	CREATE TEMP TABLE pending_accounts ON COMMIT DROP AS
	SELECT COALESCE(a.id, gen_random_uuid()) AS id, a.user_id, provider, external_id,
		CASE WHEN a.last_login_at >= $1 THEN a.display_name ELSE COALESCE(i.display_name, a.display_name) END AS display_name,
		CASE WHEN i.provider IS NULL OR a.last_login_at >= $1 THEN a.email ELSE i.email END AS email,
		COALESCE(i.upn, a.upn) AS upn, COALESCE(i.user_type, a.user_type) AS user_type,
		CASE WHEN i.provider IS NULL THEN a.aliases ELSE COALESCE(i.aliases, '{}') END AS aliases,
		COALESCE(i.state, a.state) AS state, NULLIF(i.location,'') AS location,
		CASE WHEN i.provider IS NOT NULL THEN $1 ELSE a.last_seen_at END AS last_seen_at,
		CASE WHEN i.provider IS NULL THEN COALESCE(a.missing_since,
			CASE WHEN (a.last_login_at >= $1) IS NOT TRUE THEN $1::timestamptz END) END AS missing_since,
		a.missing_since IS NOT NULL AS was_missing, i.provider IS NOT NULL AS observed, a.id IS NULL AS new_account
	FROM user_accounts a FULL JOIN directory_input i USING (provider, external_id)`

const allocateOwners = `
	UPDATE pending_accounts p SET user_id = gen_random_uuid()
	WHERE p.new_account AND NOT EXISTS (SELECT FROM automatic_links l WHERE l.account_id = p.id);
	INSERT INTO users (id, name)
	SELECT user_id, display_name FROM pending_accounts
	WHERE new_account AND user_id IS NOT NULL ORDER BY provider = 'entra', external_id;`

const applyAccounts = `
	UPDATE pending_accounts p SET user_id = sibling.user_id
	FROM automatic_links l JOIN pending_accounts sibling ON sibling.id = l.other_account_id
	WHERE p.id = l.account_id;

	UPDATE users SET account_revision = account_revision + 1 WHERE id IN (
		SELECT p.user_id FROM pending_accounts p LEFT JOIN user_accounts a USING (id)
		LEFT JOIN account_locations l ON l.account_id = p.id
		WHERE p.new_account OR (p.observed AND p.location IS DISTINCT FROM l.location)
			OR (p.display_name, p.email, p.upn, p.user_type, p.aliases, p.state, p.missing_since)
			IS DISTINCT FROM (a.display_name, a.email, a.upn, a.user_type, a.aliases, a.state, a.missing_since)
		UNION SELECT user_id FROM matching_changes
	);

	DELETE FROM hub_sessions s USING pending_accounts p
	WHERE s.account_id = p.id AND p.state IN ('suspended', 'archived');

	UPDATE user_accounts a SET
		display_name = p.display_name, email = p.email, upn = p.upn, user_type = p.user_type,
		aliases = p.aliases, state = p.state, last_seen_at = p.last_seen_at, missing_since = p.missing_since
	FROM pending_accounts p WHERE a.id = p.id AND (p.observed OR p.missing_since IS DISTINCT FROM a.missing_since);

	INSERT INTO user_accounts (id, user_id, provider, external_id, display_name, email, upn, user_type, aliases, state, last_seen_at)
	SELECT id, user_id, provider, external_id, display_name, email, upn, user_type, aliases, state, last_seen_at
	FROM pending_accounts WHERE new_account ORDER BY provider = 'entra', external_id;

	DELETE FROM account_locations l USING pending_accounts p
	WHERE l.account_id = p.id AND p.observed AND p.location IS NULL;

	INSERT INTO account_locations (account_id, location)
	SELECT id, location FROM pending_accounts WHERE location IS NOT NULL
	ON CONFLICT (account_id) DO UPDATE SET location = excluded.location
	WHERE account_locations.location <> excluded.location;`

const recordPublication = `
	WITH events AS (
		INSERT INTO account_events (kind, account_id, other_account_id, to_user_id, run_id)
		SELECT CASE WHEN l.account_id IS NOT NULL THEN 'autoLinked' WHEN p.new_account THEN 'discovered'
		            WHEN p.was_missing THEN 'returned' ELSE 'missing' END,
		       p.id, l.other_account_id, CASE WHEN p.new_account THEN p.user_id END, $2
		FROM pending_accounts p LEFT JOIN automatic_links l ON l.account_id = p.id
		WHERE p.new_account OR p.was_missing <> (p.missing_since IS NOT NULL)
		ORDER BY p.provider = 'entra', p.external_id
		RETURNING kind
	)
	SELECT count(*) FILTER (WHERE kind = 'discovered'),
	       count(*) FILTER (WHERE kind = 'autoLinked'),
	       count(*) FILTER (WHERE kind = 'missing'),
	       (SELECT count(DISTINCT user_id) FROM accounts_needing_review),
	       (` + usableRootsQuery + `)
	FROM events`

func (db postgres) publish(ctx context.Context, id runID, snapshot directorySnapshot) (syncCounts, error) {
	if len(snapshot.Google) == 0 || len(snapshot.Entra) == 0 {
		return syncCounts{}, invalidDirectoryData
	}
	if max(len(snapshot.Google), len(snapshot.Entra)) > maxSourceAccounts {
		return syncCounts{}, directoryLimit
	}
	ctx, cancel := context.WithTimeout(ctx, publicationTimeout)
	defer cancel()
	var remaining time.Duration
	err := db.pool.QueryRow(ctx, `SELECT started_at + $2::interval - clock_timestamp()
		FROM directory_runs WHERE id = $1 AND started_at IS NOT NULL AND finished_at IS NULL`, id, directoryRunTimeout).Scan(&remaining)
	if errors.Is(err, pgx.ErrNoRows) || err == nil && remaining <= 0 {
		return syncCounts{}, directoryTimeout
	}
	if err != nil {
		return syncCounts{}, cmp.Or(directoryContextError(ctx), err)
	}
	ctx, stop := context.WithTimeout(ctx, remaining)
	defer stop()
	counts := syncCounts{Google: len(snapshot.Google), Entra: len(snapshot.Entra)}
	var before, after int
	err = db.withGrantLock(ctx, func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, `UPDATE directory_state SET google_customer_id = $1, entra_tenant_id = $2
			WHERE id = 1 AND (google_customer_id IS NULL OR (google_customer_id, entra_tenant_id) = ($1, $2))`,
			snapshot.GoogleCustomerID, snapshot.EntraTenantID)
		if err != nil {
			return err
		}
		if tag.RowsAffected() != 1 {
			return directoryConfiguration
		}
		var started time.Time
		err = tx.QueryRow(ctx, `SELECT started_at FROM directory_runs
			WHERE id = $1 AND finished_at IS NULL AND started_at + $2::interval > clock_timestamp() FOR UPDATE`,
			id, directoryRunTimeout).Scan(&started)
		if errors.Is(err, pgx.ErrNoRows) {
			return directoryTimeout
		}
		if err != nil {
			return err
		}
		_, err = tx.Exec(ctx, `
			SELECT FROM users ORDER BY id FOR UPDATE;
			SELECT FROM user_accounts ORDER BY id FOR UPDATE;
			CREATE TEMP TABLE directory_input (
				provider text, external_id text, display_name text, email text,
				upn text, user_type text, aliases text[], state text, location text
			) ON COMMIT DROP`)
		if err != nil {
			return err
		}
		if err := tx.QueryRow(ctx, usableRootsQuery, domain).Scan(&before); err != nil {
			return err
		}
		err = stageSource(ctx, tx, snapshot.Google, func(key string, g googleRecord) []any {
			return []any{"google", key, g.DisplayName, g.Email, nil, nil, g.Aliases, g.State, g.OrgUnitPath}
		})
		if err != nil {
			return err
		}
		err = stageSource(ctx, tx, snapshot.Entra, func(key string, e entraRecord) []any {
			return []any{"entra", key, e.DisplayName, e.Email, e.UPN, e.UserType, e.Aliases, e.State, e.OfficeLocation}
		})
		if err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, pendingAccounts, started); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, matchAccounts+allocateOwners+applyAccounts); err != nil {
			return err
		}
		err = tx.QueryRow(ctx, recordPublication, domain, id).Scan(
			&counts.UsersCreated, &counts.AutoLinked, &counts.NewlyMissing, &counts.ReviewUsers, &after)
		if err != nil {
			return err
		}
		tag, err = tx.Exec(ctx, `WITH stamp AS (SELECT clock_timestamp() AS finished)
			UPDATE directory_runs SET counts = $2, finished_at = stamp.finished FROM stamp
			WHERE id = $1 AND finished_at IS NULL AND started_at + $3::interval > stamp.finished`, id, counts, directoryRunTimeout)
		if err != nil {
			return err
		}
		if tag.RowsAffected() != 1 {
			return directoryTimeout
		}
		return nil
	})
	if err != nil {
		return syncCounts{}, cmp.Or(directoryContextError(ctx), err)
	}
	if before > 0 && after == 0 {
		log.Print("Directory update left no usable Root accounts")
	}
	return counts, nil
}
