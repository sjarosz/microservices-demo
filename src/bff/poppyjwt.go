package main

import (
	"context"
	"crypto"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/sha256"
	"crypto/subtle"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/go-jose/go-jose/v4"
)

// Verifying the Poppy-Session header (Personal Agent Protocol 1.0, sections 4.1, 5.2 and 5.3).
//
// A Session JWT is signed, for one request, by a short-lived delegated key. Its header carries the delegation: a
// JWT signed by a key in the personal agent's jwks_uri that names the delegated key in cnf.jwk. The agent's
// client_id is the URL of its client metadata document, which names the jwks_uri. So verifying a request is:
// fetch the metadata and key set, verify the delegation, verify the Session JWT with the delegated key, then check
// its claims against this request.

const (
	poppyIATWindow   = time.Minute      // how far a Session JWT's iat may be from now
	poppyMaxDelegate = 24 * time.Hour   // a delegation lasts at most this long (5.2)
	poppyClientTTL   = 10 * time.Minute // how long fetched client metadata and keys are reused
	poppyRetryAfter  = 30 * time.Second // a failed fetch, or a refetch for an unknown kid, waits this long
	poppyMaxDocument = 64 << 10         // client metadata and key sets larger than this are refused
	poppyFetchTime   = 5 * time.Second  // per fetch
	poppyMaxCached   = 2000             // client and delegation entries kept; anyone can name a new client_id
)

// poppyIdentity is what a verified Session header says: which personal agent, which Session, which User.
type poppyIdentity struct {
	ClientID string
	SID      string
	Sub      string
	AgentID  string
}

// poppyError is a protocol error answered as a JSON body (sections 3.4, 5.3 and 7).
type poppyError struct {
	Status      int
	Code        string
	Description string
}

func (e *poppyError) Error() string { return e.Code + ": " + e.Description }

func invalidSession(format string, args ...any) *poppyError {
	return &poppyError{http.StatusBadRequest, "invalid_session", fmt.Sprintf(format, args...)}
}

var poppyIDPattern = regexp.MustCompile(`^[A-Za-z0-9_-]{1,256}$`) // sid: the characters of Conversation IDs (8.2)

type poppyVerifier struct {
	audience string   // the Company's identifier, which is its issuer (3.2)
	origin   *url.URL // scheme and host requests arrive on, for htu
	http     *http.Client
	now      func() time.Time

	accepted map[string]bool // client_ids; no other agent's metadata is ever fetched

	mu      sync.Mutex
	clients map[string]*poppyClient     // by client_id
	dlgs    map[string]*poppyDelegation // by the delegation's compact form
}

type poppyClient struct {
	name      string
	redirects []string
	keys      jose.JSONWebKeySet
	err       error
	fetched   time.Time
}

type poppyDelegation struct {
	iss string
	key *jose.JSONWebKey // cnf.jwk
	exp time.Time
}

// newPoppyVerifier: allowPrivate lets client metadata live on loopback or private addresses, for local testing
// only (section 3). roots, when set, replaces the system's trusted certificates.
func newPoppyVerifier(public *url.URL, allowPrivate bool, roots *x509.CertPool) *poppyVerifier {
	dialer := &net.Dialer{Timeout: poppyFetchTime, Control: func(_, address string, _ syscall.RawConn) error {
		if allowPrivate {
			return nil
		}
		host, _, err := net.SplitHostPort(address)
		if err != nil {
			return err
		}
		if ip := net.ParseIP(host); ip == nil || !publicIP(ip) {
			return fmt.Errorf("refusing to connect to %s: not a public address", host)
		}
		return nil
	}}
	transport := &http.Transport{
		DialContext:         dialer.DialContext,
		TLSClientConfig:     &tls.Config{RootCAs: roots, MinVersion: tls.VersionTLS12},
		TLSHandshakeTimeout: poppyFetchTime,
		MaxIdleConnsPerHost: 4,
		IdleConnTimeout:     time.Minute,
	}
	return &poppyVerifier{
		audience: public.String(),
		origin:   &url.URL{Scheme: strings.ToLower(public.Scheme), Host: companyDomain(public)},
		http: &http.Client{Transport: transport, Timeout: poppyFetchTime,
			// Client metadata is fetched without following redirects (CIMD draft §5), and so is the key set.
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }},
		now:     time.Now,
		clients: map[string]*poppyClient{},
		dlgs:    map[string]*poppyDelegation{},
	}
}

// companyDomain is organization.domain: the public host in lowercase, with its port unless that is the default.
func companyDomain(u *url.URL) string {
	host, port := strings.ToLower(u.Hostname()), u.Port()
	if port == "" || (u.Scheme == "https" && port == "443") || (u.Scheme == "http" && port == "80") {
		return host
	}
	return net.JoinHostPort(host, port)
}

func publicIP(ip net.IP) bool {
	return !(ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() ||
		ip.IsUnspecified() || ip.IsMulticast() || ip.IsInterfaceLocalMulticast())
}

// checkVersion is required of every endpoint that verifies the Session header (3.4). This site serves 1.x.
func checkVersion(r *http.Request) *poppyError {
	v := r.Header.Values("Poppy-Version")
	if len(v) != 1 {
		return &poppyError{http.StatusBadRequest, "version_unsupported", "send one Poppy-Version header"}
	}
	major, minor, ok := strings.Cut(strings.TrimSpace(v[0]), ".")
	if !ok || major != "1" || minor == "" || strings.Trim(minor, "0123456789") != "" {
		return &poppyError{http.StatusBadRequest, "version_unsupported", "this site serves Poppy 1.x"}
	}
	return nil
}

// verify checks the request's Poppy-Version and Poppy-Session headers (3.4, 5.3 steps 1 to 3). The caller looks up
// or starts the Session (step 4).
func (v *poppyVerifier) verify(ctx context.Context, r *http.Request) (*poppyIdentity, *poppyError) {
	if e := checkVersion(r); e != nil {
		return nil, e
	}
	raw := r.Header.Values("Poppy-Session")
	if len(raw) != 1 || raw[0] == "" {
		return nil, invalidSession("send one Poppy-Session header")
	}
	jws, err := jose.ParseSigned(raw[0], []jose.SignatureAlgorithm{jose.ES256})
	if err != nil || len(jws.Signatures) != 1 {
		return nil, invalidSession("the Session JWT is not a compact ES256 JWS")
	}
	hdr := jws.Signatures[0].Protected
	if typ, _ := hdr.ExtraHeaders[jose.HeaderType].(string); typ != "poppy-session+jwt" {
		return nil, invalidSession("typ must be poppy-session+jwt")
	}
	dlg, _ := hdr.ExtraHeaders["poppy_dlg"].(string)
	if dlg == "" {
		return nil, invalidSession("the Session JWT carries no delegation (poppy_dlg)")
	}
	var unverified struct {
		Iss string `json:"iss"`
	}
	if json.Unmarshal(jws.UnsafePayloadWithoutVerification(), &unverified) != nil || unverified.Iss == "" {
		return nil, invalidSession("the Session JWT has no iss")
	}
	d, perr := v.delegation(ctx, dlg, unverified.Iss)
	if perr != nil {
		return nil, perr
	}
	thumb, err := d.key.Thumbprint(crypto.SHA256)
	if err != nil || hdr.KeyID != base64.RawURLEncoding.EncodeToString(thumb) {
		return nil, invalidSession("kid must be the JWK thumbprint of the delegated key")
	}
	payload, err := jws.Verify(d.key.Key)
	if err != nil {
		return nil, invalidSession("the Session JWT's signature does not verify with the delegated key")
	}

	var c struct {
		Iss     string          `json:"iss"`
		Aud     json.RawMessage `json:"aud"`
		SID     string          `json:"sid"`
		Sub     string          `json:"sub"`
		AgentID *string         `json:"agent_id"`
		Htm     string          `json:"htm"`
		Htu     string          `json:"htu"`
		Iat     *json.Number    `json:"iat"`
		Jti     string          `json:"jti"`
		Ath     *string         `json:"ath"`
	}
	dec := json.NewDecoder(strings.NewReader(string(payload)))
	dec.UseNumber()
	if dec.Decode(&c) != nil {
		return nil, invalidSession("the Session JWT's claims are not a JSON object")
	}
	var aud string
	if json.Unmarshal(c.Aud, &aud) != nil || aud != v.audience {
		return nil, invalidSession("aud must be %s, as a single string", v.audience)
	}
	switch {
	case c.Iss != d.iss:
		return nil, invalidSession("iss differs from the delegation's")
	case !poppyIDPattern.MatchString(c.SID):
		return nil, invalidSession("sid must be 1 to 256 URL-safe base64 characters")
	case c.Sub == "" || len(c.Sub) > 256:
		return nil, invalidSession("sub, the User ID, is required")
	case c.AgentID != nil && (*c.AgentID == "" || len(*c.AgentID) > 256):
		return nil, invalidSession("agent_id, when present, must not be empty")
	case c.Jti == "":
		return nil, invalidSession("jti is required")
	case c.Htm != r.Method:
		return nil, invalidSession("htm must be the request's method, %s", r.Method)
	case !v.htuMatches(c.Htu, r):
		return nil, invalidSession("htu must be %s", v.origin.String()+r.URL.EscapedPath())
	}
	if c.Iat == nil {
		return nil, invalidSession("iat is required")
	}
	iat, err := c.Iat.Int64()
	if err != nil || v.now().Sub(time.Unix(iat, 0)).Abs() > poppyIATWindow {
		return nil, invalidSession("iat must be within a minute of our clock")
	}
	// ath ties the access token to this request, and is absent without one (5.3).
	token := bearer(r)
	if (c.Ath == nil) != (token == "") {
		return nil, invalidSession("ath must be present exactly when the request carries an access token")
	}
	if token != "" {
		sum := sha256.Sum256([]byte(token))
		if !constantTimeEqual(*c.Ath, base64.RawURLEncoding.EncodeToString(sum[:])) {
			return nil, invalidSession("ath doesn't match the access token")
		}
	}
	id := &poppyIdentity{ClientID: c.Iss, SID: c.SID, Sub: c.Sub}
	if c.AgentID != nil {
		id.AgentID = *c.AgentID
	}
	return id, nil
}

// htuMatches compares htu with the request as RFC 9449 §4.3 does for DPoP: scheme, host and path, ignoring the
// query and fragment, after scheme-based normalization (case, default port).
func (v *poppyVerifier) htuMatches(htu string, r *http.Request) bool {
	u, err := url.Parse(htu)
	if err != nil || !u.IsAbs() || u.User != nil {
		return false
	}
	path := u.EscapedPath()
	if path == "" {
		path = "/"
	}
	return strings.EqualFold(u.Scheme, v.origin.Scheme) && companyDomain(u) == v.origin.Host &&
		path == r.URL.EscapedPath()
}

// delegation verifies a delegation (5.2, steps 1 and 2) and returns the key it vouches for. Verified delegations
// are kept until they expire, since every request of a Session carries the same one for a while.
func (v *poppyVerifier) delegation(ctx context.Context, compact, iss string) (*poppyDelegation, *poppyError) {
	v.mu.Lock()
	if d, ok := v.dlgs[compact]; ok && v.now().Before(d.exp) {
		v.mu.Unlock()
		if d.iss != iss {
			return nil, invalidSession("the delegation's iss differs from the Session JWT's")
		}
		return d, nil
	}
	v.mu.Unlock()

	jws, err := jose.ParseSigned(compact, []jose.SignatureAlgorithm{jose.ES256, jose.PS384})
	if err != nil || len(jws.Signatures) != 1 {
		return nil, invalidSession("the delegation is not a compact ES256 or PS384 JWS")
	}
	hdr := jws.Signatures[0].Protected
	if typ, _ := hdr.ExtraHeaders[jose.HeaderType].(string); typ != "poppy-delegation+jwt" {
		return nil, invalidSession("the delegation's typ must be poppy-delegation+jwt")
	}
	key, perr := v.signingKey(ctx, iss, hdr.KeyID, hdr.Algorithm)
	if perr != nil {
		return nil, perr
	}
	payload, err := jws.Verify(key.Key)
	if err != nil {
		return nil, invalidSession("the delegation's signature does not verify with key %q of the agent's jwks_uri",
			hdr.KeyID)
	}
	var c struct {
		Iss string `json:"iss"`
		Cnf struct {
			JWK json.RawMessage `json:"jwk"`
		} `json:"cnf"`
		Iat *int64 `json:"iat"`
		Exp *int64 `json:"exp"`
		Jti string `json:"jti"`
	}
	if json.Unmarshal(payload, &c) != nil {
		return nil, invalidSession("the delegation's claims are not a JSON object")
	}
	now := v.now()
	switch {
	case c.Iss != iss:
		return nil, invalidSession("the delegation's iss differs from the Session JWT's")
	case c.Iat == nil || c.Exp == nil:
		return nil, invalidSession("the delegation needs iat and exp")
	case !now.Before(time.Unix(*c.Exp, 0)):
		return nil, invalidSession("the delegation has expired")
	case time.Unix(*c.Exp, 0).Sub(time.Unix(*c.Iat, 0)) > poppyMaxDelegate:
		return nil, invalidSession("a delegation lasts at most 24 hours")
	case c.Jti == "":
		return nil, invalidSession("the delegation needs a jti")
	}
	var cnf jose.JSONWebKey
	if err := cnf.UnmarshalJSON(c.Cnf.JWK); err != nil || !cnf.IsPublic() || !cnf.Valid() ||
		strings.Contains(string(c.Cnf.JWK), `"d"`) {
		return nil, invalidSession("cnf.jwk must be a public key")
	}
	if pub, ok := cnf.Key.(*ecdsa.PublicKey); !ok || pub.Curve != elliptic.P256() {
		return nil, invalidSession("the delegated key must be an EC P-256 key, for ES256")
	}
	d := &poppyDelegation{iss: iss, key: &cnf, exp: time.Unix(*c.Exp, 0)}
	v.mu.Lock()
	if len(v.dlgs) >= poppyMaxCached {
		for k, old := range v.dlgs { // keep the cache to live delegations
			if !now.Before(old.exp) {
				delete(v.dlgs, k)
			}
		}
	}
	if len(v.dlgs) < poppyMaxCached { // when full of live ones, verify again next time instead
		v.dlgs[compact] = d
	}
	v.mu.Unlock()
	return d, nil
}

// signingKey finds the key named kid in the agent's jwks_uri. An unknown kid refetches the key set once in a while,
// since agents rotate keys.
func (v *poppyVerifier) signingKey(ctx context.Context, clientID, kid, alg string) (*jose.JSONWebKey, *poppyError) {
	for attempt := 0; attempt < 2; attempt++ {
		c, perr := v.client(ctx, clientID, attempt == 1)
		if perr != nil {
			return nil, perr
		}
		for _, k := range c.keys.Key(kid) {
			if k.IsPublic() && k.Valid() && (k.Algorithm == "" || k.Algorithm == alg) && (k.Use == "" || k.Use == "sig") {
				return &k, nil
			}
		}
	}
	return nil, invalidSession("no key %q in the agent's jwks_uri", kid)
}

// client returns the agent's keys, from its client metadata document (4.1) and jwks_uri.
func (v *poppyVerifier) client(ctx context.Context, clientID string, refresh bool) (*poppyClient, *poppyError) {
	if !v.accepted[clientID] {
		return nil, invalidSession("this site doesn't accept the agent %q", clientID)
	}
	now := v.now()
	v.mu.Lock()
	c, ok := v.clients[clientID]
	v.mu.Unlock()
	if ok {
		age := now.Sub(c.fetched)
		fresh := (c.err == nil && age < poppyClientTTL && !refresh) || age < poppyRetryAfter
		if fresh {
			if c.err != nil {
				return nil, invalidSession("%v", c.err)
			}
			return c, nil
		}
	}
	c, err := v.fetchClient(ctx, clientID)
	c.err, c.fetched = err, now
	v.mu.Lock()
	if len(v.clients) >= poppyMaxCached {
		for k, old := range v.clients {
			if now.Sub(old.fetched) >= poppyClientTTL {
				delete(v.clients, k)
			}
		}
	}
	if len(v.clients) < poppyMaxCached {
		v.clients[clientID] = c
	}
	v.mu.Unlock()
	if err != nil {
		return nil, invalidSession("%v", err)
	}
	return c, nil
}

func (v *poppyVerifier) fetchClient(ctx context.Context, clientID string) (*poppyClient, error) {
	none := &poppyClient{}
	id, err := url.Parse(clientID)
	if err != nil || id.Scheme != "https" || id.Host == "" || id.User != nil || id.Fragment != "" {
		return none, errors.New("iss, the agent's client_id, must be an HTTPS URL")
	}
	var meta struct {
		ClientID  string   `json:"client_id"`
		Name      string   `json:"client_name"`
		Redirects []string `json:"redirect_uris"`
		JWKSURI   string   `json:"jwks_uri"`
	}
	if err := v.getJSON(ctx, clientID, &meta); err != nil {
		return none, fmt.Errorf("client metadata at %s: %v", clientID, err)
	}
	if meta.ClientID != clientID {
		return none, errors.New("the client metadata's client_id must equal the URL it was fetched from")
	}
	ju, err := url.Parse(meta.JWKSURI)
	if err != nil || ju.Scheme != "https" || ju.User != nil || !sameDomain(ju.Hostname(), id.Hostname()) {
		return none, errors.New("jwks_uri must be an HTTPS URL on the client_id's domain")
	}
	var keys jose.JSONWebKeySet
	if err := v.getJSON(ctx, meta.JWKSURI, &keys); err != nil {
		return none, fmt.Errorf("jwks_uri %s: %v", meta.JWKSURI, err)
	}
	if meta.Name == "" {
		meta.Name = id.Hostname()
	}
	return &poppyClient{name: meta.Name, redirects: meta.Redirects, keys: keys}, nil
}

func (v *poppyVerifier) getJSON(ctx context.Context, u string, out any) error {
	ctx, cancel := context.WithTimeout(ctx, poppyFetchTime)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return err
	}
	req.Header.Set("Accept", "application/json")
	res, err := v.http.Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return fmt.Errorf("HTTP %d (redirects are not followed)", res.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(res.Body, poppyMaxDocument+1))
	if err != nil {
		return err
	}
	if len(body) > poppyMaxDocument {
		return errors.New("document too large")
	}
	return json.Unmarshal(body, out)
}

// sameDomain: the jwks_uri's host is the client_id's host or a subdomain of it, or the other way round.
func sameDomain(a, b string) bool {
	a, b = strings.ToLower(a), strings.ToLower(b)
	return a == b || strings.HasSuffix(a, "."+b) || strings.HasSuffix(b, "."+a)
}

// bearer is the request's access token, if any.
func bearer(r *http.Request) string {
	scheme, token, _ := strings.Cut(r.Header.Get("Authorization"), " ")
	if !strings.EqualFold(scheme, "Bearer") {
		return ""
	}
	return strings.TrimSpace(token)
}

// constantTimeEqual compares secrets without leaking where they differ.
func constantTimeEqual(a, b string) bool {
	return subtle.ConstantTimeCompare([]byte(a), []byte(b)) == 1
}
