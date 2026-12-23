package main

import (
	"context"
	"encoding/base64"
	"errors"
	"net/url"
	"strings"

	"github.com/coreos/go-oidc/v3/oidc"
	"golang.org/x/oauth2"
)

const callbackPath = "/api/auth/google/callback"

type identity struct {
	Subject  string `json:"sub"`
	Name     string `json:"name"`
	Email    string `json:"email"`
	Verified bool   `json:"email_verified"`
	Picture  string `json:"picture"`
	Domain   string `json:"hd"`
}

type loginProvider interface {
	loginURL(verifier, domain string) string
	exchange(ctx context.Context, code, verifier string) (identity, error)
}

type googleLogin struct {
	client   oauth2.Config
	verifier *oidc.IDTokenVerifier
}

func newGoogleLogin(ctx context.Context, origin, clientID, secret string) (*googleLogin, error) {
	provider, err := oidc.NewProvider(ctx, "https://accounts.google.com")
	if err != nil {
		return nil, err
	}
	return &googleLogin{
		client: oauth2.Config{
			ClientID:     clientID,
			ClientSecret: secret,
			Endpoint:     provider.Endpoint(),
			RedirectURL:  origin + callbackPath,
			Scopes:       []string{oidc.ScopeOpenID, "email", "profile"},
		},
		verifier: provider.Verifier(&oidc.Config{ClientID: clientID}),
	}, nil
}

func binding(purpose, verifier string) string {
	return base64.RawURLEncoding.EncodeToString(digest(purpose + ":" + verifier))
}

func (g *googleLogin) loginURL(verifier, domain string) string {
	return g.client.AuthCodeURL(binding("state", verifier),
		oauth2.S256ChallengeOption(verifier),
		oidc.Nonce(binding("nonce", verifier)),
		oauth2.SetAuthURLParam("hd", domain),
		oauth2.SetAuthURLParam("prompt", "select_account"))
}

func (g *googleLogin) exchange(ctx context.Context, code, verifier string) (identity, error) {
	token, err := g.client.Exchange(ctx, code, oauth2.VerifierOption(verifier))
	if err != nil {
		return identity{}, err
	}
	raw, _ := token.Extra("id_token").(string)
	id, err := g.verifier.Verify(ctx, raw)
	if err != nil {
		return identity{}, err
	}
	if id.Nonce != binding("nonce", verifier) {
		return identity{}, errors.New("invalid login nonce")
	}
	var user identity
	if err := id.Claims(&user); err != nil {
		return identity{}, err
	}
	return user, nil
}

func (claims identity) forDomain(domain string) (identity, bool) {
	// Google OpenID Connect, Validating an ID token, step 5: the signed hd claim must match the allowed domain.
	if domain == "" || !strings.EqualFold(claims.Domain, domain) {
		return identity{}, false
	}
	if !claims.Verified || claims.Subject == "" || claims.Email == "" {
		return identity{}, false
	}

	name := strings.TrimSpace(claims.Name)
	if name == "" {
		name, _, _ = strings.Cut(claims.Email, "@")
	}
	picture := ""
	if u, err := url.Parse(claims.Picture); err == nil && u.Scheme == "https" &&
		u.User == nil && strings.HasSuffix(u.Hostname(), ".googleusercontent.com") {
		picture = claims.Picture
	}
	return identity{
		Subject: claims.Subject, Email: claims.Email, Verified: claims.Verified,
		Name: name, Picture: picture, Domain: domain,
	}, true
}
