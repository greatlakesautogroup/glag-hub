package main

import (
	"fmt"
	"io"
	"net/http"
	"net/url"
	"reflect"
	"strings"
	"testing"
)

func TestEntraReader(t *testing.T) {
	sources := testDirectorySources(t)
	t.Run("all pages", func(t *testing.T) {
		fake := fakeDirectory(t, sources, func(w http.ResponseWriter, r *http.Request) {
			if r.Host != graphHost {
				io.WriteString(w, workspacePage)
				return
			}
			if r.URL.Query().Get("$skiptoken") == "" {
				query := url.Values{"$top": {"999"}, "$select": {"id,displayName,mail,userPrincipalName,proxyAddresses,userType,accountEnabled,officeLocation"}}
				if !reflect.DeepEqual(r.URL.Query(), query) {
					t.Errorf("unexpected Graph query %v", r.URL.Query())
				}
				fmt.Fprintf(w, `{"value":[%s,{"id":"00000000-0000-4000-8000-000000000002","userPrincipalName":"guest#EXT#@tenant.test","displayName":"Guest User","officeLocation":"Toyota","mail":"guest@external.test","proxyAddresses":["SMTP:primary@example.test","sMtP:alias@external.test","x500:other"],"userType":"Guest","accountEnabled":false}],"@odata.nextLink":%q}`, graphUser, graphContinuation)
				return
			}
			if "https://"+r.Host+r.RequestURI != graphContinuation {
				t.Error("changed Graph continuation")
			}
			fmt.Fprintf(w, `{"value":[%s,{"id":"00000000-0000-4000-8000-000000000003","displayName":" ","userPrincipalName":"third@tenant.test","mail":null,"userType":"Member","accountEnabled":true},{"id":"00000000-0000-4000-8000-000000000004","userPrincipalName":"fourth@tenant.test","mail":" ","userType":null,"accountEnabled":true}]}`, graphUser)
		})
		snapshot, err := readSnapshot(t.Context(), fake)
		mail := "guest@external.test"
		want := map[string]entraRecord{
			"aaaaaaaa-0000-4000-8000-000000000001": {"shared@example.test", "shared@example.test", "unknown", "active", nil, []string{}, ""},
			"00000000-0000-4000-8000-000000000002": {"Guest User", "guest#EXT#@tenant.test", "Guest", "disabled", &mail, []string{"primary@example.test", "alias@external.test"}, "Toyota"},
			"00000000-0000-4000-8000-000000000003": {"third@tenant.test", "third@tenant.test", "Member", "active", nil, []string{}, ""},
			"00000000-0000-4000-8000-000000000004": {"fourth@tenant.test", "fourth@tenant.test", "unknown", "active", nil, []string{}, ""},
		}
		if err != nil || snapshot.EntraTenantID != readerTenant || !reflect.DeepEqual(snapshot.Entra, want) {
			t.Fatalf("Entra = %+v, %v", snapshot, err)
		}
	})
	invalid := map[string]string{
		"empty":           `{"value":[]}`,
		"missing":         `{}`,
		"null":            `{"value":[null]}`,
		"conflicting IDs": `{"value":[` + graphUser + "," + strings.Replace(graphUser, "true", "false", 1) + `]}`,
		"malformed ID":    strings.Replace(graphPage, "AAAAAaaa", "bad", 1),
		"blank UPN":       strings.Replace(graphPage, "shared@example.test", " ", 1),
		"unknown type":    strings.Replace(graphPage, "true", `true,"userType":"other"`, 1),
		"missing enabled": strings.Replace(graphPage, "accountEnabled", "unknown", 1),
		"null enabled":    strings.Replace(graphPage, "true", "null", 1),
		"cursor loop":     `{"value":[` + graphUser + `],"@odata.nextLink":"` + graphContinuation + `"}`,
	}
	for name, next := range map[string]string{
		"other origin": "https://other.example.test/v1.0/users",
		"http":         "http://graph.microsoft.com/v1.0/users",
		"port":         "https://graph.microsoft.com:8080/v1.0/users",
		"userinfo":     "https://user@graph.microsoft.com/v1.0/users",
		"fragment":     graphContinuation + "#foo",
		"path":         "https://graph.microsoft.com/v1.0/groups",
		"relative":     "/v1.0/users?foo",
		"malformed":    "https://%",
	} {
		invalid[name] = fmt.Sprintf(`{"value":[%s],"@odata.nextLink":%q}`, graphUser, next)
	}
	for name, body := range invalid {
		t.Run(name, func(t *testing.T) {
			fake := fakeDirectory(t, sources, func(w http.ResponseWriter, r *http.Request) {
				if r.Host == graphHost {
					io.WriteString(w, body)
					return
				}
				io.WriteString(w, workspacePage)
			})
			requireSourceFailure(t, t.Context(), fake, invalidDirectoryData)
		})
	}
}
