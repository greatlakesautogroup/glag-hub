package main

import (
	"crypto/rsa"
	"crypto/x509"
	"encoding/pem"
	"net/http"
	"os"
	"reflect"
	"strings"
	"unicode/utf8"

	"golang.org/x/oauth2"
	"golang.org/x/oauth2/clientcredentials"
	"golang.org/x/oauth2/google"
	"golang.org/x/oauth2/jwt"
)

type directoryMode string

const (
	syncEnabled          directoryMode = "enabled"
	syncDisabled         directoryMode = "disabled"
	syncConfiguration    directoryMode = "configuration"
	maxGoogleCredentials               = 64 << 10
	maxEntraSecret                     = 8 << 10
)

type directorySources struct {
	googleCustomerID string
	entraTenantID    string
	workspace        *jwt.Config
	entra            *clientcredentials.Config
	transport        http.RoundTripper
}

func configuredDirectory() (directoryMode, directorySources) {
	enabled, set := os.LookupEnv("DIRECTORY_SYNC_ENABLED")
	if !set || enabled == "false" {
		return syncDisabled, directorySources{}
	}
	if enabled != "true" {
		return syncConfiguration, directorySources{}
	}
	customerID := strings.TrimSpace(os.Getenv("GOOGLE_CUSTOMER_ID"))
	tenantID := canonicalUUID(os.Getenv("ENTRA_TENANT_ID"))
	if !directoryText(customerID) || strings.EqualFold(customerID, "my_customer") || tenantID == "" {
		return syncConfiguration, directorySources{}
	}
	workspace, err := workspaceCredential(os.Getenv("GOOGLE_SERVICE_ACCOUNT_JSON"))
	if err != nil {
		return syncConfiguration, directorySources{}
	}
	entra, err := graphCredential(tenantID, os.Getenv("ENTRA_CLIENT_ID"), os.Getenv("ENTRA_CLIENT_SECRET"))
	if err != nil {
		return syncConfiguration, directorySources{}
	}
	return syncEnabled, directorySources{customerID, tenantID, workspace, entra, http.DefaultTransport}
}

func (s directorySources) configured() bool {
	return s.workspace != nil && s.entra != nil && s.transport != nil
}

func workspaceCredential(data string) (*jwt.Config, error) {
	if data == "" || len(data) > maxGoogleCredentials || !utf8.ValidString(data) {
		return nil, directoryConfiguration
	}
	workspace, err := google.JWTConfigFromJSON([]byte(data), "https://www.googleapis.com/auth/admin.directory.user.readonly")
	if err != nil || !directoryText(workspace.Email) || workspace.TokenURL != google.JWTTokenURL ||
		workspace.Audience != "" && workspace.Audience != google.JWTTokenURL {
		return nil, directoryConfiguration
	}
	key, _ := pem.Decode(workspace.PrivateKey)
	if key == nil {
		return nil, directoryConfiguration
	}
	parsed, err := x509.ParsePKCS8PrivateKey(key.Bytes)
	if err != nil || reflect.TypeOf(parsed) != reflect.TypeFor[*rsa.PrivateKey]() {
		if _, err := x509.ParsePKCS1PrivateKey(key.Bytes); err != nil {
			return nil, directoryConfiguration
		}
	}
	return workspace, nil
}

func graphCredential(tenantID, clientID, secret string) (*clientcredentials.Config, error) {
	clientID = canonicalUUID(clientID)
	if clientID == "" || len(secret) > maxEntraSecret || !utf8.ValidString(secret) || !directoryText(secret) {
		return nil, directoryConfiguration
	}
	return &clientcredentials.Config{
		ClientID: clientID, ClientSecret: strings.TrimRight(secret, "\r\n"), AuthStyle: oauth2.AuthStyleInParams,
		TokenURL: "https://login.microsoftonline.com/" + tenantID + "/oauth2/v2.0/token",
		Scopes:   []string{"https://graph.microsoft.com/.default"},
	}, nil
}
