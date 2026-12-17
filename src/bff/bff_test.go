package main

import (
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/go-jose/go-jose/v4"
)

const ssoToken = "the-aic-session-token"

func authID(journey string) string {
	c := base64.RawURLEncoding.EncodeToString([]byte(`{"authIndexType":"service","authIndexValue":"` + journey + `"}`))
	return "h." + c + ".s"
}

// site is a BFF between a stand-in AIC and a stand-in frontend.
type site struct {
	t             *testing.T
	bff           *httptest.Server
	b             *BFF
	calls         []*http.Request // journey calls that reached AIC
	frontendCooks string
	signedOut     string
	refuseCode    bool
	name          string // what the ID token says
	session       string // the AIC session the last journey call carried
	ended         bool   // AIC no longer knows the session
	issuer        string
	key           *rsa.PrivateKey // signs AIC's tokens
	consent       url.Values      // the last consent AIC received, with the request it was for
	saved         string          // the last profile step sent back
	badEmail      bool
	concierge     *fakeConcierge
	dead          map[string]bool // AIC sessions that have ended
	revokeMu      sync.Mutex
	revoked       []string // user/agent pairs AIC was asked to revoke
	adminAuth     string   // what the last revoke was authorized with
}

func newSite(t *testing.T) *site {
	s := &site{t: t, name: "Ana <b>", dead: map[string]bool{}}
	key, _ := rsa.GenerateKey(rand.Reader, 2048)
	var asked url.Values
	mux := http.NewServeMux()
	aic := httptest.NewServer(mux)
	issuer := aic.URL + "/am/oauth2/realms/root/realms/alpha"
	s.issuer, s.key = issuer, key
	const o, j = "/am/oauth2/realms/root/realms/alpha", "/am/json/realms/root/realms/alpha"
	mux.HandleFunc(o+"/.well-known/openid-configuration", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, 200, map[string]any{"issuer": issuer, "authorization_endpoint": issuer + "/authorize",
			"token_endpoint": issuer + "/access_token", "jwks_uri": issuer + "/keys",
			"id_token_signing_alg_values_supported": []string{"RS256"}})
	})
	mux.HandleFunc(o+"/keys", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, 200, jose.JSONWebKeySet{Keys: []jose.JSONWebKey{{Key: key.Public(), KeyID: "k", Algorithm: "RS256", Use: "sig"}}})
	})
	mux.HandleFunc(j+"/serverinfo/*", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, 200, map[string]string{"cookieName": "aic"})
	})
	mux.HandleFunc(j+"/authenticate", func(w http.ResponseWriter, r *http.Request) {
		s.calls = append(s.calls, r)
		body, _ := io.ReadAll(r.Body)
		s.session = ""
		if c, err := r.Cookie("aic"); err == nil {
			s.session = c.Value
		}
		if s.ended {
			writeJSON(w, 401, map[string]any{"code": 401, "message": "Login failure"})
			return
		}
		if r.URL.Query().Get("authIndexValue") == "Cymbal-Contact" || s.badEmail {
			writeJSON(w, 200, contactStep(s.badEmail))
			return
		}
		if strings.Contains(string(body), `"type":"StringAttributeInputCallback"`) {
			s.saved = string(body)
			writeJSON(w, 200, map[string]string{"successUrl": "/enduser", "realm": "/alpha"})
			return
		}
		if strings.Contains(string(body), "save") {
			writeJSON(w, 200, map[string]string{"successUrl": "/enduser", "realm": "/alpha"})
			return
		}
		if strings.Contains(string(body), "right") {
			writeJSON(w, 200, map[string]string{"tokenId": ssoToken, "successUrl": "/enduser", "realm": "/alpha"})
			return
		}
		writeJSON(w, 200, map[string]any{"authId": authID("Cymbal-SignIn"), "callbacks": []any{}})
	})
	mux.HandleFunc(j+"/sessions/", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("_action") == "validate" {
			writeJSON(w, 200, map[string]bool{"valid": !s.dead[r.Header.Get("aic")]})
			return
		}
		s.signedOut = r.Header.Get("aic")
		writeJSON(w, 200, map[string]string{})
	})
	mux.HandleFunc("POST /am/oauth2/access_token", func(w http.ResponseWriter, r *http.Request) {
		r.ParseForm()
		if r.Form.Get("client_id") != "service-account" || r.Form.Get("scope") != "fr:am:*" || r.Form.Get("assertion") == "" {
			writeJSON(w, 400, map[string]string{"error": "invalid_grant"})
			return
		}
		writeJSON(w, 200, map[string]any{"access_token": "admin-token", "expires_in": 900})
	})
	mux.HandleFunc("DELETE "+j+"/users/{user}/oauth2/applications/{client}", func(w http.ResponseWriter, r *http.Request) {
		s.revokeMu.Lock()
		defer s.revokeMu.Unlock()
		s.adminAuth = r.Header.Get("Authorization")
		s.revoked = append(s.revoked, r.PathValue("user")+" "+r.PathValue("client"))
		writeJSON(w, 200, map[string]string{"_id": r.PathValue("client")})
	})
	mux.HandleFunc(o+"/authorize", func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost {
			r.ParseForm()
			s.consent = r.Form
			c, err := r.Cookie("aic")
			if err != nil || r.PostForm.Get("decision") != "allow" || r.PostForm.Get("csrf") != c.Value {
				http.Error(w, "no consent", 400)
				return
			}
			http.Redirect(w, r, r.Form.Get("redirect_uri")+"?code=agent-code&iss="+url.QueryEscape(issuer), http.StatusFound)
			return
		}
		asked = r.URL.Query()
		if c, err := r.Cookie("aic"); err != nil || c.Value != ssoToken || s.refuseCode {
			http.Redirect(w, r, "/login", http.StatusFound)
			return
		}
		http.Redirect(w, r, asked.Get("redirect_uri")+"?code=c1&state="+asked.Get("state"), http.StatusFound)
	})
	mux.HandleFunc(o+"/access_token", func(w http.ResponseWriter, r *http.Request) {
		id, secret, _ := r.BasicAuth()
		sum := sha256.Sum256([]byte(r.FormValue("code_verifier")))
		if id != "cymbal-bff" || secret != "shh" || r.FormValue("code") != "c1" ||
			base64.RawURLEncoding.EncodeToString(sum[:]) != asked.Get("code_challenge") {
			writeJSON(w, 400, map[string]string{"error": "invalid_grant"})
			return
		}
		signer, _ := jose.NewSigner(jose.SigningKey{Algorithm: jose.RS256, Key: jose.JSONWebKey{Key: key, KeyID: "k"}}, nil)
		claims, _ := json.Marshal(map[string]any{"iss": issuer, "aud": "cymbal-bff", "sub": "user-1", "nonce": asked.Get("nonce"),
			"exp": time.Now().Add(time.Minute).Unix(), "name": s.name, "given_name": s.name, "email": "ana@example.com"})
		sig, _ := signer.Sign(claims)
		raw, _ := sig.CompactSerialize()
		writeJSON(w, 200, map[string]any{"access_token": "a", "token_type": "Bearer", "id_token": raw})
	})
	front := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.frontendCooks = r.Header.Get("Cookie")
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("X-Order-Report", "private")
		io.WriteString(w, `<html><head></head><body><nav data-slot="header-nav"></nav></body></html>`)
	}))
	s.bff = httptest.NewUnstartedServer(nil)
	public, _ := url.Parse("http://" + s.bff.Listener.Addr().String())
	frontURL, _ := url.Parse(front.URL)
	s.concierge = newFakeConcierge(t)
	s.b = newBFF(config{publicURL: public, frontend: frontURL, issuer: issuer, clientID: "cymbal-bff", clientSecret: "shh",
		sessionTTL: time.Hour, agents: []string{testAgent}, concierge: s.concierge.srv.URL,
		webhookSecret: "hook-secret", serviceAccountID: "sa-1", serviceAccountKey: testServiceAccountKey(key)}, newSessionStore(""), newKVStore(""))
	s.bff.Config.Handler = s.b.routes()
	s.bff.Start()
	t.Cleanup(func() { s.bff.Close(); front.Close(); aic.Close() })
	return s
}

func (s *site) do(method, path, body, cookie string, change ...func(*http.Request)) (*http.Response, string) {
	s.t.Helper()
	r, _ := http.NewRequest(method, s.bff.URL+path, strings.NewReader(body))
	r.Header.Set("Origin", s.bff.URL)
	r.Header.Set("Content-Type", "application/json")
	if cookie != "" {
		r.Header.Set("Cookie", cookie)
	}
	for _, c := range change {
		c(r)
	}
	res, err := http.DefaultTransport.RoundTrip(r)
	if err != nil {
		s.t.Fatal(err)
	}
	defer res.Body.Close()
	out, _ := io.ReadAll(res.Body)
	return res, string(out)
}

const step = relayJSONPath + "/authenticate"

func signInBody(journey string) string {
	return `{"authId":"` + authID(journey) + `","callbacks":["right"]}`
}

func (s *site) signIn(cookie string) string {
	s.t.Helper()
	res, body := s.do("POST", step, signInBody("Cymbal-SignIn"), cookie)
	if res.StatusCode != 200 || len(res.Cookies()) != 1 {
		s.t.Fatalf("sign-in: HTTP %d %s", res.StatusCode, body)
	}
	return res.Cookies()[0].Name + "=" + res.Cookies()[0].Value
}

func TestOnlyOurJourneysAreRelayed(t *testing.T) {
	s := newSite(t)
	for name, c := range map[string]struct{ path, body string }{
		"start another journey":       {step + "?authIndexType=service&authIndexValue=Login", ""},
		"start the default journey":   {step, ""},
		"continue another journey":    {step, signInBody("Login")},
		"another, behind a good name": {step + "?authIndexValue=Cymbal-SignIn", signInBody("Login")},
		"unreadable step":             {step, `{"authId":"x"}`},
	} {
		if res, _ := s.do("POST", c.path, c.body, ""); res.StatusCode != http.StatusForbidden {
			t.Errorf("%s: HTTP %d, want 403", name, res.StatusCode)
		}
	}
	for _, p := range []string{"/am/json/realms/root/realms/alpha/users/x", "/am/oauth2/realms/root/realms/alpha/authorize", "/am/console"} {
		if res, _ := s.do("GET", p, "", ""); res.StatusCode != http.StatusNotFound {
			t.Errorf("%s: HTTP %d, want 404", p, res.StatusCode)
		}
	}
	if len(s.calls) != 0 {
		t.Errorf("%d calls reached AIC", len(s.calls))
	}
}

func TestOtherSitesAreRefused(t *testing.T) {
	s := newSite(t)
	evil := func(r *http.Request) { r.Header.Set("Origin", "https://evil.example") }
	none := func(r *http.Request) { r.Header.Del("Origin") }
	plain := func(r *http.Request) { r.Header.Set("Content-Type", "text/plain") }
	for _, change := range []func(*http.Request){evil, none, plain} {
		if res, _ := s.do("POST", step, signInBody("Cymbal-SignIn"), "", change); res.StatusCode != http.StatusForbidden {
			t.Errorf("step: HTTP %d, want 403", res.StatusCode)
		}
	}
	if res, _ := s.do("POST", "/bff/logout", "", "", evil); res.StatusCode != http.StatusForbidden {
		t.Errorf("sign-out: HTTP %d, want 403", res.StatusCode)
	}
}

func TestStartSendsOnlyTheJourney(t *testing.T) {
	s := newSite(t)
	res, body := s.do("POST", step+"?authIndexType=service&authIndexValue=Cymbal-SignIn&ForceAuth=true", "", "aic=planted; bff=x")
	if res.StatusCode != 200 || !strings.Contains(body, "authId") {
		t.Fatalf("HTTP %d %s", res.StatusCode, body)
	}
	if got := s.calls[0].URL.RawQuery; got != "authIndexType=service&authIndexValue=Cymbal-SignIn" {
		t.Errorf("query sent to AIC: %s", got)
	}
	if c := s.calls[0].Header.Get("Cookie"); c != "" {
		t.Errorf("the browser's cookies reached AIC: %s", c)
	}
}

func TestSignInKeepsTheTokenAndStartsAFreshSession(t *testing.T) {
	s := newSite(t)
	res, body := s.do("POST", step, signInBody("Cymbal-SignIn"), "")
	c := res.Cookies()[0]
	if strings.Contains(body, ssoToken) || strings.Contains(c.String(), ssoToken) {
		t.Error("the AIC session token reached the browser")
	}
	if !strings.Contains(body, `"successUrl"`) || !strings.Contains(body, `"tokenId"`) {
		t.Errorf("the SDK can't see this as a success: %s", body)
	}
	if !c.HttpOnly || c.SameSite != http.SameSiteLaxMode {
		t.Errorf("cookie: %s", c)
	}
	first := "bff=" + c.Value
	second := s.signIn(first)
	if second == first {
		t.Error("signing in kept the session id")
	}
	if old, _ := s.b.sessions.Get(c.Value); old != nil {
		t.Error("the old session still works")
	}
}

func TestFailedSignInLeavesNothingBehind(t *testing.T) {
	s := newSite(t)
	s.refuseCode = true
	res, body := s.do("POST", step, signInBody("Cymbal-SignIn"), "")
	if res.StatusCode != http.StatusBadGateway || len(res.Cookies()) != 0 || strings.Contains(body, ssoToken) {
		t.Errorf("HTTP %d, cookies %v, %s", res.StatusCode, res.Cookies(), body)
	}
	if s.signedOut != ssoToken {
		t.Error("the AIC session was left open")
	}
}

func TestPagesAndSignOut(t *testing.T) {
	s := newSite(t)
	res, page := s.do("GET", "/", "", "")
	if !strings.Contains(page, `data-journey="Cymbal-SignIn"`) || !strings.Contains(page, `data-journey="Cymbal-Register"`) {
		t.Errorf("no sign-in on the page: %s", page)
	}
	if res.Header.Get("X-Order-Report") != "" {
		t.Error("the order report reached the browser")
	}
	cookie := s.signIn("")
	res, page = s.do("GET", "/", "", cookie+"; invest_session-id=p1")
	if !strings.Contains(page, "Ana &lt;b&gt;") || strings.Contains(page, "Cymbal-SignIn") ||
		!strings.Contains(page, `data-journey="Cymbal-Contact"`) {
		t.Errorf("signed-in page: %s", page)
	}
	if s.frontendCooks != "invest_session-id=p1" {
		t.Errorf("cookies sent to the frontend: %s", s.frontendCooks)
	}
	if res.Header.Get("Cache-Control") != "private, no-store" {
		t.Error("a page that names the client may be stored")
	}
	res, _ = s.do("POST", "/bff/logout", "", cookie)
	if res.StatusCode != http.StatusSeeOther || s.signedOut != ssoToken || len(res.Cookies()) != 2 {
		t.Errorf("sign-out: HTTP %d, AIC %q, cookies %v", res.StatusCode, s.signedOut, res.Cookies())
	}
	if _, page = s.do("GET", "/", "", cookie); !strings.Contains(page, `data-journey="Cymbal-SignIn"`) {
		t.Error("the session survived sign-out")
	}
}

func TestProfileChangesNeedASignedInClient(t *testing.T) {
	s := newSite(t)
	for _, j := range []string{"Cymbal-Contact", "Cymbal-Password"} {
		if res, _ := s.do("POST", step+"?authIndexValue="+j, "", ""); res.StatusCode != http.StatusForbidden {
			t.Errorf("start %s signed out: HTTP %d, want 403", j, res.StatusCode)
		}
		if res, _ := s.do("POST", step, signInBody(j), ""); res.StatusCode != http.StatusForbidden {
			t.Errorf("continue %s signed out: HTTP %d, want 403", j, res.StatusCode)
		}
	}
	if len(s.calls) != 0 {
		t.Errorf("%d calls reached AIC", len(s.calls))
	}
}

func TestProfileChangeActsOnTheSessionAndUpdatesTheName(t *testing.T) {
	s := newSite(t)
	cookie := s.signIn("")
	if res, _ := s.do("POST", step+"?authIndexValue=Cymbal-Contact", "", cookie); res.StatusCode != 200 {
		t.Fatalf("start: HTTP %d", res.StatusCode)
	}
	if got := s.calls[len(s.calls)-1].URL.RawQuery; s.session != ssoToken || !strings.Contains(got, "ForceAuth=true") {
		t.Errorf("AIC got session %q and query %s", s.session, got)
	}
	s.name = "Bea"
	res, body := s.do("POST", step, `{"authId":"`+authID("Cymbal-Contact")+`","callbacks":["save"]}`, cookie)
	if res.StatusCode != 200 || !strings.Contains(body, "successUrl") || strings.Contains(body, ssoToken) {
		t.Fatalf("save: HTTP %d %s", res.StatusCode, body)
	}
	if _, page := s.do("GET", "/", "", cookie); !strings.Contains(page, "Bea") {
		t.Error("the page still has the old name")
	}
	// Signing in doesn't carry the old session along.
	s.signIn(cookie)
	if s.session != "" {
		t.Error("sign-in was sent with a session")
	}
}

func TestAnEndedAICSessionEndsOurs(t *testing.T) {
	s := newSite(t)
	cookie := s.signIn("")
	s.ended = true
	if res, body := s.do("POST", step+"?authIndexValue=Cymbal-Contact", "", cookie); res.StatusCode != 403 || !strings.Contains(body, "Sign in again") {
		t.Errorf("HTTP %d %s", res.StatusCode, body)
	}
	if _, page := s.do("GET", "/", "", cookie); !strings.Contains(page, "Cymbal-SignIn") {
		t.Error("the page still shows a signed-in client")
	}
}

// testServiceAccountKey is a private JWK for the BFF's service account.
func testServiceAccountKey(key *rsa.PrivateKey) string {
	raw, _ := json.Marshal(jose.JSONWebKey{Key: key, KeyID: "sa", Algorithm: "RS256", Use: "sig"})
	return string(raw)
}
