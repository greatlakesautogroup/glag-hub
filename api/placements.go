package main

import (
	"context"
	"encoding/json"
	"errors"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

const (
	errPlacement        conflict = "placement_changed"
	errDestinationTaken conflict = "destination_taken"
	errDomainChanged    conflict = "domain_changed"
	errProviderDenied   conflict = "provider_denied"
	errProviderRejected conflict = "provider_rejected"
	errDuplicateAccount conflict = "duplicate_account"
	errProtectedAccount conflict = "protected_account"
	errUnconfirmed      conflict = "unconfirmed"
	maxPathBytes                 = 1024
	maxOfficeRunes               = 128
	maxDomainBytes               = 253
)

type placement struct {
	DealershipID string `json:"dealershipId"`
	Revision     int    `json:"revision"`
	GooglePath   string `json:"googlePath"`
	EntraOffice  string `json:"entraOffice"`
}

type observedPair struct {
	GooglePath  string `json:"googlePath"`
	EntraOffice string `json:"entraOffice"`
	Users       int    `json:"users"`
}

type placementOptions struct {
	ActorID userID         `json:"actorId"`
	Google  []string       `json:"google"`
	Entra   []string       `json:"entra"`
	Pairs   []observedPair `json:"pairs"`
}

const (
	maxPlacementOptions = 500
	maxPlacementPairs   = 100
)

func (db postgres) placementOptions(ctx context.Context, token string) (placementOptions, error) {
	return adminRead(ctx, db, token, []action{actionHubAccessView, actionHubPlacementsManage}, func(tx pgx.Tx, actor userID) (placementOptions, error) {
		options := placementOptions{ActorID: actor}
		err := tx.QueryRow(ctx, `
			WITH observed AS (
				SELECT a.user_id, a.provider, a.state, a.user_type, l.location
				FROM user_accounts a LEFT JOIN account_locations l ON l.account_id=a.id
				WHERE a.missing_since IS NULL
			), linked AS (
				SELECT user_id, min(location) FILTER (WHERE provider='google') AS path,
					min(location) FILTER (WHERE provider='entra') AS office
				FROM observed WHERE state='active' AND (provider='google' OR user_type='Member')
				GROUP BY user_id HAVING count(*)=2 AND count(DISTINCT provider)=2
			)
			SELECT ARRAY(SELECT DISTINCT location FROM observed
				WHERE provider='google' AND location<>'/' AND octet_length(location)<=$3 ORDER BY location LIMIT $1),
				ARRAY(SELECT DISTINCT location FROM observed
				WHERE provider='entra' AND char_length(location)<=$4 ORDER BY location LIMIT $1),
				ARRAY(SELECT ROW(path, office, count(*)) FROM linked
				WHERE path<>'/' AND octet_length(path)<=$3 AND char_length(office)<=$4
				GROUP BY path,office ORDER BY count(*) DESC,path,office LIMIT $2)`,
			maxPlacementOptions, maxPlacementPairs, maxPathBytes, maxOfficeRunes).
			Scan(&options.Google, &options.Entra, &options.Pairs)
		return options, err
	})
}

func cleanText(value string) bool {
	return strings.TrimSpace(value) == value && strings.IndexFunc(value, unicode.IsControl) < 0
}

func validPath(path string) bool {
	if len(path) > maxPathBytes || !strings.HasPrefix(path, "/") {
		return false
	}
	for segment := range strings.SplitSeq(path[1:], "/") {
		if segment == "" || segment == "." || segment == ".." || !cleanText(segment) {
			return false
		}
	}
	return true
}

func (h hub) setPlacement(ctx context.Context, actor writeActor, fields jsonFields) (any, error) {
	revision, ok := readRevision(fields["revision"])
	p := placement{DealershipID: readID(fields["dealershipId"]), Revision: revision}
	if len(fields) != 5 || !ok || p.DealershipID == "" ||
		json.Unmarshal(fields["googlePath"], &p.GooglePath) != nil || json.Unmarshal(fields["entraOffice"], &p.EntraOffice) != nil ||
		p.GooglePath != "" && !validPath(p.GooglePath) || !cleanText(p.EntraOffice) || utf8.RuneCountInString(p.EntraOffice) > maxOfficeRunes {
		return nil, errInvalidRequest
	}
	return h.store.setPlacement(ctx, actor, p)
}

func (db postgres) setPlacement(ctx context.Context, actor writeActor, p placement) (placement, error) {
	return adminWrite(ctx, db, actor, []action{actionHubAccessView, actionHubPlacementsManage}, func(tx pgx.Tx) (placement, error) {
		err := tx.QueryRow(ctx, `
			INSERT INTO store_placements (dealership_id,revision,google_path,entra_office,changed_by)
			SELECT id, $2::int+1, NULLIF($3,''), NULLIF($4,''), $5 FROM hub_dealerships
			WHERE id=$1 AND ($2=0 OR EXISTS (SELECT FROM store_placements WHERE dealership_id=$1 AND revision=$2))
			ON CONFLICT (dealership_id) DO UPDATE SET revision=excluded.revision,
				google_path=excluded.google_path, entra_office=excluded.entra_office,
				changed_by=excluded.changed_by, changed_at=clock_timestamp()
			WHERE store_placements.revision=$2 RETURNING revision`,
			p.DealershipID, p.Revision, p.GooglePath, p.EntraOffice, actor.expectedID).Scan(&p.Revision)
		if errors.Is(err, pgx.ErrNoRows) {
			return placement{}, errPlacement
		}
		if failure, ok := errors.AsType[*pgconn.PgError](err); ok && failure.Code == "23505" {
			return placement{}, errDestinationTaken
		}
		return p, err
	})
}

type storeTarget struct {
	id       string
	revision int
}

func readStore(fields jsonFields) (storeTarget, bool) {
	id := readID(fields["dealershipId"])
	revision, ok := readRevision(fields["placementRevision"])
	return storeTarget{id, revision}, ok && revision > 0 && id != ""
}

func (s storeTarget) destination(ctx context.Context, tx pgx.Tx, provider string) (string, error) {
	var value *string
	err := tx.QueryRow(ctx, `SELECT CASE $3::text WHEN 'google' THEN google_path WHEN 'entra' THEN entra_office END
		FROM store_placements WHERE dealership_id=$1 AND revision=$2 FOR SHARE`, s.id, s.revision, provider).Scan(&value)
	if errors.Is(err, pgx.ErrNoRows) || err == nil && value == nil {
		return "", errPlacement
	}
	if err != nil {
		return "", err
	}
	return *value, nil
}

var accountName = regexp.MustCompile(`^[a-z0-9]+([._-][a-z0-9]+)*$`)
var domainName = regexp.MustCompile(`^([a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?\.)+[a-z]{2,63}$`)
var temporaryPassword = regexp.MustCompile(`^[!-~]{12,100}$`)

type newAccount struct {
	provider, domain, username, givenName, familyName, password string
	store                                                       storeTarget
}

func (h hub) createAccount(ctx context.Context, actor writeActor, fields jsonFields) (any, error) {
	store, ok := readStore(fields)
	a := newAccount{
		provider: readString(fields["provider"]), domain: readString(fields["domain"]),
		username:  strings.ToLower(strings.TrimSpace(readString(fields["username"]))),
		givenName: locationName(fields["givenName"]), familyName: locationName(fields["familyName"]),
		password: readString(fields["password"]), store: store,
	}
	if len(fields) != 9 || !ok || (a.provider != "google" && a.provider != "entra") ||
		a.givenName == "" || a.familyName == "" || !cleanText(a.givenName) || !cleanText(a.familyName) ||
		len(a.domain) > maxDomainBytes || !domainName.MatchString(a.domain) ||
		len(a.username) > 64 || !accountName.MatchString(a.username) || !temporaryPassword.MatchString(a.password) {
		return nil, errInvalidRequest
	}
	return h.store.createAccount(ctx, actor, a)
}

type accountChange struct {
	selection
	kind         string
	store        storeTarget
	confirmedUPN string
}

func (h hub) changeAccount(ctx context.Context, actor writeActor, fields jsonFields) (any, error) {
	target, ok := readVersion(fields)
	change := accountChange{selection: selection{accountID(readID(fields["accountId"])), target}, kind: readString(fields["kind"])}
	if !ok || change.AccountID == "" {
		return nil, errInvalidRequest
	}
	switch change.kind {
	case "move":
		change.store, ok = readStore(fields)
		if !ok || len(fields) != 8 {
			return nil, errInvalidRequest
		}
	case "delete":
		change.confirmedUPN = readString(fields["confirmedUpn"])
		if len(fields) != 7 || !directoryText(change.confirmedUPN) {
			return nil, errInvalidRequest
		}
	case "archive", "unarchive":
		if len(fields) != 6 {
			return nil, errInvalidRequest
		}
	default:
		return nil, errInvalidRequest
	}
	return h.store.changeAccount(ctx, actor, change)
}
