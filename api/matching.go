package main

const matchAccounts = `
	CREATE UNIQUE INDEX ON pending_accounts(id);
	ANALYZE pending_accounts;
	CREATE TEMP TABLE pending_keys ON COMMIT DROP AS
	SELECT p.id AS account_id, k.*
	FROM pending_accounts p
	CROSS JOIN LATERAL comparison_keys(p.email, p.upn, p.aliases, p.display_name) k;
	CREATE INDEX ON pending_keys USING hash (value);
	ANALYZE pending_keys;

	CREATE TEMP TABLE sole_candidates ON COMMIT DROP AS
	SELECT a.account_id, min(b.account_id::text)::uuid AS other_account_id,
	       bool_or('exact' = ANY(a.origins) AND 'exact' = ANY(b.origins)) AS exact
	FROM pending_keys a
	CROSS JOIN LATERAL (
		SELECT account_id, origins FROM pending_keys
		WHERE value = a.value AND account_id <> a.account_id LIMIT 2
	) b
	GROUP BY a.account_id
	HAVING min(b.account_id::text) = max(b.account_id::text);
	ANALYZE sole_candidates;

	CREATE TEMP TABLE automatic_links ON COMMIT DROP AS
	SELECT CASE WHEN e.user_id IS NULL THEN e.id ELSE g.id END AS account_id,
	       CASE WHEN e.user_id IS NULL THEN g.id ELSE e.id END AS other_account_id
	FROM sole_candidates x
	JOIN sole_candidates y ON (x.account_id, x.other_account_id) = (y.other_account_id, y.account_id)
	JOIN pending_accounts g ON g.id = x.account_id
	JOIN pending_accounts e ON e.id = y.account_id
	WHERE x.exact AND g.provider = 'google' AND e.provider = 'entra'
	  AND g.observed AND e.observed AND (g.user_id IS NULL OR e.user_id IS NULL)
	  AND NOT EXISTS (SELECT FROM hub_grants WHERE user_id = e.user_id)
	  AND NOT EXISTS (
	      SELECT FROM pending_accounts
	      WHERE user_id = COALESCE(g.user_id, e.user_id) AND missing_since IS NOT NULL
	  );

	CREATE TEMP TABLE matching_changes ON COMMIT DROP AS
	WITH delta AS (
		SELECT DISTINCT value
		FROM account_keys a FULL JOIN pending_keys p USING (account_id, value)
		LEFT JOIN user_accounts old ON old.id = a.account_id
		LEFT JOIN pending_accounts next ON next.id = p.account_id
		WHERE a.origins IS DISTINCT FROM p.origins OR
		    ('exact' = ANY(a.origins) AND (old.missing_since IS NULL) <> (next.missing_since IS NULL))
	), peers AS (
		SELECT DISTINCT k.account_id FROM account_keys k JOIN delta USING (value)
	)
	SELECT u.user_id FROM peers JOIN user_accounts u ON u.id = peers.account_id
	UNION
	SELECT u.user_id
	FROM sole_candidates c
	JOIN peers p ON p.account_id = c.other_account_id
	JOIN user_accounts u ON u.id = c.account_id
	LEFT JOIN sole_candidates reverse ON reverse.account_id = p.account_id
	WHERE (reverse.account_id IS NULL) <> (account_candidate(p.account_id, c.account_id) IS NOT NULL);`

const accountEvidence = `
	WITH subject AS (
		SELECT id, user_id, aliases FROM user_accounts WHERE provider = $4 AND external_id = $1
	), previous AS (
		SELECT value, origins FROM account_keys WHERE account_id = (SELECT id FROM subject)
	), incoming AS (
		SELECT * FROM comparison_keys($2, NULL, (SELECT aliases FROM subject), $3)
	), evidence AS (
		SELECT value, p.origins AS before, i.origins AS after
		FROM previous p FULL JOIN incoming i USING (value)
	), peers AS (
		SELECT k.account_id, bool_or(e.before IS NOT NULL) <> bool_or(e.after IS NOT NULL) AS changed
		FROM evidence e JOIN account_keys k USING (value)
		WHERE k.account_id IS DISTINCT FROM (SELECT id FROM subject)
		  AND EXISTS (SELECT FROM evidence WHERE before IS DISTINCT FROM after)
		GROUP BY k.account_id HAVING bool_or(e.before IS DISTINCT FROM e.after)
	), neighbors AS MATERIALIZED (
		SELECT account_id, account_candidate(account_id, (SELECT id FROM subject)) AS other
		FROM peers WHERE changed
	), impacted AS (
		SELECT account_id FROM peers
		UNION ALL
		SELECT other FROM neighbors
		WHERE other IS NOT NULL
		  AND account_candidate(account_id, (SELECT id FROM subject), other) IS NULL
		  AND account_candidate(other, account_id) IS NULL
	), locked AS MATERIALIZED (
		SELECT id FROM users WHERE id IN (
			SELECT user_id FROM subject
			UNION ALL
			SELECT user_id FROM user_accounts a JOIN impacted i ON i.account_id = a.id
		) ORDER BY id FOR UPDATE
	)
	UPDATE users SET account_revision = account_revision + 1
	FROM locked WHERE users.id = locked.id AND users.id IS DISTINCT FROM (SELECT user_id FROM subject)`
