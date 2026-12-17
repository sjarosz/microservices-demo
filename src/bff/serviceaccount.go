package main

import (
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

	"github.com/go-jose/go-jose/v4"
)

// serviceAccount is the BFF's AIC service account, for the one admin call it makes: revoking an agent's grant when
// the client's sign-in ends. AIC service accounts get their access token with a JWT they sign themselves (RFC 7523),
// at the tenant's root realm.
type serviceAccount struct {
	id  string
	key jose.JSONWebKey // private

	mu      sync.Mutex
	access  string
	expires time.Time
}

// newServiceAccount reads the account's private key, a JWK. Without an ID or a usable key there is none.
func newServiceAccount(id, jwk string) *serviceAccount {
	if id == "" || jwk == "" {
		return nil
	}
	var key jose.JSONWebKey
	if err := key.UnmarshalJSON([]byte(jwk)); err != nil || key.IsPublic() || !key.Valid() {
		return nil
	}
	return &serviceAccount{id: id, key: key}
}

const serviceAccountScope = "fr:am:*"

// token returns an access token, reusing one until shortly before it expires.
func (s *serviceAccount) token(ctx context.Context, a *aicClient) (string, error) {
	if s == nil {
		return "", errors.New("no AIC service account is configured")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.access != "" && time.Now().Before(s.expires) {
		return s.access, nil
	}
	tokenURL := strings.SplitN(a.cfg.issuer, "/oauth2/", 2)[0] + "/oauth2/access_token"
	alg := jose.SignatureAlgorithm(s.key.Algorithm)
	if alg == "" {
		alg = jose.RS256
	}
	signer, err := jose.NewSigner(jose.SigningKey{Algorithm: alg, Key: s.key}, (&jose.SignerOptions{}).WithType("JWT"))
	if err != nil {
		return "", err
	}
	claims, _ := json.Marshal(map[string]any{"iss": s.id, "sub": s.id, "aud": tokenURL, "jti": randomToken(),
		"exp": time.Now().Add(2 * time.Minute).Unix()})
	jws, err := signer.Sign(claims)
	if err != nil {
		return "", err
	}
	assertion, _ := jws.CompactSerialize()
	form := url.Values{"client_id": {"service-account"}, "grant_type": {"urn:ietf:params:oauth:grant-type:jwt-bearer"},
		"assertion": {assertion}, "scope": {serviceAccountScope}}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, tokenURL, strings.NewReader(form.Encode()))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	res, err := a.http.Do(req)
	if err != nil {
		return "", errors.New("service account: AIC can't be reached")
	}
	defer res.Body.Close()
	var out struct {
		AccessToken string `json:"access_token"`
		ExpiresIn   int    `json:"expires_in"`
		Error       string `json:"error"`
	}
	if err := json.NewDecoder(io.LimitReader(res.Body, 1<<16)).Decode(&out); err != nil || out.AccessToken == "" {
		return "", fmt.Errorf("service account: HTTP %d %s", res.StatusCode, out.Error)
	}
	s.access, s.expires = out.AccessToken, time.Now().Add(time.Duration(max(out.ExpiresIn-30, 0))*time.Second)
	return s.access, nil
}
