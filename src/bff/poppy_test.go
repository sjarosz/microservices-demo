package main

import (
	"crypto"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/go-jose/go-jose/v4"
)

// A test personal agent: its client metadata and key set are served over TLS, as a real one's would be.

type testAgent struct {
	srv      *httptest.Server
	clientID string
	es       *ecdsa.PrivateKey // signs delegations with ES256 (kid "es")
	rs       *rsa.PrivateKey   // signs delegations with PS384 (kid "rs")
	other    *ecdsa.PrivateKey // not in the key set
}

func newTestAgent(t *testing.T) *testAgent {
	t.Helper()
	a := &testAgent{}
	a.es, _ = ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	a.other, _ = ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	a.rs, _ = rsa.GenerateKey(rand.Reader, 2048)
	a.srv = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		base := a.srv.URL
		switch r.URL.Path {
		case "/agent.json":
			json.NewEncoder(w).Encode(map[string]any{"client_id": base + "/agent.json", "client_name": "Test agent",
				"jwks_uri": base + "/jwks.json", "token_endpoint_auth_method": "private_key_jwt"})
		case "/wrong-id.json":
			json.NewEncoder(w).Encode(map[string]any{"client_id": base + "/agent.json", "jwks_uri": base + "/jwks.json"})
		case "/foreign-jwks.json":
			json.NewEncoder(w).Encode(map[string]any{"client_id": base + "/foreign-jwks.json",
				"jwks_uri": "https://keys.elsewhere.example/jwks.json"})
		case "/moved.json":
			http.Redirect(w, r, "/agent.json", http.StatusFound)
		case "/jwks.json":
			json.NewEncoder(w).Encode(jose.JSONWebKeySet{Keys: []jose.JSONWebKey{
				{Key: &a.es.PublicKey, KeyID: "es", Algorithm: "ES256", Use: "sig"},
				{Key: &a.rs.PublicKey, KeyID: "rs", Algorithm: "PS384", Use: "sig"},
			}})
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(a.srv.Close)
	a.clientID = a.srv.URL + "/agent.json"
	return a
}

func (a *testAgent) roots() *x509.CertPool {
	p := x509.NewCertPool()
	p.AddCert(a.srv.Certificate())
	return p
}

func sign(t *testing.T, alg jose.SignatureAlgorithm, key any, typ string, hdr map[string]any, claims any) string {
	t.Helper()
	opts := (&jose.SignerOptions{}).WithType(jose.ContentType(typ))
	for k, v := range hdr {
		opts = opts.WithHeader(jose.HeaderKey(k), v)
	}
	s, err := jose.NewSigner(jose.SigningKey{Algorithm: alg, Key: key}, opts)
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(claims)
	jws, err := s.Sign(raw)
	if err != nil {
		t.Fatal(err)
	}
	out, _ := jws.CompactSerialize()
	return out
}

// jwt describes one Session JWT; the zero value of each field means "as a correct agent would send it".
type jwt struct {
	iss, aud, sid, sub, htm, htu string
	iat                          time.Time
	ath                          string
	dlgAlg                       jose.SignatureAlgorithm
	dlgKid                       string
	dlgIat, dlgExp               time.Time
	noDelegation                 bool // sign the Session JWT with the agent's own key
	wrongKid                     bool
	dlgTyp                       string
}

func (a *testAgent) sessionJWT(t *testing.T, j jwt) string {
	t.Helper()
	or := func(v, def string) string {
		if v == "" {
			return def
		}
		return v
	}
	now := time.Now()
	if j.iat.IsZero() {
		j.iat = now
	}
	if j.dlgIat.IsZero() {
		j.dlgIat = now.Add(-time.Hour)
	}
	if j.dlgExp.IsZero() {
		j.dlgExp = now.Add(time.Hour)
	}
	iss := or(j.iss, a.clientID)
	claims := map[string]any{"iss": iss, "aud": or(j.aud, "https://shop.test"), "sid": or(j.sid, "sid_1"),
		"sub": or(j.sub, "usr_1"), "htm": or(j.htm, "POST"), "htu": or(j.htu, "https://shop.test/mcp"),
		"iat": j.iat.Unix(), "jti": randomToken()}
	if j.ath != "" {
		claims["ath"] = j.ath
	}
	if j.noDelegation {
		return sign(t, jose.ES256, a.es, "poppy-session+jwt", map[string]any{"kid": "es"}, claims)
	}
	delegated, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	pub := jose.JSONWebKey{Key: &delegated.PublicKey}
	thumb, _ := pub.Thumbprint(crypto.SHA256)
	alg, kid := j.dlgAlg, j.dlgKid
	var signer any = a.es
	if alg == "" {
		alg = jose.ES256
	}
	if alg == jose.PS384 {
		signer = a.rs
		kid = or(kid, "rs")
	}
	if kid == "unknown" {
		signer = a.other
	}
	kid = or(kid, "es")
	dlg := sign(t, alg, signer, or(j.dlgTyp, "poppy-delegation+jwt"), map[string]any{"kid": kid}, map[string]any{
		"iss": iss, "cnf": map[string]any{"jwk": pub}, "iat": j.dlgIat.Unix(), "exp": j.dlgExp.Unix(),
		"jti": randomToken()})
	headerKid := base64.RawURLEncoding.EncodeToString(thumb)
	if j.wrongKid {
		headerKid = "not-the-thumbprint"
	}
	return sign(t, jose.ES256, delegated, "poppy-session+jwt", map[string]any{"kid": headerKid, "poppy_dlg": dlg}, claims)
}

// newTestBFF returns the BFF's Poppy routes, with a stand-in for agentservice; last() is the request it last got.
func newTestBFF(t *testing.T, a *testAgent) (b *BFF, h http.Handler, last func() *http.Request) {
	t.Helper()
	public, _ := url.Parse("https://shop.test")
	cfg := config{publicURL: public, sessionTTL: 8 * time.Hour}
	b = &BFF{cfg: cfg, sessions: newSessionStore("")}
	b.poppy = &poppy{verify: newPoppyVerifier(public, true, a.roots()), store: newKVStore(""), ttl: 2 * time.Hour,
		public: "https://shop.test", internal: "internal-secret", domain: "shop.test"}
	var seen *http.Request
	backend := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { seen = r.Clone(r.Context()) })
	mux := http.NewServeMux()
	mux.Handle("/mcp", b.poppy.mcp(backend))
	mux.HandleFunc("GET /.well-known/poppy.json", b.poppy.serveDocument)
	mux.HandleFunc("GET /poppy/browser-session", b.browserSessionPage)
	mux.HandleFunc("POST /poppy/browser-session", b.joinBrowserSession)
	mux.HandleFunc("POST /poppy/browser-session/authorize", b.authorizeBrowserSession)
	return b, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seen = nil
		mux.ServeHTTP(w, r)
	}), func() *http.Request { return seen }
}

func poppyRequest(method, target, session string, body io.Reader) *http.Request {
	r := httptest.NewRequest(method, target, body)
	r.Header.Set("Poppy-Version", "1.0")
	if session != "" {
		r.Header.Set("Poppy-Session", session)
	}
	return r
}

func errorCode(t *testing.T, w *httptest.ResponseRecorder) string {
	t.Helper()
	var e struct {
		Error string `json:"error"`
	}
	json.Unmarshal(w.Body.Bytes(), &e)
	return e.Error
}

func TestPoppyDocument(t *testing.T) {
	_, h, _ := newTestBFF(t, newTestAgent(t))
	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest("GET", "https://shop.test/.well-known/poppy.json", nil))
	var doc struct {
		Version string `json:"protocol_version"`
		Org     struct {
			Domain string `json:"domain"`
		} `json:"organization"`
		APIs []struct{ Type, URL string } `json:"apis"`
		Web  struct {
			Endpoint string `json:"browser_session_endpoint"`
		} `json:"web"`
		Auth any `json:"auth"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &doc); err != nil || w.Code != 200 {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	if doc.Version != "1.0" || doc.Org.Domain != "shop.test" || len(doc.APIs) != 1 || doc.APIs[0].Type != "mcp" ||
		doc.APIs[0].URL != "https://shop.test/mcp" || doc.Web.Endpoint != "https://shop.test/poppy/browser-session" ||
		doc.Auth != nil {
		t.Fatalf("unexpected document: %s", w.Body)
	}
}

func TestCompanyDomain(t *testing.T) {
	for in, want := range map[string]string{"https://Shop.Test": "shop.test", "https://shop.test:443": "shop.test",
		"https://localhost:8443": "localhost:8443", "http://localhost:8080": "localhost:8080"} {
		u, _ := url.Parse(in)
		if got := companyDomain(u); got != want {
			t.Errorf("companyDomain(%s) = %s, want %s", in, got, want)
		}
	}
}

func TestPoppySessionVerification(t *testing.T) {
	a := newTestAgent(t)
	_, h, _ := newTestBFF(t, a)
	cases := []struct {
		name    string
		j       jwt
		mutate  func(r *http.Request)
		status  int
		errCode string
	}{
		{name: "valid ES256 delegation", status: 200},
		{name: "valid PS384 delegation", j: jwt{dlgAlg: jose.PS384}, status: 200},
		{name: "htu with another case and the default port", j: jwt{htu: "HTTPS://Shop.Test:443/mcp"}, status: 200},
		{name: "no Poppy-Version", mutate: func(r *http.Request) { r.Header.Del("Poppy-Version") }, status: 400, errCode: "version_unsupported"},
		{name: "Poppy 2.0", mutate: func(r *http.Request) { r.Header.Set("Poppy-Version", "2.0") }, status: 400, errCode: "version_unsupported"},
		{name: "no Session header", mutate: func(r *http.Request) { r.Header.Del("Poppy-Session") }, status: 400, errCode: "invalid_session"},
		{name: "signed by the agent's own key", j: jwt{noDelegation: true}, status: 400, errCode: "invalid_session"},
		{name: "kid is not the thumbprint", j: jwt{wrongKid: true}, status: 400, errCode: "invalid_session"},
		{name: "delegation by a key not in jwks_uri", j: jwt{dlgKid: "unknown"}, status: 400, errCode: "invalid_session"},
		{name: "delegation with the wrong typ", j: jwt{dlgTyp: "JWT"}, status: 400, errCode: "invalid_session"},
		{name: "delegation expired", j: jwt{dlgExp: time.Now().Add(-time.Minute)}, status: 400, errCode: "invalid_session"},
		{name: "delegation longer than 24 hours", j: jwt{dlgIat: time.Now().Add(-time.Hour), dlgExp: time.Now().Add(24 * time.Hour)}, status: 400, errCode: "invalid_session"},
		{name: "another Company's audience", j: jwt{aud: "https://other.test"}, status: 400, errCode: "invalid_session"},
		{name: "audience with a trailing slash", j: jwt{aud: "https://shop.test/"}, status: 400, errCode: "invalid_session"},
		{name: "htu for another path", j: jwt{htu: "https://shop.test/poppy/browser-session/authorize"}, status: 400, errCode: "invalid_session"},
		{name: "htu for another host", j: jwt{htu: "https://evil.test/mcp"}, status: 400, errCode: "invalid_session"},
		{name: "htm for another method", j: jwt{htm: "GET"}, status: 400, errCode: "invalid_session"},
		{name: "iat too old", j: jwt{iat: time.Now().Add(-5 * time.Minute)}, status: 400, errCode: "invalid_session"},
		{name: "iat in the future", j: jwt{iat: time.Now().Add(5 * time.Minute)}, status: 400, errCode: "invalid_session"},
		{name: "sid with characters not allowed", j: jwt{sid: "a b"}, status: 400, errCode: "invalid_session"},
		{name: "ath without an access token", j: jwt{ath: "abc"}, status: 400, errCode: "invalid_session"},
		{name: "client_id differs from the metadata's", j: jwt{iss: a.srv.URL + "/wrong-id.json"}, status: 400, errCode: "invalid_session"},
		{name: "jwks_uri on another domain", j: jwt{iss: a.srv.URL + "/foreign-jwks.json"}, status: 400, errCode: "invalid_session"},
		{name: "client metadata behind a redirect", j: jwt{iss: a.srv.URL + "/moved.json"}, status: 400, errCode: "invalid_session"},
		{name: "an access token", mutate: func(r *http.Request) { r.Header.Set("Authorization", "Bearer abc") }, status: 401, errCode: "invalid_token"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			r := poppyRequest("POST", "https://shop.test/mcp", a.sessionJWT(t, c.j), strings.NewReader(`{}`))
			if c.mutate != nil {
				c.mutate(r)
			}
			w := httptest.NewRecorder()
			h.ServeHTTP(w, r)
			if w.Code != c.status || (c.errCode != "" && errorCode(t, w) != c.errCode) {
				t.Fatalf("got %d %s, want %d %s", w.Code, strings.TrimSpace(w.Body.String()), c.status, c.errCode)
			}
		})
	}
}

func TestPoppyMCPCarts(t *testing.T) {
	a := newTestAgent(t)
	_, h, seen := newTestBFF(t, a)
	call := func(j jwt, extra map[string]string) *http.Request {
		t.Helper()
		session := ""
		if j.sid != "" {
			session = a.sessionJWT(t, j)
		}
		r := httptest.NewRequest("POST", "https://shop.test/mcp", strings.NewReader(`{}`))
		if session != "" {
			r.Header.Set("Poppy-Version", "1.0")
			r.Header.Set("Poppy-Session", session)
		}
		for k, v := range extra {
			r.Header.Set(k, v)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != 200 {
			t.Fatalf("%d %s", w.Code, w.Body)
		}
		if seen() == nil {
			t.Fatal("the request did not reach agentservice")
		}
		return seen()
	}
	first := call(jwt{sid: "sid_a"}, nil)
	cart := first.Header.Get(poppyCartHeader)
	if !regexp.MustCompile(`^[0-9a-f-]{36}$`).MatchString(cart) || first.Header.Get(internalTokenHdr) != "internal-secret" {
		t.Fatalf("agentservice was not told the Session's cart: %v", first.Header)
	}
	if first.Header.Get("Poppy-Session") != "" || first.Header.Get("Poppy-Version") != "" {
		t.Fatal("the Session JWT went past the BFF")
	}
	if again := call(jwt{sid: "sid_a"}, nil); again.Header.Get(poppyCartHeader) != cart {
		t.Fatal("the same Session got another cart")
	}
	if other := call(jwt{sid: "sid_b"}, nil); other.Header.Get(poppyCartHeader) == cart {
		t.Fatal("another Session shares the cart")
	}
	if otherUser := call(jwt{sid: "sid_a", sub: "usr_2"}, nil); otherUser.Header.Get(poppyCartHeader) == cart {
		t.Fatal("another User with the same sid shares the cart")
	}
	plain := call(jwt{}, map[string]string{poppyCartHeader: cart, internalTokenHdr: "guess"})
	if plain.Header.Get(poppyCartHeader) != "" || plain.Header.Get(internalTokenHdr) != "" {
		t.Fatal("a client set the internal headers itself")
	}
}

func TestPoppyBrowserJoin(t *testing.T) {
	a := newTestAgent(t)
	b, h, seen := newTestBFF(t, a)

	open := func() (code string, join *http.Cookie) {
		t.Helper()
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest("GET", "https://shop.test/poppy/browser-session", nil))
		if w.Code != 200 || w.Header().Get("Cache-Control") != "no-store" ||
			w.Header().Get("Content-Security-Policy") != "frame-ancestors 'none'" ||
			w.Header().Get("Cross-Origin-Opener-Policy") != "same-origin" {
			t.Fatalf("step 1: %d %v", w.Code, w.Header())
		}
		m := regexp.MustCompile(`name="code" value="(bc_[A-Za-z0-9_-]+)"`).FindStringSubmatch(w.Body.String())
		cookies := w.Result().Cookies()
		if m == nil || len(cookies) != 1 || cookies[0].Name != "__Host-poppy_join" || !cookies[0].HttpOnly ||
			!cookies[0].Secure || cookies[0].SameSite != http.SameSiteStrictMode || cookies[0].Path != "/" {
			t.Fatalf("step 1 gave no code or a weak join cookie: %v", cookies)
		}
		return m[1], cookies[0]
	}
	authorize := func(code, sid string) int {
		t.Helper()
		body := strings.NewReader(`{"code":"` + code + `"}`)
		r := poppyRequest("POST", "https://shop.test/poppy/browser-session/authorize",
			a.sessionJWT(t, jwt{sid: sid, htu: "https://shop.test/poppy/browser-session/authorize"}), body)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w.Code
	}
	submit := func(code string, join *http.Cookie) *httptest.ResponseRecorder {
		t.Helper()
		r := httptest.NewRequest("POST", "https://shop.test/poppy/browser-session",
			strings.NewReader(url.Values{"code": {code}}.Encode()))
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		if join != nil {
			r.AddCookie(join)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w
	}

	// An unauthorized code fails, and is used up by trying.
	code, join := open()
	if w := submit(code, join); w.Code != 400 {
		t.Fatalf("an unauthorized code joined: %d", w.Code)
	}
	if authorize(code, "sid_j") != 400 {
		t.Fatal("a submitted code could still be authorized")
	}

	// A code authorizes once, and only the browser that loaded it can submit it.
	code, join = open()
	if got := authorize(code, "sid_j"); got != 204 {
		t.Fatalf("step 2: %d", got)
	}
	if authorize(code, "sid_j") != 400 {
		t.Fatal("a code was authorized twice")
	}
	_, otherJoin := open()
	if w := submit(code, otherJoin); w.Code != 400 {
		t.Fatalf("another browser's join cookie was accepted: %d", w.Code)
	}

	// The happy path: the browser gets a shop session and the Session's cart.
	code, join = open()
	if authorize(code, "sid_j") != 204 {
		t.Fatal("step 2 failed")
	}
	w := submit(code, join)
	if w.Code != http.StatusSeeOther || w.Header().Get("Location") != "/cart" {
		t.Fatalf("step 3: %d %s", w.Code, w.Body)
	}
	var cartCookie, shopCookie, cleared bool
	cart := ""
	for _, c := range w.Result().Cookies() {
		switch c.Name {
		case "shop_session-id":
			cartCookie, cart = true, c.Value
			if c.MaxAge > int(b.poppy.ttl.Seconds()) {
				t.Error("the cart cookie outlives the Session")
			}
		case "__Host-bff":
			shopCookie = c.Value != "" && c.MaxAge <= int(b.poppy.ttl.Seconds())
		case "__Host-poppy_join":
			cleared = c.MaxAge < 0
		}
	}
	if !cartCookie || !shopCookie || !cleared {
		t.Fatalf("step 3 cookies: %v", w.Result().Cookies())
	}
	if submit(code, join).Code != 400 {
		t.Fatal("a code joined twice")
	}

	// The cart the browser got is the one the Session's MCP calls use.
	r := poppyRequest("POST", "https://shop.test/mcp", a.sessionJWT(t, jwt{sid: "sid_j"}), strings.NewReader(`{}`))
	h.ServeHTTP(httptest.NewRecorder(), r)
	if seen() == nil || seen().Header.Get(poppyCartHeader) != cart {
		t.Fatalf("the browser's cart %s is not the Session's MCP cart", cart)
	}
}

// Behind PingGateway the join page and form come by route 17-poppy, with no gateway identity. A member's browser must
// keep its login there: gateway mode may not read the missing identity as "signed out", and the join must not replace
// the member's session with an assistant's.
func TestPoppyBrowserJoinBehindGateway(t *testing.T) {
	a := newTestAgent(t)
	b, inner, _ := newTestBFF(t, a)
	b.cfg.gatewayKey = []byte("0123456789abcdef0123456789abcdef")
	h := b.withGateway(inner)

	member := &Session{Sub: "member-1", Name: "Mia"}
	if _, err := b.save(http.Header{}, member); err != nil {
		t.Fatal(err)
	}
	bffCookie := &http.Cookie{Name: b.cookieName(), Value: member.ID}

	w := httptest.NewRecorder()
	r := httptest.NewRequest("GET", "https://shop.test/poppy/browser-session", nil)
	r.AddCookie(bffCookie)
	h.ServeHTTP(w, r)
	code := regexp.MustCompile(`name="code" value="(bc_[A-Za-z0-9_-]+)"`).FindStringSubmatch(w.Body.String())
	cookies := w.Result().Cookies()
	if w.Code != 200 || code == nil || len(cookies) != 1 || cookies[0].Name != "__Host-poppy_join" {
		t.Fatalf("the join page: %d, cookies %v", w.Code, cookies)
	}
	if s, err := b.sessions.Get(member.ID); err != nil || !s.signedIn() {
		t.Fatal("loading the join page signed the member out")
	}

	body := strings.NewReader(`{"code":"` + code[1] + `"}`)
	if w := httptest.NewRecorder(); func() int {
		h.ServeHTTP(w, poppyRequest("POST", "https://shop.test/poppy/browser-session/authorize",
			a.sessionJWT(t, jwt{sid: "sid_g", htu: "https://shop.test/poppy/browser-session/authorize"}), body))
		return w.Code
	}() != 204 {
		t.Fatal("authorize failed")
	}

	r = httptest.NewRequest("POST", "https://shop.test/poppy/browser-session",
		strings.NewReader(url.Values{"code": {code[1]}}.Encode()))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	r.AddCookie(bffCookie)
	r.AddCookie(cookies[0])
	w = httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != http.StatusSeeOther {
		t.Fatalf("join: %d %s", w.Code, w.Body)
	}
	for _, c := range w.Result().Cookies() {
		if c.Name == b.cookieName() {
			t.Fatalf("the join replaced the member's session: %v", c)
		}
	}
	if s, err := b.sessions.Get(member.ID); err != nil || s.Sub != "member-1" {
		t.Fatal("joining signed the member out")
	}
}

// The log names the call, and the MCP server still gets the whole body.
func TestMCPCall(t *testing.T) {
	for body, want := range map[string]string{
		`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"add_to_cart","arguments":{"product_id":"OLJCESPC7Z"}}}`: "tools/call add_to_cart",
		`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{}}`:                                                             "initialize",
		`{}`:       "-",
		`not json`: "-",
	} {
		r := httptest.NewRequest("POST", "https://shop.test/mcp", strings.NewReader(body))
		if got := mcpCall(r); got != want {
			t.Errorf("%s: %q, want %q", body, got, want)
		}
		if rest, _ := io.ReadAll(r.Body); string(rest) != body {
			t.Errorf("the body became %q", rest)
		}
	}
	if got := mcpCall(httptest.NewRequest("GET", "https://shop.test/mcp", nil)); got != "-" {
		t.Errorf("GET: %q", got)
	}
}
