package main

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"golang.org/x/oauth2"
)

const (
	directoryURL   = "https://admin.googleapis.com/admin/directory/v1"
	workspaceUsers = directoryURL + "/users"
	graphUsers     = "https://" + graphHost + graphUsersPath
	writeTimeout   = 10 * time.Second
)

type providerSession struct {
	token     *oauth2.Token
	transport http.RoundTripper
	customer  string
}

func (s directorySources) connect(ctx context.Context, permission action) (providerSession, error) {
	if !s.configured() {
		return providerSession{}, errSyncUnavailable
	}
	httpClient := &http.Client{Transport: tokenTransport(func(req *http.Request) (*http.Response, error) {
		resp, data, err := providerAttempt(ctx, s.transport, req, maxTokenBytes)
		if err != nil || resp.StatusCode != http.StatusOK {
			return nil, errProviderDenied
		}
		resp.Body = io.NopCloser(bytes.NewReader(data))
		return resp, nil
	})}
	auth := context.WithValue(ctx, oauth2.HTTPClient, httpClient)
	var tokens oauth2.TokenSource
	switch permission {
	case actionHubGoogleCreate, actionHubGoogleMove, actionHubGoogleArchive, actionHubGoogleUnarchive:
		account := *s.workspace
		account.Scopes = []string{"https://www.googleapis.com/auth/admin.directory.user"}
		if permission == actionHubGoogleCreate || permission == actionHubGoogleMove {
			account.Scopes = append(account.Scopes, "https://www.googleapis.com/auth/admin.directory.orgunit.readonly")
		}
		tokens = account.TokenSource(auth)
	case actionHubEntraCreate, actionHubEntraDelete:
		tokens = s.entra.TokenSource(auth)
	default:
		return providerSession{}, errInvalidRequest
	}
	token, err := tokens.Token()
	if err != nil || !token.Valid() || !strings.EqualFold(token.Type(), "Bearer") {
		return providerSession{}, errProviderDenied
	}
	return providerSession{token, s.transport, s.googleCustomerID}, nil
}

func (s providerSession) send(ctx context.Context, method, path string, body any, status int, result any) error {
	var reader io.Reader
	if body != nil {
		data, err := json.Marshal(body)
		if err != nil || len(data) > maxAccountBytes {
			return errInvalidRequest
		}
		reader = bytes.NewReader(data)
	}
	req, err := http.NewRequestWithContext(ctx, method, path, reader)
	if err != nil {
		return errInvalidRequest
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	s.token.SetAuthHeader(req)
	resp, data, err := providerAttempt(ctx, s.transport, req, maxAccountBytes)
	if err != nil {
		return errUnconfirmed
	}
	switch resp.StatusCode {
	case http.StatusUnauthorized, http.StatusForbidden:
		return errProviderDenied
	case http.StatusConflict:
		return errDuplicateAccount
	case http.StatusBadRequest, http.StatusNotFound, http.StatusTooManyRequests, http.StatusUnprocessableEntity:
		return errProviderRejected
	}
	if resp.StatusCode != status || result != nil && json.Unmarshal(data, result) != nil {
		return errUnconfirmed
	}
	return nil
}

func (s providerSession) verifyUnit(ctx context.Context, path string) error {
	if !validPath(path) {
		return errPlacement
	}
	unit := directoryURL + "/customer/" + url.PathEscape(s.customer) + "/orgunits" + (&url.URL{Path: path}).EscapedPath()
	var row struct{ OrgUnitPath string }
	if err := s.send(ctx, http.MethodGet, unit, nil, http.StatusOK, &row); err != nil {
		return err
	}
	if row.OrgUnitPath != path {
		return errPlacement
	}
	return nil
}

func (s providerSession) create(ctx context.Context, a newAccount, location string) (string, error) {
	address := a.username + "@" + a.domain
	if a.provider == "google" {
		if err := s.verifyUnit(ctx, location); err != nil {
			return "", err
		}
		body := map[string]any{
			"name":         map[string]string{"givenName": a.givenName, "familyName": a.familyName},
			"primaryEmail": address, "orgUnitPath": location, "password": a.password, "changePasswordAtNextLogin": true,
		}
		var row workspaceResult
		if err := s.send(ctx, http.MethodPost, workspaceUsers, body, http.StatusOK, &row); err != nil {
			return "", err
		}
		if !directoryText(row.ID) || row.CustomerID != s.customer || !strings.EqualFold(row.PrimaryEmail, address) ||
			row.OrgUnitPath != location || row.state() != "active" {
			return "", errUnconfirmed
		}
		return row.ID, nil
	}
	body := map[string]any{
		"givenName": a.givenName, "surname": a.familyName, "displayName": a.givenName + " " + a.familyName,
		"userPrincipalName": address, "mailNickname": a.username, "officeLocation": location, "accountEnabled": true,
		"passwordProfile": map[string]any{"password": a.password, "forceChangePasswordNextSignIn": true},
	}
	var row struct {
		ID, UserPrincipalName, OfficeLocation string
		AccountEnabled                        *bool
	}
	if err := s.send(ctx, http.MethodPost, graphUsers, body, http.StatusCreated, &row); err != nil {
		return "", err
	}
	id := canonicalUUID(row.ID)
	if id == "" || !strings.EqualFold(row.UserPrincipalName, address) || row.OfficeLocation != location ||
		row.AccountEnabled != nil && !*row.AccountEnabled {
		return "", errUnconfirmed
	}
	return id, nil
}

type observedAccount struct {
	id, address, state, location string
}

func (s providerSession) deleteEntra(ctx context.Context, expected observedAccount) error {
	if canonicalUUID(expected.id) == "" {
		return errInvalidRequest
	}
	path := graphUsers + "/" + expected.id
	var current struct {
		ID, UserPrincipalName, OfficeLocation string
		AccountEnabled                        *bool
	}
	if err := s.send(ctx, http.MethodGet, path+"?$select=id,userPrincipalName,officeLocation,accountEnabled", nil, http.StatusOK, &current); err != nil {
		return err
	}
	if canonicalUUID(current.ID) != expected.id || !strings.EqualFold(expected.address, current.UserPrincipalName) ||
		strings.TrimSpace(current.OfficeLocation) != expected.location ||
		current.AccountEnabled == nil || *current.AccountEnabled != (expected.state == "active") {
		return errStaleAccounts
	}
	return s.send(ctx, http.MethodDelete, path, nil, http.StatusNoContent, nil)
}

func (s providerSession) updateGoogle(ctx context.Context, expected observedAccount, kind, location string) (string, error) {
	id, address := expected.id, expected.address
	if !directoryText(id) || id == "." || id == ".." || strings.ContainsAny(id, "/@") {
		return "", errInvalidRequest
	}
	path := workspaceUsers + "/" + url.PathEscape(id)
	var row workspaceResult
	if err := s.send(ctx, http.MethodGet, path, nil, http.StatusOK, &row); err != nil {
		return "", err
	}
	if row.ID != id || row.CustomerID != s.customer || !strings.EqualFold(row.PrimaryEmail, address) ||
		row.OrgUnitPath != expected.location || row.state() != expected.state || (expected.state == "archived") != (kind == "unarchive") {
		return "", errStaleAccounts
	}
	var body any
	switch kind {
	case "move":
		if err := s.verifyUnit(ctx, location); err != nil {
			return "", err
		}
		body = map[string]string{"orgUnitPath": location}
	case "archive", "unarchive":
		body = map[string]bool{"archived": kind == "archive"}
	default:
		return "", errInvalidRequest
	}
	var saved workspaceResult
	if err := s.send(ctx, http.MethodPut, path, body, http.StatusOK, &saved); err != nil {
		return "", err
	}
	state := saved.state()
	if saved.ID != id || saved.CustomerID != s.customer || !strings.EqualFold(saved.PrimaryEmail, address) ||
		state == "" || (state == "archived") != (kind == "archive") || kind == "unarchive" && saved.Archived == nil ||
		kind == "move" && (saved.OrgUnitPath != location || state != expected.state) ||
		kind != "move" && saved.OrgUnitPath != expected.location {
		return "", errUnconfirmed
	}
	return state, nil
}
