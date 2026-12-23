//go:build browser

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"sync/atomic"
	"testing"
	"time"
)

type browserLogin struct{ stubGoogle }

func (browserLogin) loginURL(verifier, _ string) string {
	return callbackPath + "?code=ok&state=" + binding("state", verifier)
}

func TestDirectoryBrowser(t *testing.T) {
	if _, err := os.Stat("../web/dist/index.html"); err != nil {
		t.Fatal(err)
	}
	const honda = "/Stores/Findlay Honda"
	const googlePath = workspaceUsers + "/78945"
	const graphPath = graphUsers + "/" + fixtureEntra
	workspace := func(path string, archived bool) workspaceResult {
		flag, _ := json.Marshal(archived)
		return workspaceResult{ID: "78945", CustomerID: readerCustomer, PrimaryEmail: writeAddress, OrgUnitPath: path, Archived: flag, Suspended: new(bool)}
	}
	graph := map[string]any{"id": fixtureEntra, "userPrincipalName": writeAddress, "officeLocation": writeOffice, "accountEnabled": true}
	steps := []struct {
		method, path string
		status       int
		data         any
	}{
		{"GET", directoryURL + "/customer/" + readerCustomer + "/orgunits/Stores/Findlay%20Toyota", 200, map[string]string{"orgUnitPath": writePath}},
		{"POST", workspaceUsers, 200, workspace(writePath, false)},
		{"GET", googlePath, 200, workspace(writePath, false)},
		{"GET", directoryURL + "/customer/" + readerCustomer + "/orgunits/Stores/Findlay%20Honda", 200, map[string]string{"orgUnitPath": honda}},
		{"PUT", googlePath, 200, workspace(honda, false)},
		{"GET", googlePath, 200, workspace(honda, false)},
		{"PUT", googlePath, 200, workspace(honda, true)},
		{"GET", googlePath, 200, workspace(honda, true)},
		{"PUT", googlePath, 200, workspace(honda, false)},
		{"POST", graphUsers, 201, graph},
		{"GET", graphPath + "?$select=id,userPrincipalName,officeLocation,accountEnabled", 200, graph},
		{"DELETE", graphPath, 204, nil},
	}
	var calls atomic.Uint32
	db, _, _ := providerDB(t, tokenTransport(func(r *http.Request) (*http.Response, error) {
		if r.Body != nil {
			r.Body.Close()
		}
		i := int(calls.Add(1)) - 1
		if i >= len(steps) || steps[i].method != r.Method || steps[i].path != r.URL.String() {
			t.Errorf("unexpected provider request %d: %s %s", i, r.Method, r.URL)
			return nil, errProviderRejected
		}
		step := steps[i]
		data, err := json.Marshal(step.data)
		return &http.Response{StatusCode: step.status, Body: io.NopCloser(bytes.NewReader(data))}, err
	}))
	server := httptest.NewUnstartedServer(nil)
	origin := "http://" + server.Listener.Addr().String()
	login := browserLogin{stubGoogle{identity{Subject: "a", Name: "Test Admin", Domain: domain, Email: testEmail, Verified: true}}}
	server.Config.Handler = hub{origin, login, db}.serve(os.DirFS("../web/dist"))
	server.Start()
	defer server.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 90*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "node", "../web/browser/directory-flow.mjs", origin)
	cmd.WaitDelay = 3 * time.Second
	if output, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("%v\n%s", err, output)
	}
	if int(calls.Load()) != len(steps) {
		t.Fatal("incomplete provider flow", calls.Load())
	}
}
