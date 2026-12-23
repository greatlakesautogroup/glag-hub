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

func TestWorkspaceReader(t *testing.T) {
	sources := testDirectorySources(t)
	t.Run("all pages", func(t *testing.T) {
		fake := fakeDirectory(t, sources, func(w http.ResponseWriter, r *http.Request) {
			if r.Host == graphHost {
				io.WriteString(w, graphPage)
				return
			}
			const cursor = "one +&/=%?"
			query := url.Values{
				"customer":   {readerCustomer},
				"maxResults": {"500"},
				"fields":     {"nextPageToken,users(id,customerId,primaryEmail,name/fullName,aliases,nonEditableAliases,suspended,archived,orgUnitPath)"},
			}
			switch r.URL.Query().Get("pageToken") {
			case "":
				fmt.Fprintf(w, `{"users":[%s,{"id":"g2","orgUnitPath":"/Stores/Findlay","customerId":"C01234567","primaryEmail":"n@example.test","name":{"fullName":"Name N."},"aliases":["a@one.test"],"nonEditableAliases":["b@two.test"],"suspended":true}],"nextPageToken":%q}`, workspaceUser, cursor)
			case cursor:
				query.Set("pageToken", cursor)
				fmt.Fprintf(w, `{"users":[%s,{"id":"g3","customerId":"C01234567","primaryEmail":"g3@two.test","name":{"fullName":" "},"suspended":true,"archived":true}]}`, workspaceUser)
			default:
				t.Error("unexpected page token")
			}
			if !reflect.DeepEqual(r.URL.Query(), query) {
				t.Errorf("unexpected Workspace query %v", r.URL.Query())
			}
		})
		snapshot, err := readSnapshot(t.Context(), fake)
		want := map[string]googleRecord{
			"0123": {"shared@example.test", "shared@example.test", "active", []string{}, ""},
			"g2":   {"Name N.", "n@example.test", "suspended", []string{"a@one.test", "b@two.test"}, "/Stores/Findlay"},
			"g3":   {"g3@two.test", "g3@two.test", "archived", []string{}, ""},
		}
		if err != nil || snapshot.GoogleCustomerID != readerCustomer || !reflect.DeepEqual(snapshot.Google, want) {
			t.Fatalf("Google = %+v, %v", snapshot, err)
		}
	})
	for name, body := range map[string]string{
		"conflict":          `{"users":[` + workspaceUser + "," + strings.Replace(workspaceUser, "false", "true", 1) + `]}`,
		"cursor loop":       `{"users":[` + workspaceUser + `],"nextPageToken":"repeat"}`,
		"invalid token":     `{"users":[` + workspaceUser + `],"nextPageToken":null}`,
		"wrong customer":    strings.Replace(workspacePage, readerCustomer, "other", 1),
		"blank subject":     strings.Replace(workspacePage, "0123", " ", 1),
		"blank email":       strings.Replace(workspacePage, "shared@example.test", "", 1),
		"bad suspension":    strings.Replace(workspacePage, "false", `"false"`, 1),
		"absent suspension": strings.Replace(workspacePage, "suspended", "unknown", 1),
		"bad archive":       strings.Replace(workspacePage, "false", `false,"archived":null`, 1),
		"empty":             `{"users":[]}`,
		"null":              `{"users":null}`,
		"invalid UTF8":      strings.Replace(workspacePage, "0123", "\xff", 1),
		"trailing data":     workspacePage + "{}",
		"truncated":         workspacePage[:len(workspacePage)-1],
	} {
		t.Run(name, func(t *testing.T) {
			fake := fakeDirectory(t, sources, func(w http.ResponseWriter, r *http.Request) { io.WriteString(w, body) })
			requireSourceFailure(t, t.Context(), fake, invalidDirectoryData)
		})
	}
	t.Run("redirect", func(t *testing.T) {
		fake := fakeDirectory(t, sources, func(w http.ResponseWriter, r *http.Request) {
			http.Redirect(w, r, "https://other.example.test", http.StatusFound)
		})
		requireSourceFailure(t, t.Context(), fake, googleFailure)
	})
	for name, body := range map[string]string{
		"account bytes":        strings.Replace(workspacePage, "0123", strings.Repeat("a", maxAccountBytes), 1),
		"combined alias limit": strings.Replace(workspacePage, "false", `false,"aliases":[`+strings.Repeat(`"a",`, maxAccountAliases-1)+`"a"],"nonEditableAliases":["b"]`, 1),
	} {
		t.Run(name, func(t *testing.T) {
			fake := fakeDirectory(t, sources, func(w http.ResponseWriter, r *http.Request) { io.WriteString(w, body) })
			requireSourceFailure(t, t.Context(), fake, directoryLimit)
		})
	}
}
