package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/coreos/go-oidc/v3/oidc"
	"golang.org/x/oauth2"
)

// aicClient is the BFF's side of AIC: one realm, named by its OIDC issuer. What it needs to know is read on first
// use, so the site starts even while AIC can't be reached.
type aicClient struct {
	cfg  config
	json string // the realm's JSON API
	http *http.Client

	mu       sync.Mutex
	oauth    *oauth2.Config
	provider *oidc.Provider
	verifier *oidc.IDTokenVerifier
	cookie   string // the name of the tenant's session cookie

	admin *serviceAccount // for revoking an agent's grant; nil without one
}

func newAICClient(cfg config) *aicClient {
	return &aicClient{
		cfg:   cfg,
		admin: newServiceAccount(cfg.serviceAccountID, cfg.serviceAccountKey),
		json:  strings.Replace(cfg.issuer, "/oauth2/", "/json/", 1),
		http: &http.Client{
			Timeout: 20 * time.Second,
			// The authorization code arrives as a redirect that the BFF reads itself.
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		},
	}
}

func (a *aicClient) ready() error {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.oauth != nil {
		return nil
	}
	p, err := oidc.NewProvider(oidc.ClientContext(context.Background(), a.http), a.cfg.issuer)
	if err != nil {
		return fmt.Errorf("OIDC discovery: %w", err)
	}
	res, err := a.http.Get(a.json + "/serverinfo/*")
	if err != nil {
		return fmt.Errorf("serverinfo: %w", err)
	}
	defer res.Body.Close()
	var info struct {
		CookieName string `json:"cookieName"`
	}
	if err := json.NewDecoder(io.LimitReader(res.Body, 1<<20)).Decode(&info); err != nil || info.CookieName == "" {
		return errors.New("serverinfo: no session cookie name")
	}
	a.cookie = info.CookieName
	a.provider = p
	a.verifier = p.Verifier(&oidc.Config{ClientID: a.cfg.clientID})
	a.oauth = &oauth2.Config{ClientID: a.cfg.clientID, ClientSecret: a.cfg.clientSecret, Endpoint: p.Endpoint(),
		RedirectURL: a.cfg.publicURL.String() + "/auth/callback", Scopes: []string{"openid", "profile", "email"}}
	return nil
}

// authenticate makes one call to a journey. session is the AIC session of a signed-in client, or empty.
func (a *aicClient) authenticate(ctx context.Context, q url.Values, body []byte, session string) (int, []byte, error) {
	if err := a.ready(); err != nil {
		return 0, nil, err
	}
	u := a.json + "/authenticate"
	if len(q) > 0 {
		u += "?" + q.Encode()
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, u, bytes.NewReader(body))
	if err != nil {
		return 0, nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept-API-Version", "protocol=1.0,resource=2.1")
	req.Header.Set("X-Requested-With", "cymbal-bff")
	if session != "" {
		req.AddCookie(&http.Cookie{Name: a.cookie, Value: session})
	}
	res, err := a.http.Do(req)
	if err != nil {
		return 0, nil, err
	}
	defer res.Body.Close()
	out, err := io.ReadAll(io.LimitReader(res.Body, maxStep))
	return res.StatusCode, out, err
}

// signIn turns an AIC session into an ID token with the authorization code flow and PKCE, server to server, and
// returns a new BFF session for the person it names.
func (a *aicClient) signIn(ctx context.Context, session string) (*Session, error) {
	ctx = oidc.ClientContext(ctx, a.http)
	state, nonce, verifier := randomToken(), randomToken(), oauth2.GenerateVerifier()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet,
		a.oauth.AuthCodeURL(state, oidc.Nonce(nonce), oauth2.S256ChallengeOption(verifier)), nil)
	if err != nil {
		return nil, err
	}
	req.AddCookie(&http.Cookie{Name: a.cookie, Value: session})
	res, err := a.http.Do(req)
	if err != nil {
		return nil, fmt.Errorf("authorize: %w", err)
	}
	res.Body.Close()
	loc, err := res.Location()
	if err != nil || !strings.HasPrefix(loc.String(), a.oauth.RedirectURL+"?") {
		return nil, fmt.Errorf("authorize: no redirect back (HTTP %d)", res.StatusCode)
	}
	q := loc.Query()
	if q.Get("state") != state || q.Get("code") == "" {
		return nil, fmt.Errorf("authorize: %q %q", q.Get("error"), q.Get("error_description"))
	}
	tok, err := a.oauth.Exchange(ctx, q.Get("code"), oauth2.VerifierOption(verifier))
	if err != nil {
		return nil, fmt.Errorf("code exchange: %w", err)
	}
	raw, _ := tok.Extra("id_token").(string)
	idt, err := a.verifier.Verify(ctx, raw)
	if err != nil {
		return nil, fmt.Errorf("ID token: %w", err)
	}
	if idt.Nonce != nonce {
		return nil, errors.New("ID token: wrong nonce")
	}
	var c struct {
		Name      string `json:"name"`
		GivenName string `json:"given_name"`
		Email     string `json:"email"`
	}
	if err := idt.Claims(&c); err != nil {
		return nil, err
	}
	if c.GivenName == "" {
		c.GivenName = c.Name
	}
	return &Session{Sub: idt.Subject, Name: c.Name, GivenName: c.GivenName, Email: c.Email, AICSession: session}, nil
}

func (a *aicClient) signOut(ctx context.Context, session string) error {
	if err := a.ready(); err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, a.json+"/sessions/?_action=logout", strings.NewReader("{}"))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept-API-Version", "protocol=1.0,resource=3.1")
	req.Header.Set(a.cookie, session)
	res, err := a.http.Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return fmt.Errorf("AIC sign-out: HTTP %d", res.StatusCode)
	}
	return nil
}

// sessionLive asks AIC whether a session is still valid, with the session itself.
func (a *aicClient) sessionLive(ctx context.Context, session string) bool {
	if session == "" || a.ready() != nil {
		return false
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, a.json+"/sessions/?_action=validate", strings.NewReader("{}"))
	if err != nil {
		return false
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept-API-Version", "protocol=1.0,resource=2.1")
	req.Header.Set(a.cookie, session)
	res, err := a.http.Do(req)
	if err != nil {
		return false
	}
	defer res.Body.Close()
	var out struct {
		Valid bool `json:"valid"`
	}
	return res.StatusCode == http.StatusOK && json.NewDecoder(io.LimitReader(res.Body, 1<<16)).Decode(&out) == nil && out.Valid
}

// revokeAgent revokes an agent's grant for a client: AIC drops the consent and revokes the grant's access and refresh
// tokens. It answers 404 when there was none. It needs an AIC admin: the BFF's service account. AIC answers 400 for a
// client ID that is a URL: it refuses the encoded slashes (docs/aic-cimd-grant-revocation.md).
func (a *aicClient) revokeAgent(ctx context.Context, user, agent string) (int, error) {
	token, err := a.admin.token(ctx, a)
	if err != nil {
		return 0, err
	}
	u := a.json + "/users/" + url.PathEscape(user) + "/oauth2/applications/" + url.PathEscape(agent)
	req, err := http.NewRequestWithContext(ctx, http.MethodDelete, u, nil)
	if err != nil {
		return 0, err
	}
	req.Header.Set("Accept-API-Version", "protocol=1.0,resource=1.1")
	req.Header.Set("Authorization", "Bearer "+token)
	res, err := a.http.Do(req)
	if err != nil {
		return 0, errors.New("AIC can't be reached")
	}
	res.Body.Close()
	return res.StatusCode, nil
}
