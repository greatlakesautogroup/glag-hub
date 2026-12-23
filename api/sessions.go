package main

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

type profile struct {
	ID         userID              `json:"id"`
	Name       string              `json:"name"`
	Email      string              `json:"email"`
	Picture    string              `json:"picture"`
	Domain     string              `json:"domain"`
	JoinedAt   time.Time           `json:"joinedAt"`
	SignedInAt time.Time           `json:"signedInAt"`
	ExpiresAt  time.Time           `json:"expiresAt"`
	Actions    map[string][]action `json:"actions"`
}

func digest(token string) []byte {
	hash := sha256.Sum256([]byte(token))
	return hash[:]
}

func (db postgres) start(ctx context.Context, user identity, token, previous string) error {
	if !user.Verified || user.Domain != domain {
		return errWorkspace
	}
	return db.withGrantLock(ctx, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, accountEvidence, user.Subject, user.Email, user.Name, "google"); err != nil {
			return err
		}

		var owner userID
		var eligible, changed bool
		err := tx.QueryRow(ctx, `
			SELECT u.id, u.retired_at IS NULL AND a.state IN ('active', 'unobserved'),
			       (a.email, a.display_name, a.verified_domain) IS DISTINCT FROM ($2::text, $3::text, $4::text)
			       OR (a.missing_since IS NOT NULL AND (a.last_login_at > a.missing_since) IS NOT TRUE)
			FROM users u JOIN user_accounts a ON a.user_id = u.id
			WHERE a.provider = 'google' AND a.external_id = $1
			FOR UPDATE OF a`, user.Subject, user.Email, user.Name, user.Domain).Scan(&owner, &eligible, &changed)
		discovered := errors.Is(err, pgx.ErrNoRows)
		var signedIn time.Time
		switch {
		case discovered:
			err = tx.QueryRow(ctx, `
				INSERT INTO users (name, created_at, first_signed_in_at, account_revision)
				VALUES ($1, statement_timestamp(), statement_timestamp(), 1)
				RETURNING id, first_signed_in_at`, user.Name).Scan(&owner, &signedIn)
		case err != nil:
			return err
		case !eligible:
			return errWorkspace
		default:
			err = tx.QueryRow(ctx, `
				UPDATE users SET first_signed_in_at = COALESCE(first_signed_in_at, statement_timestamp()),
				       account_revision = account_revision + $2::boolean::int
				WHERE id = $1 RETURNING statement_timestamp()`, owner, changed).Scan(&signedIn)
		}
		if err != nil {
			return err
		}
		var account accountID
		err = tx.QueryRow(ctx, `
			INSERT INTO user_accounts (user_id, provider, external_id, display_name, created_at, email,
				state, verified_domain, last_login_at, picture)
			VALUES ($1, 'google', $2, $3, $4, $5, 'unobserved', $6, $4, NULLIF($7,''))
			ON CONFLICT (provider, external_id) DO UPDATE SET
				email = EXCLUDED.email, display_name = EXCLUDED.display_name, picture = EXCLUDED.picture,
				verified_domain = EXCLUDED.verified_domain, last_login_at = EXCLUDED.last_login_at
			RETURNING id`, owner, user.Subject, user.Name, signedIn, user.Email, user.Domain, user.Picture).Scan(&account)
		if err != nil {
			return err
		}
		if discovered {
			_, err = tx.Exec(ctx, `
				INSERT INTO account_events (kind, account_id, to_user_id, actor_id, occurred_at)
				VALUES ('discovered', $1, $2, $2, $3)`, account, owner, signedIn)
			if err != nil {
				return err
			}
		}
		if db.bootstrapRootEmail != "" && strings.EqualFold(user.Email, db.bootstrapRootEmail) {
			_, err := tx.Exec(ctx, `
				WITH first_root AS (
					INSERT INTO hub_grants (user_id, role, scope_kind)
					SELECT $1::uuid, 'root', 'global'
					WHERE NOT EXISTS (SELECT FROM hub_grants WHERE role = 'root')
					RETURNING user_id
				)
				UPDATE users SET grant_revision = grant_revision + 1
				FROM first_root WHERE id = first_root.user_id`, owner)
			if err != nil {
				return err
			}
		}

		_, err = tx.Exec(ctx, "DELETE FROM hub_sessions WHERE expires_at <= $1 OR token_hash = $2", signedIn, digest(previous))
		if err != nil {
			return err
		}
		_, err = tx.Exec(ctx, `
			INSERT INTO hub_sessions (token_hash, account_id, user_id, signed_in_at, expires_at)
			VALUES ($1, $2, $3, $4, $5)`, digest(token), account, owner, signedIn, signedIn.Add(sessionTTL))
		return err
	})
}

const loginAccount = `a.provider = 'google' AND a.state IN ('active', 'unobserved') AND a.verified_domain = `

const usableRoots = `
	SELECT u.id FROM users u
	JOIN hub_active_grants g ON g.user_id = u.id
	WHERE u.retired_at IS NULL AND g.role = 'root' AND g.scope_kind = 'global'
	AND EXISTS (
		SELECT FROM user_accounts a WHERE a.user_id = u.id AND ` + loginAccount + `$1
		  AND (a.missing_since IS NULL OR a.last_login_at > a.missing_since)
	)`

const usableRootsQuery = `SELECT count(*) FROM (` + usableRoots + `) roots`

var activeSession = fmt.Sprintf(`
	SELECT u.id, u.name, u.first_signed_in_at, a.email, a.picture, a.verified_domain, s.signed_in_at, expiry.expires_at
	FROM hub_sessions s
	JOIN user_accounts a ON (a.id, a.user_id) = (s.account_id, s.user_id)
	JOIN users u ON u.id = s.user_id
	CROSS JOIN LATERAL (SELECT least(s.expires_at, s.signed_in_at + interval '%d seconds') AS expires_at) expiry
	WHERE s.token_hash = $1 AND expiry.expires_at > statement_timestamp()
	  AND u.retired_at IS NULL AND `+loginAccount+`$2`, int(sessionTTL.Seconds()))

func (db postgres) current(ctx context.Context, token string) (profile, error) {
	var p profile
	err := db.pool.QueryRow(ctx, `
		SELECT id, name, email, COALESCE(picture, ''), verified_domain, first_signed_in_at, signed_in_at, expires_at,
		       COALESCE((
		           SELECT jsonb_object_agg(target, actions)
		           FROM (
		               SELECT concat_ws('/', kind, id) AS target, array_agg(action ORDER BY action) AS actions
		               FROM hub_granted_actions WHERE user_id = actor.id GROUP BY kind, id
		           ) assignments
		       ), '{}')
		FROM (`+activeSession+`) actor`,
		digest(token), domain).Scan(&p.ID, &p.Name, &p.Email, &p.Picture, &p.Domain, &p.JoinedAt, &p.SignedInAt, &p.ExpiresAt, &p.Actions)
	p.JoinedAt = p.JoinedAt.UTC()
	p.SignedInAt = p.SignedInAt.UTC()
	p.ExpiresAt = p.ExpiresAt.UTC()
	return p, err
}

func (db postgres) end(ctx context.Context, token string) error {
	_, err := db.pool.Exec(ctx, "DELETE FROM hub_sessions WHERE token_hash = $1", digest(token))
	return err
}
