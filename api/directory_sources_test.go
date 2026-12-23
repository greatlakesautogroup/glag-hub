package main

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"testing/synctest"
	"time"
)

const (
	readerCustomer    = "C01234567"
	readerTenant      = "aaaaaaaa-1234-4321-9999-000000000001"
	readerClient      = "11111111-1234-4321-9999-000000000002"
	readerSecret      = "client+&=secret "
	workspaceUser     = `{"id":"0123","customerId":"C01234567","primaryEmail":"shared@example.test","suspended":false}`
	workspacePage     = `{"users":[` + workspaceUser + `]}`
	graphUser         = `{"id":"AAAAAaaa-0000-4000-8000-000000000001","userPrincipalName":"shared@example.test","accountEnabled":true}`
	graphPage         = `{"value":[` + graphUser + `]}`
	graphContinuation = "https://graph.microsoft.com/v1.0/users?$skiptoken=one%2Ftwo%2Bthree&$top=999"
	readerToken       = `{"access_token":"directory-token","token_type":"Bearer","expires_in":3600}`
)

func serviceAccountJSON(t *testing.T, email string) string {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	encoded, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	account, err := json.MarshalIndent(map[string]string{
		"type":         "service_account",
		"client_email": email,
		"private_key":  string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: encoded})),
		"token_uri":    "https://oauth2.googleapis.com/token",
	}, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	return string(account)
}

func testDirectorySources(t *testing.T) directorySources {
	t.Helper()
	t.Setenv("DIRECTORY_SYNC_ENABLED", "true")
	t.Setenv("GOOGLE_CUSTOMER_ID", readerCustomer)
	t.Setenv("GOOGLE_SERVICE_ACCOUNT_JSON", serviceAccountJSON(t, "service@example.test"))
	t.Setenv("ENTRA_TENANT_ID", strings.ToUpper(readerTenant))
	t.Setenv("ENTRA_CLIENT_ID", readerClient)
	t.Setenv("ENTRA_CLIENT_SECRET", readerSecret+"\r\n")
	mode, sources := configuredDirectory()
	if mode != syncEnabled {
		t.Fatal("expected valid directory environment")
	}
	return sources
}

func fakeDirectory(t *testing.T, sources directorySources, users http.HandlerFunc) directorySources {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.Host + r.URL.Path {
		case "oauth2.googleapis.com/token":
			if r.Method != "POST" || r.FormValue("grant_type") != "urn:ietf:params:oauth:grant-type:jwt-bearer" {
				t.Error("expected service account grant")
			}
			parts := strings.Split(r.FormValue("assertion"), ".")
			if len(parts) != 3 {
				t.Error("missing service account assertion")
				return
			}
			body, err := base64.RawURLEncoding.DecodeString(parts[1])
			var claims struct{ Iss, Aud, Scope, Sub string }
			if err != nil || json.Unmarshal(body, &claims) != nil || claims.Iss != "service@example.test" ||
				claims.Aud != "https://oauth2.googleapis.com/token" || claims.Sub != "" ||
				claims.Scope != "https://www.googleapis.com/auth/admin.directory.user.readonly" {
				t.Error("wrong service account assertion")
			}
			io.WriteString(w, readerToken)
		case "login.microsoftonline.com/" + readerTenant + "/oauth2/v2.0/token":
			if r.Method != "POST" || r.FormValue("grant_type") != "client_credentials" ||
				r.FormValue("scope") != "https://graph.microsoft.com/.default" ||
				r.FormValue("client_id") != readerClient || r.FormValue("client_secret") != readerSecret {
				t.Error("wrong Entra client credential grant")
			}
			io.WriteString(w, readerToken)
		case "admin.googleapis.com/admin/directory/v1/users", "graph.microsoft.com/v1.0/users":
			if r.Method != "GET" || r.Header.Get("Authorization") != "Bearer directory-token" {
				t.Error("expected authorized GET")
			}
			users(w, r)
		default:
			t.Error("unexpected provider request")
			w.WriteHeader(http.StatusForbidden)
		}
	}))
	t.Cleanup(server.Close)
	sources.transport = tokenTransport(func(req *http.Request) (*http.Response, error) {
		if req.URL.Scheme != "https" {
			t.Error("insecure request")
		}
		local := req.Clone(req.Context())
		local.URL.Scheme = "http"
		local.URL.Host = server.Listener.Addr().String()
		return http.DefaultTransport.RoundTrip(local)
	})
	return sources
}

func requireSourceFailure(t *testing.T, ctx context.Context, sources directorySources, want directoryFailure) {
	t.Helper()
	snapshot, err := readSnapshot(ctx, sources)
	if err != want || !reflect.DeepEqual(snapshot, directorySnapshot{}) {
		t.Fatalf("snapshot after failure = %+v, %v, want empty and %v", snapshot, err, want)
	}
}

func sourceResponse(status int, body string) *http.Response {
	return &http.Response{StatusCode: status, Header: http.Header{"Content-Type": {"application/json"}}, Body: io.NopCloser(strings.NewReader(body))}
}

func TestDirectorySources(t *testing.T) {
	sources := testDirectorySources(t)
	t.Run("invalid configuration", func(t *testing.T) {
		google := os.Getenv("GOOGLE_SERVICE_ACCOUNT_JSON")
		for _, c := range []struct{ key, value string }{
			{"GOOGLE_CUSTOMER_ID", ""},
			{"GOOGLE_CUSTOMER_ID", "my_customer"},
			{"ENTRA_TENANT_ID", "../other"},
			{"ENTRA_CLIENT_ID", ""},
			{"ENTRA_CLIENT_ID", "invalid"},
			{"ENTRA_CLIENT_SECRET", ""},
			{"ENTRA_CLIENT_SECRET", " \r\n"},
			{"GOOGLE_SERVICE_ACCOUNT_JSON", ""},
			{"GOOGLE_SERVICE_ACCOUNT_JSON", `{"type":"authorized_user"}`},
			{"GOOGLE_SERVICE_ACCOUNT_JSON", `{"type":"service_account","client_email":"a@b.test","private_key":"private"}`},
			{"GOOGLE_SERVICE_ACCOUNT_JSON", strings.Replace(google, "oauth2.googleapis.com", "other.example.test", 1)},
		} {
			t.Run(c.key, func(t *testing.T) {
				t.Setenv(c.key, c.value)
				mode, invalid := configuredDirectory()
				if mode != syncConfiguration || invalid != (directorySources{}) {
					t.Fatal("expected configuration failure without any active credentials")
				}
			})
		}
		requireSourceFailure(t, t.Context(), directorySources{}, directoryConfiguration)
	})
	t.Run("credential bounds", func(t *testing.T) {
		google := os.Getenv("GOOGLE_SERVICE_ACCOUNT_JSON")
		padded := google + strings.Repeat(" ", maxGoogleCredentials-len(google))
		if _, err := workspaceCredential(padded); err != nil {
			t.Fatal(err)
		}
		for _, invalid := range []string{padded + " ", strings.Replace(google, "service@", "\xff@", 1)} {
			if _, err := workspaceCredential(invalid); err != directoryConfiguration {
				t.Fatal("accepted invalid Google credential")
			}
		}
		secret := strings.Repeat("s", maxEntraSecret)
		if _, err := graphCredential(readerTenant, readerClient, secret); err != nil {
			t.Fatal(err)
		}
		for _, invalid := range []string{secret + "s", "\xff", "a\x00b"} {
			if _, err := graphCredential(readerTenant, readerClient, invalid); err != directoryConfiguration {
				t.Fatal("accepted invalid Entra credential")
			}
		}
	})
	t.Run("cancelled", func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		fake := sources
		fake.transport = tokenTransport(func(*http.Request) (*http.Response, error) {
			t.Fatal("request after cancellation")
			return nil, ctx.Err()
		})
		requireSourceFailure(t, ctx, fake, directoryShutdown)
	})
	t.Run("retry bounds", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			start := time.Now()
			calls := 0
			transport := tokenTransport(func(r *http.Request) (*http.Response, error) {
				calls++
				deadline, ok := r.Context().Deadline()
				if !ok || time.Until(deadline) != 20*time.Second {
					t.Error("missing attempt deadline")
				}
				return nil, io.ErrUnexpectedEOF
			})
			req, _ := http.NewRequest("GET", "https://graph.microsoft.com/v1.0/users", nil)
			_, _, err := providerRequest(t.Context(), transport, req, entraFailure, maxPageBytes)
			if err != entraFailure || calls != 3 || time.Since(start) != 3*time.Second {
				t.Fatalf("retry = %v after %d attempts and %v", err, calls, time.Since(start))
			}
			resp := sourceResponse(429, "")
			resp.Header.Set("Retry-After", time.Now().Add(47*time.Second).UTC().Format(http.TimeFormat))
			if delay := providerDelay(resp, 1); delay != 47*time.Second {
				t.Fatal(delay)
			}
		})
	})
	for _, c := range []struct {
		name     string
		status   int
		delay    string
		body     string
		want     directoryFailure
		attempts int
	}{
		{"token redirect", 307, "", "provider-secret", googleFailure, 1},
		{"invalid credentials", 401, "", "provider-secret", googleFailure, 1},
		{"invalid token", 200, "", `{"access_token":""}`, googleFailure, 1},
		{"oversize token", 200, "", readerToken + strings.Repeat(" ", maxTokenBytes), directoryLimit, 1},
		{"throttled", 429, "0", "provider-secret", googleFailure, 3},
		{"overlong delay", 503, "61", "provider-secret", googleFailure, 1},
		{"overflow delay", 429, strings.Repeat("9", 32), "provider-secret", googleFailure, 1},
		{"insufficient remaining time", 429, "20", "provider-secret", directoryTimeout, 1},
	} {
		t.Run(c.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()
			fake := sources
			calls := 0
			fake.transport = tokenTransport(func(req *http.Request) (*http.Response, error) {
				calls++
				if req.Method != "POST" || req.FormValue("assertion") == "" {
					t.Error("token body missing on retry")
				}
				resp := sourceResponse(c.status, c.body)
				resp.Header.Set("Retry-After", c.delay)
				resp.Header.Set("Location", "https://other.example.test/")
				return resp, nil
			})
			requireSourceFailure(t, ctx, fake, c.want)
			if calls != c.attempts {
				t.Fatal(calls)
			}
		})
	}
	t.Run("page retry preserves cursor", func(t *testing.T) {
		fake := sources
		calls := []string{}
		fake.transport = tokenTransport(func(req *http.Request) (*http.Response, error) {
			if req.Method == "POST" {
				return sourceResponse(200, readerToken), nil
			}
			if req.URL.Host == graphHost {
				return sourceResponse(200, graphPage), nil
			}
			calls = append(calls, req.URL.Query().Get("pageToken"))
			switch len(calls) {
			case 1:
				return sourceResponse(200, `{"users":[],"nextPageToken":"first"}`), nil
			case 2, 3:
				resp := sourceResponse([]int{2: 429, 3: 503}[len(calls)], "")
				resp.Header.Set("Retry-After", "0")
				return resp, nil
			default:
				return sourceResponse(200, workspacePage), nil
			}
		})
		snapshot, err := readSnapshot(t.Context(), fake)
		if err != nil || len(snapshot.Google) != 1 || len(snapshot.Entra) != 1 || !reflect.DeepEqual(calls, []string{"", "first", "first", "first"}) {
			t.Fatalf("page retries = %v, %v", calls, err)
		}
	})
	t.Run("permanent transport error", func(t *testing.T) {
		fake := sources
		calls := 0
		fake.transport = tokenTransport(func(*http.Request) (*http.Response, error) {
			calls++
			return nil, errors.New("transport with secret")
		})
		requireSourceFailure(t, t.Context(), fake, googleFailure)
		if calls != 1 {
			t.Fatal(calls)
		}
	})
	t.Run("page size", func(t *testing.T) {
		fake := sources
		fake.transport = tokenTransport(func(req *http.Request) (*http.Response, error) {
			if req.Method == "POST" {
				return sourceResponse(200, readerToken), nil
			}
			return sourceResponse(200, strings.Repeat(" ", maxPageBytes+1)), nil
		})
		requireSourceFailure(t, t.Context(), fake, directoryLimit)
	})
	t.Run("page count", func(t *testing.T) {
		fake := sources
		count := 0
		fake.transport = tokenTransport(func(req *http.Request) (*http.Response, error) {
			if req.Method == "POST" {
				return sourceResponse(200, readerToken), nil
			}
			count++
			return sourceResponse(200, fmt.Sprintf(`{"users":[],"nextPageToken":"%d"}`, count)), nil
		})
		requireSourceFailure(t, t.Context(), fake, directoryLimit)
		if count != maxSourcePages {
			t.Fatal(count)
		}
	})
	t.Run("cumulative source size", func(t *testing.T) {
		if maxSourceBytes != 256<<20 {
			t.Fatal(maxSourceBytes)
		}
		const first = `{"users":[],"nextPageToken":"last"}`
		const total = len(first) + len(workspacePage)
		fake := fakeDirectory(t, sources, func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Query().Get("pageToken") == "" {
				io.WriteString(w, first)
				return
			}
			io.WriteString(w, workspacePage)
		})
		if rows, err := readSource(t.Context(), fake.transport, fake.workspaceReader(), total); err != nil || len(rows) != 1 {
			t.Fatalf("at limit = %v, %v", rows, err)
		}
		if rows, err := readSource(t.Context(), fake.transport, fake.workspaceReader(), total-1); err != directoryLimit || rows != nil {
			t.Fatalf("one byte over = %v, %v", rows, err)
		}
	})
	t.Run("distinct accounts", func(t *testing.T) {
		records := make(map[string]googleRecord, maxSourceAccounts)
		for id := range maxSourceAccounts {
			records[strconv.Itoa(id)] = googleRecord{}
		}
		err := sources.workspaceReader().addRows(t.Context(), records, json.RawMessage("["+workspaceUser+"]"))
		if err != directoryLimit {
			t.Fatal(err)
		}
	})
	t.Run("terminal Entra page discards Google", func(t *testing.T) {
		fake := fakeDirectory(t, sources, func(w http.ResponseWriter, r *http.Request) {
			switch {
			case r.Host != graphHost:
				io.WriteString(w, workspacePage)
			case r.URL.Query().Get("$skiptoken") == "":
				fmt.Fprintf(w, `{"value":[%s],"@odata.nextLink":%q}`, graphUser, graphContinuation)
			default:
				http.Error(w, "provider-secret", http.StatusForbidden)
			}
		})
		requireSourceFailure(t, t.Context(), fake, entraFailure)
	})
}
