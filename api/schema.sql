SELECT pg_advisory_xact_lock(hashtextextended('glag-hub/schema', 0));

DO $$
BEGIN
    IF EXISTS (SELECT FROM pg_tables WHERE schemaname = current_schema() AND tablename = 'hub_grants') THEN
        LOCK TABLE hub_grants IN SHARE ROW EXCLUSIVE MODE;
    END IF;
END $$;

CREATE TABLE IF NOT EXISTS users (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    name text NOT NULL CHECK (name ~ '\S'),
    created_at timestamptz NOT NULL DEFAULT now(),
    first_signed_in_at timestamptz,
    grant_revision integer NOT NULL DEFAULT 0 CHECK (grant_revision >= 0),
    account_revision integer NOT NULL DEFAULT 0 CHECK (account_revision >= 0),
    retired_at timestamptz
);

CREATE OR REPLACE FUNCTION valid_aliases(addresses text[]) RETURNS boolean
LANGUAGE sql IMMUTABLE PARALLEL SAFE
RETURN NOT EXISTS (SELECT FROM unnest(addresses) address WHERE address IS NULL OR address !~ '\S');

CREATE TABLE IF NOT EXISTS user_accounts (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    user_id uuid NOT NULL REFERENCES users(id),
    provider text NOT NULL,
    external_id text NOT NULL CHECK (external_id ~ '\S'),
    display_name text NOT NULL CHECK (display_name ~ '\S'),
    created_at timestamptz NOT NULL DEFAULT now(),
    email text CHECK (email ~ '\S'),
    aliases text[] NOT NULL DEFAULT '{}',
    state text NOT NULL,
    last_seen_at timestamptz,
    missing_since timestamptz,
    verified_domain text CHECK (verified_domain ~ '\S'),
    last_login_at timestamptz,
    picture text CHECK (picture ~ '\S'),
    upn text CHECK (upn ~ '\S'),
    user_type text,
    UNIQUE (provider, external_id),
    UNIQUE (id, user_id),
    CHECK (valid_aliases(aliases)),
    CHECK (
        (provider = 'google' AND email IS NOT NULL
            AND state IN ('unobserved', 'active', 'suspended', 'archived')
            AND upn IS NULL AND user_type IS NULL)
        OR
        (provider = 'entra' AND external_id ~ '^[0-9a-f]{8}(-[0-9a-f]{4}){3}-[0-9a-f]{12}$'
            AND upn IS NOT NULL AND user_type IS NOT NULL AND user_type IN ('Member', 'Guest', 'unknown')
            AND state IN ('active', 'disabled')
            AND verified_domain IS NULL AND last_login_at IS NULL AND picture IS NULL)
    )
);
CREATE INDEX IF NOT EXISTS user_accounts_owner ON user_accounts (user_id);

CREATE OR REPLACE VIEW account_domains AS
SELECT DISTINCT provider, lower(split_part(COALESCE(upn,email), '@', 2)) AS name
FROM user_accounts
WHERE state = 'active' AND last_seen_at IS NOT NULL AND missing_since IS NULL
  AND (provider = 'google' OR user_type = 'Member' AND upn NOT ILIKE '%#EXT#@%')
  AND COALESCE(upn,email) LIKE '_%@_%' AND COALESCE(upn,email) NOT LIKE '%@%@%';

CREATE TABLE IF NOT EXISTS account_locations (
    account_id uuid PRIMARY KEY REFERENCES user_accounts(id),
    location text NOT NULL CHECK (location ~ '\S')
);

CREATE TABLE IF NOT EXISTS provider_events (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    occurred_at timestamptz NOT NULL DEFAULT clock_timestamp(),
    actor_id uuid NOT NULL REFERENCES users(id),
    account_id uuid NOT NULL REFERENCES user_accounts(id),
    kind text NOT NULL CHECK (kind IN ('created','archived','unarchived','moved','deleted'))
);
CREATE INDEX IF NOT EXISTS provider_events_account ON provider_events (account_id, occurred_at DESC, id DESC);

CREATE TABLE IF NOT EXISTS hub_sessions (
    token_hash bytea PRIMARY KEY CHECK (octet_length(token_hash) = 32),
    account_id uuid NOT NULL,
    user_id uuid NOT NULL,
    signed_in_at timestamptz NOT NULL DEFAULT now(),
    expires_at timestamptz NOT NULL CHECK (expires_at > signed_in_at),
    FOREIGN KEY (account_id, user_id) REFERENCES user_accounts(id, user_id)
);

CREATE INDEX IF NOT EXISTS hub_sessions_expiry ON hub_sessions (expires_at);
CREATE INDEX IF NOT EXISTS hub_sessions_account ON hub_sessions (account_id);

CREATE TABLE IF NOT EXISTS hub_rooftops (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    name text NOT NULL CHECK (name <> '')
);
CREATE UNIQUE INDEX IF NOT EXISTS hub_rooftop_name ON hub_rooftops (lower(name));

CREATE TABLE IF NOT EXISTS hub_dealerships (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    rooftop_id uuid NOT NULL REFERENCES hub_rooftops(id),
    name text NOT NULL CHECK (name <> '')
);
CREATE UNIQUE INDEX IF NOT EXISTS hub_dealership_name ON hub_dealerships (rooftop_id, lower(name));

CREATE TABLE IF NOT EXISTS store_placements (
    dealership_id uuid PRIMARY KEY REFERENCES hub_dealerships(id),
    revision integer NOT NULL CHECK (revision > 0),
    google_path text CHECK (google_path ~ '^/[^/]+(/[^/]+)*$' AND octet_length(google_path) <= 1024),
    entra_office text CHECK (entra_office ~ '\S' AND char_length(entra_office) <= 128),
    changed_by uuid NOT NULL REFERENCES users(id),
    changed_at timestamptz NOT NULL DEFAULT clock_timestamp()
);
CREATE UNIQUE INDEX IF NOT EXISTS store_google_path ON store_placements (lower(google_path));
CREATE UNIQUE INDEX IF NOT EXISTS store_entra_office ON store_placements (lower(entra_office));

CREATE TABLE IF NOT EXISTS hub_actions (
    code text PRIMARY KEY CHECK (code <> '')
);

CREATE TABLE IF NOT EXISTS hub_scope_kinds (
    kind text PRIMARY KEY,
    requires_id boolean NOT NULL,
    display_order bigint GENERATED ALWAYS AS IDENTITY
);

-- BEGIN generated by generate-actions.mjs
INSERT INTO hub_actions (code) VALUES
    ('hub.access.view'),
    ('hub.accounts.manage'),
    ('hub.directory.sync'),
    ('hub.grants.replace'),
    ('hub.rooftops.create'),
    ('hub.dealerships.create'),
    ('hub.placements.manage'),
    ('hub.google.create'),
    ('hub.google.archive'),
    ('hub.google.unarchive'),
    ('hub.google.move'),
    ('hub.entra.create'),
    ('hub.entra.delete')
ON CONFLICT (code) DO NOTHING;

INSERT INTO hub_scope_kinds (kind, requires_id) VALUES
    ('global', false),
    ('corporate', false),
    ('rooftop', true),
    ('dealership', true)
ON CONFLICT (kind) DO NOTHING;

CREATE TEMP TABLE hub_catalog_roles ON COMMIT DROP AS
SELECT * FROM jsonb_to_recordset('[
    {"code":"president","label":"President / Co-owner","department":"Executive","scopes":["corporate"],"actions":[]},
    {"code":"general_manager","label":"General Manager","department":"Executive","scopes":["rooftop","dealership"],"actions":[]},
    {"code":"director_of_operations","label":"Director of Operations","department":"Operations","scopes":["corporate"],"actions":[]},
    {"code":"platform_director","label":"Platform Director","department":"Operations","scopes":["corporate"],"actions":[]},
    {"code":"honda_platform_director","label":"Honda Platform Director","department":"Operations","scopes":["corporate"],"actions":[]},
    {"code":"general_sales_manager","label":"General Sales Manager","department":"Sales","scopes":["rooftop","dealership"],"actions":[]},
    {"code":"sales_manager","label":"Sales Manager","department":"Sales","scopes":["rooftop","dealership"],"actions":[]},
    {"code":"sales_associate","label":"Sales Associate","department":"Sales","scopes":["rooftop","dealership"],"actions":[]},
    {"code":"sales_bdc","label":"Sales BDC","department":"Sales","scopes":["rooftop","dealership"],"actions":[]},
    {"code":"finance_director","label":"Finance Director","department":"Finance","scopes":["corporate"],"actions":[]},
    {"code":"finance_manager","label":"Finance Manager","department":"Finance","scopes":["rooftop","dealership"],"actions":[]},
    {"code":"office_manager","label":"Office Manager","department":"Accounting","scopes":["rooftop","dealership"],"actions":[]},
    {"code":"accounting_associate","label":"Accounting Associate","department":"Accounting","scopes":["rooftop","dealership"],"actions":[]},
    {"code":"fixed_operations_director","label":"Fixed Operations Director","department":"Fixed Operations","scopes":["corporate"],"actions":[]},
    {"code":"service_manager","label":"Service Manager","department":"Service","scopes":["rooftop","dealership"],"actions":[]},
    {"code":"service_writer","label":"Service Writer","department":"Service","scopes":["rooftop","dealership"],"actions":[]},
    {"code":"service_technician","label":"Service Technician","department":"Service","scopes":["rooftop","dealership"],"actions":[]},
    {"code":"service_bdc","label":"Service BDC","department":"Service","scopes":["rooftop","dealership"],"actions":[]},
    {"code":"parts_manager","label":"Parts Manager","department":"Parts","scopes":["rooftop","dealership"],"actions":[]},
    {"code":"parts_associate","label":"Parts Associate","department":"Parts","scopes":["rooftop","dealership"],"actions":[]},
    {"code":"detail_manager","label":"Detail Manager","department":"Detail","scopes":["rooftop","dealership"],"actions":[]},
    {"code":"detail_associate","label":"Detail Associate","department":"Detail","scopes":["rooftop","dealership"],"actions":[]},
    {"code":"cashier_associate","label":"Cashier Associate","department":"Cashiers","scopes":["rooftop","dealership"],"actions":[]},
    {"code":"inventory_manager","label":"Inventory Manager","department":"Inventory","scopes":["rooftop","dealership"],"actions":[]},
    {"code":"receptionist","label":"Receptionist","department":"Reception","scopes":["rooftop","dealership"],"actions":[]},
    {"code":"it_director","label":"IT Director","department":"IT","scopes":["corporate"],"actions":[]},
    {"code":"it","label":"IT","department":"IT","scopes":["corporate"],"actions":[]},
    {"code":"root","label":"Root","department":"Hub administration","scopes":["global"],"actions":["hub.access.view","hub.accounts.manage","hub.directory.sync","hub.grants.replace","hub.rooftops.create","hub.dealerships.create","hub.placements.manage","hub.google.create","hub.google.archive","hub.google.unarchive","hub.google.move","hub.entra.create","hub.entra.delete"]}
]') AS r(code text, label text, department text, scopes text[], actions text[]);
-- END generated by generate-actions.mjs

CREATE TABLE IF NOT EXISTS hub_roles (
    code text PRIMARY KEY CHECK (code ~ '^[a-z][a-z0-9_]*$'),
    label text NOT NULL CHECK (btrim(label) <> ''),
    department text NOT NULL CHECK (btrim(department) <> ''),
    builtin boolean NOT NULL DEFAULT false
);

CREATE TABLE IF NOT EXISTS hub_role_scopes (
    role text NOT NULL REFERENCES hub_roles(code),
    kind text NOT NULL REFERENCES hub_scope_kinds(kind),
    PRIMARY KEY (role, kind),
    CHECK (role <> 'root' OR kind = 'global')
);

CREATE TABLE IF NOT EXISTS hub_role_actions (
    role text NOT NULL REFERENCES hub_roles(code),
    action text NOT NULL REFERENCES hub_actions(code),
    PRIMARY KEY (role, action)
);

CREATE TABLE IF NOT EXISTS hub_grants (
    user_id uuid NOT NULL REFERENCES users(id),
    role text NOT NULL REFERENCES hub_roles(code),
    rooftop_id uuid REFERENCES hub_rooftops(id),
    dealership_id uuid REFERENCES hub_dealerships(id),
    scope_kind text NOT NULL REFERENCES hub_scope_kinds(kind),
    UNIQUE NULLS NOT DISTINCT (user_id, role, scope_kind, rooftop_id, dealership_id),
    CHECK (role <> 'root' OR scope_kind = 'global'),
    CHECK ((scope_kind = 'rooftop') = (rooftop_id IS NOT NULL)),
    CHECK ((scope_kind = 'dealership') = (dealership_id IS NOT NULL))
);

CREATE OR REPLACE VIEW hub_active_grants AS
SELECT g.user_id, g.role, g.scope_kind, g.rooftop_id, g.dealership_id
FROM hub_grants g
WHERE EXISTS (SELECT FROM hub_role_scopes s WHERE s.role = g.role AND s.kind = g.scope_kind);

CREATE OR REPLACE VIEW hub_granted_actions AS
SELECT DISTINCT g.user_id, g.scope_kind AS kind, COALESCE(g.rooftop_id, g.dealership_id) AS id, a.action
FROM hub_active_grants g
JOIN hub_role_actions a ON a.role = g.role;

CREATE OR REPLACE VIEW hub_effective_actions AS
SELECT DISTINCT g.user_id, resource.kind, resource.id, g.action
FROM hub_granted_actions g
JOIN (
    SELECT kind, NULL::uuid AS id, NULL::uuid AS rooftop_id FROM hub_scope_kinds WHERE NOT requires_id
    UNION ALL SELECT 'rooftop', id, id FROM hub_rooftops
    UNION ALL SELECT 'dealership', id, rooftop_id FROM hub_dealerships
) resource ON g.kind = 'global'
           OR (g.kind = 'corporate' AND resource.kind <> 'global')
           OR (g.kind = 'rooftop' AND g.id = resource.rooftop_id)
           OR (g.kind = 'dealership' AND resource.kind = 'dealership' AND g.id = resource.id);

INSERT INTO hub_roles (code, label, department, builtin)
SELECT code, label, department, true FROM hub_catalog_roles
ON CONFLICT (code) DO UPDATE SET label = excluded.label, department = excluded.department, builtin = true
WHERE NOT hub_roles.builtin OR (hub_roles.label, hub_roles.department) <> (excluded.label, excluded.department);

DELETE FROM hub_role_actions a USING hub_roles r
WHERE r.builtin AND a.role = r.code
  AND NOT EXISTS (SELECT FROM hub_catalog_roles c WHERE c.code = a.role AND a.action = ANY(c.actions));

INSERT INTO hub_role_actions (role, action)
SELECT code, unnest(actions) FROM hub_catalog_roles
ON CONFLICT DO NOTHING;

WITH removed AS (
    DELETE FROM hub_role_scopes s USING hub_roles r
    WHERE r.builtin AND s.role = r.code
      AND NOT EXISTS (SELECT FROM hub_catalog_roles c WHERE c.code = s.role AND s.kind = ANY(c.scopes))
    RETURNING s.role, s.kind
), added AS (
    INSERT INTO hub_role_scopes (role, kind)
    SELECT code, unnest(scopes) FROM hub_catalog_roles
    ON CONFLICT DO NOTHING
    RETURNING role, kind
)
UPDATE users SET grant_revision = grant_revision + 1
WHERE id IN (
    SELECT user_id FROM hub_grants
    WHERE (role, scope_kind) IN (SELECT * FROM removed UNION ALL SELECT * FROM added)
);

CREATE TABLE IF NOT EXISTS directory_state (
    id integer PRIMARY KEY DEFAULT 1 CHECK (id = 1),
    next_due_at timestamptz NOT NULL DEFAULT clock_timestamp(),
    google_customer_id text CHECK (google_customer_id ~ '\S'),
    entra_tenant_id uuid,
    CHECK ((google_customer_id IS NULL) = (entra_tenant_id IS NULL))
);
INSERT INTO directory_state DEFAULT VALUES ON CONFLICT (id) DO NOTHING;

CREATE OR REPLACE FUNCTION valid_directory_counts(data jsonb) RETURNS boolean
LANGUAGE sql IMMUTABLE STRICT PARALLEL SAFE
RETURN CASE WHEN jsonb_typeof(data) = 'object' THEN (
    SELECT count(*) = 6 AND bool_and(
        key IN ('google','entra','usersCreated','autoLinked','newlyMissing','reviewUsers')
        AND jsonb_typeof(value) = 'number' AND value::text ~ '^[0-9]+$')
    FROM jsonb_each(data)
) ELSE false END;

CREATE TABLE IF NOT EXISTS directory_runs (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    trigger text NOT NULL CHECK (trigger IN ('daily', 'manual')),
    actor_id uuid REFERENCES users(id),
    queued_at timestamptz NOT NULL DEFAULT clock_timestamp(),
    started_at timestamptz,
    finished_at timestamptz,
    error_code text CHECK (error_code IN (
        'configuration', 'google', 'entra', 'invalid_data', 'limit', 'timeout', 'database', 'shutdown'
    )),
    counts jsonb CHECK (valid_directory_counts(counts)),
    CHECK ((trigger = 'manual') = (actor_id IS NOT NULL)),
    CHECK (started_at >= queued_at AND finished_at >= COALESCE(started_at, queued_at)),
    CHECK ((finished_at IS NULL AND error_code IS NULL AND counts IS NULL)
        OR (finished_at IS NOT NULL AND error_code IS NOT NULL AND counts IS NULL
            AND (started_at IS NOT NULL OR error_code = 'timeout'))
        OR (finished_at IS NOT NULL AND started_at IS NOT NULL AND counts IS NOT NULL AND error_code IS NULL))
);
CREATE UNIQUE INDEX IF NOT EXISTS directory_unfinished ON directory_runs ((1)) WHERE finished_at IS NULL;

CREATE TABLE IF NOT EXISTS account_separations (
    low_id uuid REFERENCES user_accounts(id),
    high_id uuid REFERENCES user_accounts(id),
    PRIMARY KEY (low_id, high_id),
    CHECK (low_id < high_id)
);

CREATE TABLE IF NOT EXISTS account_events (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    occurred_at timestamptz NOT NULL DEFAULT clock_timestamp(),
    kind text NOT NULL CHECK (kind IN ('discovered','autoLinked','linked','split','separated','missing','returned')),
    account_id uuid NOT NULL REFERENCES user_accounts(id),
    other_account_id uuid REFERENCES user_accounts(id),
    from_user_id uuid REFERENCES users(id),
    to_user_id uuid REFERENCES users(id),
    actor_id uuid REFERENCES users(id),
    run_id uuid REFERENCES directory_runs(id),
    CHECK (account_id <> other_account_id AND from_user_id <> to_user_id),
    CHECK ((actor_id IS NULL) <> (run_id IS NULL)),
    CHECK (kind <> 'discovered' OR actor_id = to_user_id),
    CHECK (kind = 'discovered' OR (kind IN ('linked','split','separated')) = (actor_id IS NOT NULL)),
    CHECK ((kind IN ('autoLinked','linked','separated')) = (other_account_id IS NOT NULL)),
    CHECK ((kind IN ('linked','split')) = (from_user_id IS NOT NULL)),
    CHECK ((kind IN ('discovered','autoLinked','linked','split')) = (to_user_id IS NOT NULL))
);
CREATE INDEX IF NOT EXISTS account_events_account ON account_events (account_id, occurred_at DESC, id DESC);
CREATE INDEX IF NOT EXISTS account_events_other ON account_events (other_account_id, occurred_at DESC, id DESC);

CREATE OR REPLACE FUNCTION comparison_value(input text) RETURNS text
LANGUAGE sql IMMUTABLE STRICT PARALLEL SAFE
RETURN nullif(lower(regexp_replace(input, '^\s+|\s+$', '', 'g')), '');

CREATE EXTENSION IF NOT EXISTS pg_trgm WITH SCHEMA public;
CREATE OR REPLACE FUNCTION directory_terms(display_name text, email text, upn text, aliases text[]) RETURNS text
LANGUAGE sql IMMUTABLE PARALLEL SAFE
RETURN lower(array_to_string(ARRAY[display_name, email, upn] || aliases, E'\n'));

CREATE INDEX IF NOT EXISTS users_by_name ON users (left(comparison_value(name), 256), id) WHERE retired_at IS NULL;
CREATE INDEX IF NOT EXISTS users_search ON users USING gin (lower(name) public.gin_trgm_ops) WHERE retired_at IS NULL;
CREATE INDEX IF NOT EXISTS account_search ON user_accounts USING gin (directory_terms(display_name,email,upn,aliases) public.gin_trgm_ops);
CREATE INDEX IF NOT EXISTS location_search ON account_locations USING gin (lower(location) public.gin_trgm_ops);

CREATE OR REPLACE FUNCTION comparison_keys(email text, upn text, aliases text[], display_name text)
RETURNS TABLE (value text, origins text[])
LANGUAGE sql IMMUTABLE PARALLEL SAFE
BEGIN ATOMIC
    WITH normalized AS (
        SELECT COALESCE(comparison_value(email), comparison_value(upn)) AS address,
               comparison_value(upn) AS principal,
               regexp_replace(comparison_value(display_name), '\s+', ' ', 'g') AS name
    )
    SELECT prefix || item, array_agg(DISTINCT origin ORDER BY origin)
    FROM normalized
    CROSS JOIN LATERAL (
        VALUES ('address:', address, 'exact'),
               ('address:', NULLIF(principal, address), 'upn'),
               ('local:', NULLIF(split_part(address, '@', 1), ''), 'localPart'),
               ('name:', CASE WHEN strpos(name, ' ') = 0 THEN name
                             ELSE split_part(name, ' ', 1) || ' ' || split_part(name, ' ', -1) END, 'name')
        UNION ALL
        SELECT 'address:', comparison_value(alias), 'alias' FROM unnest(aliases) alias
    ) keys(prefix, item, origin)
    WHERE item IS NOT NULL GROUP BY prefix, item;
END;

CREATE TABLE IF NOT EXISTS account_keys (
    account_id uuid NOT NULL REFERENCES user_accounts(id),
    value text NOT NULL,
    origins text[] NOT NULL
);
CREATE INDEX IF NOT EXISTS account_keys_by_account ON account_keys (account_id);
CREATE INDEX IF NOT EXISTS account_keys_by_value ON account_keys USING hash (value);

CREATE OR REPLACE FUNCTION index_account_keys() RETURNS trigger
LANGUAGE plpgsql AS $$
BEGIN
    IF TG_OP = 'UPDATE' THEN
        IF (OLD.email, OLD.upn, OLD.aliases, OLD.display_name)
            IS NOT DISTINCT FROM (NEW.email, NEW.upn, NEW.aliases, NEW.display_name) THEN
            RETURN NULL;
        END IF;
        DELETE FROM account_keys WHERE account_id = NEW.id;
    END IF;
    INSERT INTO account_keys SELECT NEW.id, k.* FROM comparison_keys(NEW.email, NEW.upn, NEW.aliases, NEW.display_name) k;
    RETURN NULL;
END $$;

CREATE OR REPLACE TRIGGER account_keys_changed
AFTER INSERT OR UPDATE OF email, upn, aliases, display_name ON user_accounts
FOR EACH ROW EXECUTE FUNCTION index_account_keys();

CREATE OR REPLACE FUNCTION account_candidate(source uuid, excluded uuid, extra uuid DEFAULT NULL) RETURNS uuid
LANGUAGE sql STABLE PARALLEL SAFE
RETURN (
    SELECT b.account_id FROM account_keys k
    JOIN account_keys b ON b.value = k.value
    WHERE k.account_id = source AND b.account_id <> source
      AND b.account_id IS DISTINCT FROM excluded AND b.account_id IS DISTINCT FROM extra
    LIMIT 1
);

CREATE OR REPLACE FUNCTION account_separated(a uuid, b uuid) RETURNS boolean
LANGUAGE sql STABLE PARALLEL SAFE
RETURN EXISTS (
    SELECT FROM account_separations WHERE low_id = LEAST(a, b) AND high_id = GREATEST(a, b)
);

CREATE OR REPLACE VIEW accounts_needing_review AS
SELECT id, user_id FROM user_accounts WHERE missing_since IS NOT NULL
UNION ALL
SELECT a.id, a.user_id FROM user_accounts a
WHERE a.missing_since IS NULL AND EXISTS (
    SELECT FROM account_keys k
    JOIN account_keys b ON b.value = k.value AND b.account_id <> k.account_id
    JOIN user_accounts other ON other.id = b.account_id
    WHERE k.account_id = a.id AND other.user_id <> a.user_id AND NOT account_separated(a.id, other.id)
);

CREATE OR REPLACE VIEW account_matches AS
SELECT a.id AS account_id, b.id AS other_account_id, array_remove(ARRAY[
    CASE WHEN m.exact THEN 'exact' END,
    CASE WHEN m.alias THEN 'alias' END,
    CASE WHEN m.upn THEN 'upn' END,
    CASE WHEN m.local_part THEN 'localPart' END,
    CASE WHEN m.same_name THEN 'name' END,
    CASE WHEN account_candidate(a.id, b.id) IS NOT NULL
           OR account_candidate(b.id, a.id) IS NOT NULL THEN 'multiple' END,
    'existingOwners',
    CASE WHEN a.provider = 'google' AND EXISTS (SELECT FROM hub_grants WHERE user_id = b.user_id) THEN 'grants' END,
    CASE WHEN m.exact AND (a.missing_since IS NOT NULL OR b.missing_since IS NOT NULL) THEN 'reusedAddress' END
], NULL) AS reasons
FROM user_accounts a
CROSS JOIN LATERAL (
    SELECT y.account_id,
           bool_or('exact' = ANY(x.origins) AND 'exact' = ANY(y.origins)) AS exact,
           bool_or('alias' = ANY(x.origins) OR 'alias' = ANY(y.origins)) AS alias,
           bool_or('upn' = ANY(x.origins) OR 'upn' = ANY(y.origins)) AS upn,
           bool_or('localPart' = ANY(x.origins)) AS local_part,
           bool_or('name' = ANY(x.origins)) AS same_name
    FROM account_keys x JOIN account_keys y ON y.value = x.value AND y.account_id <> a.id
    WHERE x.account_id = a.id
    GROUP BY y.account_id
) m
JOIN user_accounts b ON b.id = m.account_id
WHERE a.user_id <> b.user_id AND NOT account_separated(a.id, b.id);
