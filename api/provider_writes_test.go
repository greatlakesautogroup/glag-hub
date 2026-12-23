package main

import (
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"

	"golang.org/x/oauth2"
)

func TestSharedDirectoryCredentials(t *testing.T) {
	sources := testDirectorySources(t)
	const users = "https://www.googleapis.com/auth/admin.directory.user"
	const placement = users + " https://www.googleapis.com/auth/admin.directory.orgunit.readonly"
	const graph = "https://graph.microsoft.com/.default"
	for permission, scope := range map[action]string{
		actionHubGoogleCreate: placement, actionHubGoogleMove: placement,
		actionHubGoogleArchive: users, actionHubGoogleUnarchive: users,
		actionHubEntraCreate: graph, actionHubEntraDelete: graph,
	} {
		t.Run(string(permission), func(t *testing.T) {
			calls := 0
			sources.transport = tokenTransport(func(r *http.Request) (*http.Response, error) {
				defer r.Body.Close()
				calls++
				if r.Method != "POST" || r.URL.Scheme != "https" {
					t.Fatal("expected secure token request")
				}
				if scope == graph {
					if r.URL.String() != "https://login.microsoftonline.com/"+readerTenant+"/oauth2/v2.0/token" ||
						r.FormValue("client_id") != readerClient || r.FormValue("client_secret") != readerSecret ||
						r.FormValue("scope") != scope || r.FormValue("grant_type") != "client_credentials" {
						t.Fatal("wrong app or Graph permissions")
					}
					return sourceResponse(200, readerToken), nil
				}
				parts := strings.Split(r.FormValue("assertion"), ".")
				if r.URL.String() != "https://oauth2.googleapis.com/token" || len(parts) != 3 {
					t.Fatal("expected Google service account grant")
				}
				data, err := base64.RawURLEncoding.DecodeString(parts[1])
				var claims struct{ Iss, Aud, Sub, Scope string }
				if err != nil || json.Unmarshal(data, &claims) != nil || claims.Iss != "service@example.test" ||
					claims.Aud != r.URL.String() || claims.Sub != "" || claims.Scope != scope {
					t.Fatal("wrong service account or Google permissions")
				}
				return sourceResponse(200, readerToken), nil
			})
			session, err := sources.connect(t.Context(), permission)
			if err != nil || calls != 1 || session.customer != readerCustomer || session.token.AccessToken != "directory-token" {
				t.Fatal("expected a single token request", calls, err)
			}
		})
	}
	if _, err := readSnapshot(t.Context(), importSources(t, sources, false, false)); err != nil {
		t.Fatal("sync must retain read access with the same credentials", err)
	}
}

func TestProviderAuthenticationRefusals(t *testing.T) {
	if _, err := (directorySources{}).connect(t.Context(), actionHubGoogleCreate); err != errSyncUnavailable {
		t.Fatal(err)
	}
	sources := testDirectorySources(t)
	calls := 0
	sources.transport = tokenTransport(func(r *http.Request) (*http.Response, error) {
		defer r.Body.Close()
		calls++
		return sourceResponse(http.StatusForbidden, "private provider detail"), nil
	})
	if _, err := sources.connect(t.Context(), actionHubAccessView); err != errInvalidRequest || calls != 0 {
		t.Fatal(err, calls)
	}
	for _, permission := range []action{actionHubGoogleArchive, actionHubEntraDelete} {
		if _, err := sources.connect(t.Context(), permission); err != errProviderDenied {
			t.Fatal(permission, err)
		}
	}
	if calls != 2 {
		t.Fatal("authentication was retried", calls)
	}
}

func TestProviderPreflight(t *testing.T) {
	for _, tc := range []struct {
		name, response string
		call           func(providerSession) error
		want           error
	}{
		{"moved Google account", `{"id":"45","primaryEmail":"j.stone@example.test","customerId":"C01234567","orgUnitPath":"/Other","suspended":false}`, func(s providerSession) error {
			_, err := s.updateGoogle(t.Context(), observedAccount{"45", writeAddress, "active", writePath}, "archive", "")
			return err
		}, errStaleAccounts},
		{"changed Entra principal", `{"id":"` + fixtureEntra + `","userPrincipalName":"different@example.test","officeLocation":"Findlay Toyota","accountEnabled":true}`, func(s providerSession) error {
			return s.deleteEntra(t.Context(), observedAccount{fixtureEntra, writeAddress, "active", writeOffice})
		}, errStaleAccounts},
		{"changed Entra office", `{"id":"` + fixtureEntra + `","userPrincipalName":"j.stone@example.test","officeLocation":"Other","accountEnabled":true}`, func(s providerSession) error {
			return s.deleteEntra(t.Context(), observedAccount{fixtureEntra, writeAddress, "active", writeOffice})
		}, errStaleAccounts},
		{"wrong Google unit", `{"orgUnitPath":"/Other"}`, func(s providerSession) error {
			_, err := s.create(t.Context(), newAccount{provider: "google"}, writePath)
			return err
		}, errPlacement},
	} {
		t.Run(tc.name, func(t *testing.T) {
			transport := tokenTransport(func(r *http.Request) (*http.Response, error) {
				if r.Method != "GET" {
					t.Fatalf("unexpected %s", r.Method)
				}
				return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(tc.response))}, nil
			})
			s := providerSession{&oauth2.Token{AccessToken: "test"}, transport, readerCustomer}
			if err := tc.call(s); err != tc.want {
				t.Fatal(err)
			}
		})
	}
}

func TestProviderConfirmation(t *testing.T) {
	const current = `{"id":"45","customerId":"C01234567","primaryEmail":"j.stone@example.test","orgUnitPath":"/Stores/Findlay Toyota","suspended":false,"archived":true}`
	const graph = `{"id":"` + fixtureEntra + `","userPrincipalName":"j.stone@example.test","officeLocation":"Findlay Toyota","accountEnabled":true}`
	active := strings.Replace(current, `"archived":true`, `"archived":false`, 1)
	for _, tc := range []struct{ name, kind, response string }{
		{"unconfirmed unarchive", "unarchive", strings.Replace(current, `,"archived":true`, "", 1)},
		{"archival unchanged", "unarchive", current},
		{"unknown location", "unarchive", strings.Replace(active, writePath, "/Other", 1)},
		{"unknown state", "google", strings.Replace(active, `"suspended":false`, `"suspended":null`, 1)},
		{"archived creation", "google", current},
		{"wrong unit", "google", strings.Replace(active, writePath, "/Other", 1)},
		{"disabled creation", "entra", strings.Replace(graph, "true", "false", 1)},
		{"wrong office", "entra", strings.Replace(graph, writeOffice, "Other", 1)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			mutations := 0
			transport := tokenTransport(func(r *http.Request) (*http.Response, error) {
				status, response := 200, tc.response
				switch {
				case r.Method == "GET" && tc.kind == "unarchive":
					response = current
				case r.Method == "GET":
					response = `{"orgUnitPath":"/Stores/Findlay Toyota"}`
				default:
					mutations++
					r.Body.Close()
					if tc.kind == "entra" {
						status = 201
					}
				}
				return &http.Response{StatusCode: status, Body: io.NopCloser(strings.NewReader(response))}, nil
			})
			s := providerSession{&oauth2.Token{AccessToken: "test"}, transport, readerCustomer}
			var err error
			if tc.kind == "unarchive" {
				_, err = s.updateGoogle(t.Context(), observedAccount{"45", writeAddress, "archived", writePath}, tc.kind, "")
			} else {
				location := map[string]string{"google": writePath, "entra": writeOffice}
				_, err = s.create(t.Context(), newAccount{provider: tc.kind, domain: "example.test", username: "j.stone"}, location[tc.kind])
			}
			if err != errUnconfirmed || mutations != 1 {
				t.Fatal(err, mutations)
			}
		})
	}
}
