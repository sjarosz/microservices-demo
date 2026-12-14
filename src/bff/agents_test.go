package main

import (
	"crypto"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/go-jose/go-jose/v4"
)

const (
	testAgent    = "https://agent.example/agent.json"
	testRedirect = "https://agent.example/callback"
	testState    = "st&te="
)

func contactStep(badEmail bool) map[string]any {
	field := func(id int, name, value string, failed []any) map[string]any {
		return map[string]any{"type": "StringAttributeInputCallback", "_id": id, "output": []any{
			map[string]any{"name": "name", "value": name}, map[string]any{"name": "failedPolicies", "value": failed},
			map[string]any{"name": "value", "value": value}}, "input": []any{map[string]any{"name": "IDToken1", "value": ""}}}
	}
	failed := []any{}
	if badEmail {
		failed = append(failed, `{"policyRequirement":"VALID_EMAIL_ADDRESS_FORMAT"}`)
	}
	return map[string]any{"authId": authID("Cymbal-Contact"), "callbacks": []any{field(0, "givenName", "Ana", []any{}),
		field(1, "mail", "ana@example.com", failed), field(2, "telephoneNumber", "+1 555 0100", []any{})}}
}

// fakeAgent is a personal agent with a key of its own, and a delegated one that signs its requests.
type fakeAgent struct {
	s               *site
	root, delegated *ecdsa.PrivateKey
}

func newFakeAgent(s *site) *fakeAgent {
	a := &fakeAgent{s: s}
	a.root, _ = ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	a.delegated, _ = ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	s.b.agents.verify.clients[testAgent] = &poppyClient{name: "Test <i>Agent</i>", redirects: []string{testRedirect},
		keys:    jose.JSONWebKeySet{Keys: []jose.JSONWebKey{{Key: a.root.Public(), KeyID: "root", Algorithm: "ES256", Use: "sig"}}},
		fetched: time.Now()}
	return a
}

func sign(key any, alg jose.SignatureAlgorithm, kid string, headers map[jose.HeaderKey]any, claims map[string]any) string {
	signer, err := jose.NewSigner(jose.SigningKey{Algorithm: alg, Key: jose.JSONWebKey{Key: key, KeyID: kid}},
		&jose.SignerOptions{ExtraHeaders: headers})
	if err != nil {
		panic(err)
	}
	raw, _ := json.Marshal(claims)
	sig, _ := signer.Sign(raw)
	out, _ := sig.CompactSerialize()
	return out
}

// headers signs one POST to /mcp. change alters the claims before they are signed.
func (a *fakeAgent) headers(token string, change func(map[string]any)) func(*http.Request) {
	jwk := jose.JSONWebKey{Key: a.delegated.Public()}
	thumb, _ := jwk.Thumbprint(crypto.SHA256)
	now := time.Now().Unix()
	dlg := sign(a.root, jose.ES256, "root", map[jose.HeaderKey]any{jose.HeaderType: "poppy-delegation+jwt"},
		map[string]any{"iss": testAgent, "cnf": map[string]any{"jwk": jwk}, "iat": now, "exp": now + 3600, "jti": "d"})
	claims := map[string]any{"iss": testAgent, "aud": a.s.bff.URL, "sid": "s1", "sub": "usr_1", "htm": "POST",
		"htu": a.s.bff.URL + "/mcp", "iat": now, "jti": randomToken()}
	if token != "" {
		sum := sha256.Sum256([]byte(token))
		claims["ath"] = base64.RawURLEncoding.EncodeToString(sum[:])
	}
	if change != nil {
		change(claims)
	}
	jwt := sign(a.delegated, jose.ES256, base64.RawURLEncoding.EncodeToString(thumb),
		map[jose.HeaderKey]any{jose.HeaderType: "poppy-session+jwt", "poppy_dlg": dlg}, claims)
	return func(r *http.Request) {
		r.Header.Del("Origin")
		r.Header.Set("Poppy-Version", "1.0")
		r.Header.Set("Poppy-Session", jwt)
		if token != "" {
			r.Header.Set("Authorization", "Bearer "+token)
		}
	}
}

// token is what AIC would issue to the agent.
func (a *fakeAgent) token(change map[string]any) string {
	claims := map[string]any{"iss": a.s.issuer, "aud": a.s.bff.URL + "/mcp", "sub": "user-1", "client_id": testAgent,
		"tokenName": "access_token", "scope": []string{scopeRead, scopeWrite}, "exp": time.Now().Add(time.Minute).Unix()}
	for k, v := range change {
		claims[k] = v
	}
	return sign(a.s.key, jose.RS256, "k", nil, claims)
}

func call(tool, args string) string {
	return `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"` + tool + `","arguments":` + args + `}}`
}

func authorizeURL(change map[string]string) string {
	q := url.Values{"response_type": {"code"}, "client_id": {testAgent}, "redirect_uri": {testRedirect},
		"scope": {scopeRead + " " + scopeWrite}, "state": {testState}, "code_challenge": {strings.Repeat("c", 43)},
		"code_challenge_method": {"S256"}, "prompt": {"consent"}}
	for k, v := range change {
		q.Set(k, v)
	}
	return "/oauth/authorize?" + q.Encode()
}

func cookieOf(t *testing.T, res *http.Response) string {
	t.Helper()
	if len(res.Cookies()) != 1 {
		t.Fatalf("HTTP %d with cookies %v", res.StatusCode, res.Cookies())
	}
	return res.Cookies()[0].Name + "=" + res.Cookies()[0].Value
}

func form(r *http.Request) { r.Header.Set("Content-Type", "application/x-www-form-urlencoded") }

// connect takes a client through the agent's request up to the decision.
func (s *site) connect() string {
	s.t.Helper()
	res, _ := s.do("GET", authorizeURL(nil), "", "")
	cookie := cookieOf(s.t, res)
	if res, body := s.do("POST", step, signInBody(agentSignIn), cookie); res.StatusCode != 200 {
		s.t.Fatalf("sign-in: HTTP %d %s", res.StatusCode, body)
	}
	return cookie
}

func TestDiscoveryNamesUsAsTheIssuer(t *testing.T) {
	s := newSite(t)
	get := func(path string) (m map[string]any) {
		res, body := s.do("GET", path, "", "")
		if res.StatusCode != 200 || json.Unmarshal([]byte(body), &m) != nil {
			t.Fatalf("%s: HTTP %d %s", path, res.StatusCode, body)
		}
		return m
	}
	m := get("/.well-known/oauth-authorization-server")
	if m["issuer"] != s.bff.URL || m["protected_resources"].([]any)[0] != s.bff.URL ||
		m["authorization_endpoint"] != s.bff.URL+"/oauth/authorize" || m["token_endpoint"] != s.issuer+"/access_token" {
		t.Errorf("issuer metadata: %v", m)
	}
	if m = get("/.well-known/oauth-protected-resource"); m["resource"] != s.bff.URL || m["authorization_servers"].([]any)[0] != s.bff.URL {
		t.Errorf("domain metadata: %v", m)
	}
	if m = get("/.well-known/oauth-protected-resource/mcp"); m["resource"] != s.bff.URL+"/mcp" {
		t.Errorf("mcp metadata: %v", m)
	}
	if m = get("/.well-known/poppy.json"); m["web"] != nil || len(m["auth"].(map[string]any)["scopes"].(map[string]any)) != 2 {
		t.Errorf("poppy.json: %v", m)
	}
}

func TestAgentsCanBeTurnedOff(t *testing.T) {
	s := newSite(t)
	cfg := s.b.cfg
	cfg.agents = nil
	s.bff.Config.Handler = newBFF(cfg, newSessionStore(""), newKVStore("")).routes()
	for _, p := range []string{"/.well-known/poppy.json", "/.well-known/oauth-authorization-server", "/connect"} {
		if _, body := s.do("GET", p, "", ""); !strings.Contains(body, "header-nav") { // the frontend answered
			t.Errorf("%s is still served: %s", p, body)
		}
	}
	if res, _ := s.do("POST", step+"?authIndexValue="+agentSignIn, "", ""); res.StatusCode != http.StatusForbidden {
		t.Errorf("agent sign-in: HTTP %d, want 403", res.StatusCode)
	}
}

func TestAgentRequestsAreChecked(t *testing.T) {
	s := newSite(t)
	newFakeAgent(s)
	// Who asks, or where to answer, can't be trusted: the browser goes nowhere.
	for _, c := range []map[string]string{{"client_id": "https://other.example/agent.json"}, {"redirect_uri": "https://evil.example/"},
		{"redirect_uri": testRedirect + "/more"}} {
		if res, _ := s.do("GET", authorizeURL(c), "", ""); res.StatusCode != http.StatusBadRequest || res.Header.Get("Location") != "" {
			t.Errorf("%v: HTTP %d to %q", c, res.StatusCode, res.Header.Get("Location"))
		}
	}
	for want, c := range map[string]map[string]string{"invalid_scope": {"scope": "fr:idm:*"}, "unsupported_response_type": {"response_type": "token"},
		"invalid_request": {"code_challenge_method": "plain"}, "login_required": {"prompt": "none"}} {
		res, _ := s.do("GET", authorizeURL(c), "", "")
		loc, _ := res.Location()
		if loc == nil || loc.Host != "agent.example" || loc.Query().Get("error") != want || loc.Query().Get("iss") != s.bff.URL ||
			loc.Query().Get("state") != testState {
			t.Errorf("%v: sent to %v, want %s", c, loc, want)
		}
	}
}

func TestClientConnectsAnAgent(t *testing.T) {
	s := newSite(t)
	newFakeAgent(s)
	res, _ := s.do("GET", authorizeURL(nil), "", "")
	cookie := cookieOf(t, res)
	if _, page := s.do("GET", "/connect", "", cookie); !strings.Contains(page, "Test &lt;i&gt;Agent&lt;/i&gt;") || !strings.Contains(page, "data-open") ||
		strings.Contains(page, `value="allow"`) {
		t.Errorf("before sign-in: %s", page)
	}
	res, body := s.do("POST", step, signInBody(agentSignIn), cookie)
	if res.StatusCode != 200 || len(res.Cookies()) != 0 || strings.Contains(body, ssoToken) {
		t.Fatalf("sign-in: HTTP %d, cookies %v, %s", res.StatusCode, res.Cookies(), body)
	}
	if _, page := s.do("GET", "/connect", "", cookie); !strings.Contains(page, `value="allow"`) || !strings.Contains(page, "Change your email") {
		t.Errorf("after sign-in: %s", page)
	}
	res, _ = s.do("POST", "/connect", "decision=allow", cookie, form)
	loc, _ := res.Location()
	if loc == nil || loc.Host != "agent.example" || loc.Query().Get("code") != "agent-code" ||
		loc.Query().Get("state") != testState || len(loc.Query()["iss"]) != 1 || loc.Query().Get("iss") != s.bff.URL {
		t.Fatalf("sent back to %v", loc)
	}
	if s.consent.Get("client_id") != testAgent || s.consent.Get("scope") != scopeWrite+" "+scopeRead || s.consent.Get("code_challenge") == "" {
		t.Errorf("AIC was asked for %v", s.consent)
	}
	if res, _ = s.do("POST", "/connect", "decision=allow", cookie, form); res.StatusCode != http.StatusBadRequest {
		t.Errorf("a second decision: HTTP %d, want 400", res.StatusCode)
	}
}

func TestNoConsentNoCode(t *testing.T) {
	s := newSite(t)
	newFakeAgent(s)
	evil := func(r *http.Request) { form(r); r.Header.Set("Origin", "https://evil.example") }
	cookie := s.connect()
	if res, _ := s.do("POST", "/connect", "decision=allow", cookie, evil); res.StatusCode != http.StatusForbidden {
		t.Errorf("consent from another site: HTTP %d", res.StatusCode)
	}
	res, _ := s.do("POST", "/connect", "decision=deny", cookie, form)
	if loc, _ := res.Location(); loc == nil || loc.Query().Get("error") != "access_denied" || loc.Query().Get("code") != "" {
		t.Errorf("after a refusal: %v", loc)
	}
	if s.signedOut != ssoToken {
		t.Error("the AIC session was left open")
	}
	// Allow without having signed in.
	res, _ = s.do("GET", authorizeURL(nil), "", "")
	res, _ = s.do("POST", "/connect", "decision=allow", cookieOf(t, res), form)
	if loc, _ := res.Location(); loc == nil || loc.Query().Get("error") != "access_denied" || s.consent != nil {
		t.Errorf("without sign-in: %v, AIC got %v", loc, s.consent)
	}
	// The journey itself needs a request to belong to.
	if res, _ := s.do("POST", step, signInBody(agentSignIn), ""); res.StatusCode != http.StatusForbidden {
		t.Errorf("agent sign-in on its own: HTTP %d", res.StatusCode)
	}
}

func TestToolsNeedTheRightTokenAndAgent(t *testing.T) {
	s := newSite(t)
	a := newFakeAgent(s)
	get := call("get_profile", "{}")
	expect := func(name string, status int, challenge, body string, change func(*http.Request)) {
		t.Helper()
		res, out := s.do("POST", "/mcp", body, "", change)
		if got := res.Header.Get("WWW-Authenticate"); res.StatusCode != status || !strings.Contains(got, challenge) {
			t.Errorf("%s: HTTP %d %q %s", name, res.StatusCode, got, out)
		}
	}
	expect("list signed out", 200, "", `{"jsonrpc":"2.0","id":1,"method":"tools/list"}`, a.headers("", nil))
	expect("no token", 401, `scope="profile:read"`, get, a.headers("", nil))
	expect("not connected", 401, "invalid_token", get, a.headers(a.token(nil), nil))

	cookie := s.connect()
	s.do("POST", "/connect", "decision=allow", cookie, form)
	good := a.token(nil)
	expect("connected", 200, "", get, a.headers(good, nil))
	for name, c := range map[string]map[string]any{"another agent's token": {"client_id": "https://muse.example/a.json"},
		"another service's token": {"aud": "cymbal-bff"}, "an ID token": {"tokenName": "id_token"}, "an expired token": {"exp": 1},
		"another issuer's token": {"iss": "https://evil.example"}, "another client's token": {"sub": "user-2"}} {
		expect(name, 401, "invalid_token", get, a.headers(a.token(c), nil))
	}
	expect("scope not approved", 403, "insufficient_scope", call("update_contact", `{"email":"b@example.com"}`),
		a.headers(a.token(map[string]any{"scope": "profile:read"}), nil))
	expect("a token without a signed request", 400, "", get, func(r *http.Request) {
		r.Header.Del("Origin")
		r.Header.Set("Authorization", "Bearer "+good)
	})
	for name, change := range map[string]func(map[string]any){"a stolen header": func(c map[string]any) { c["ath"] = "x" },
		"no ath": func(c map[string]any) { delete(c, "ath") }, "another path": func(c map[string]any) { c["htu"] = s.bff.URL + "/" },
		"an old request": func(c map[string]any) { c["iat"] = 1 }, "addressed elsewhere": func(c map[string]any) { c["aud"] = s.issuer }} {
		expect(name, 400, "", get, a.headers(good, change))
	}
	s.ended = true
	expect("after the AIC session ended", 401, "invalid_token", get, a.headers(good, nil))
}

func TestAgentReadsAndChangesTheProfile(t *testing.T) {
	s := newSite(t)
	a := newFakeAgent(s)
	cookie := s.connect()
	s.do("POST", "/connect", "decision=allow", cookie, form)
	tok := a.token(nil)
	_, body := s.do("POST", "/mcp", call("get_profile", "{}"), "", a.headers(tok, nil))
	if !strings.Contains(body, `ana@example.com`) || !strings.Contains(body, `+1 555 0100`) || s.session != ssoToken {
		t.Errorf("profile: %s with session %q", body, s.session)
	}
	for _, args := range []string{`{}`, `{"email":" "}`, `{"email":5}`} {
		if _, body = s.do("POST", "/mcp", call("update_contact", args), "", a.headers(tok, nil)); !strings.Contains(body, `"isError":true`) || s.saved != "" {
			t.Errorf("%s: %s", args, body)
		}
	}
	_, body = s.do("POST", "/mcp", call("update_contact", `{"email":"new@example.com"}`), "", a.headers(tok, nil))
	if !strings.Contains(body, `"isError":false`) {
		t.Errorf("change: %s", body)
	}
	var sent journeyStep
	json.Unmarshal([]byte(s.saved), &sent)
	got := map[string]any{}
	for _, cb := range sent.Callbacks {
		got[cb.output("name").(string)] = cb.Input[0]["value"]
	}
	if got["mail"] != "new@example.com" || got["telephoneNumber"] != "+1 555 0100" || got["givenName"] != "Ana" {
		t.Errorf("saved %v: only the email may differ", got)
	}
	s.badEmail = true
	if _, body = s.do("POST", "/mcp", call("update_contact", `{"email":"nope"}`), "", a.headers(tok, nil)); !strings.Contains(body, "email isn't valid") {
		t.Errorf("a refused email: %s", body)
	}
}
