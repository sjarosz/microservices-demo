package main

import (
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"
)

const testIssuer = "https://idp.test:443/am/oauth2/realms/root/realms/alpha"

// With an issuer: protected resource metadata names it, poppy.json describes the scopes, Session JWTs are addressed
// to the issuer, and a signed-out checkout is answered with a challenge that never reaches agentservice.
func TestPoppySignInChallenge(t *testing.T) {
	a := newTestAgent(t)
	b, h, last := newTestBFF(t, a)
	b.poppy.issuer = testIssuer
	b.poppy.verify.audience = testIssuer
	mux := h

	for path, resource := range map[string]string{
		"/.well-known/oauth-protected-resource":     "https://shop.test",
		"/.well-known/oauth-protected-resource/mcp": "https://shop.test/mcp",
	} {
		w := httptest.NewRecorder()
		b.poppy.resourceMetadata(resource)(w, httptest.NewRequest("GET", "https://shop.test"+path, nil))
		var m struct {
			Resource string   `json:"resource"`
			Servers  []string `json:"authorization_servers"`
			Scopes   []string `json:"scopes_supported"`
		}
		json.Unmarshal(w.Body.Bytes(), &m)
		if m.Resource != resource || len(m.Servers) != 1 || m.Servers[0] != testIssuer || len(m.Scopes) != len(poppyScopes) {
			t.Errorf("%s: %s", path, w.Body)
		}
	}

	w := httptest.NewRecorder()
	mux.ServeHTTP(w, httptest.NewRequest("GET", "https://shop.test/.well-known/poppy.json", nil))
	var doc struct {
		Org struct {
			Domain string `json:"domain"`
		} `json:"organization"`
		Auth struct {
			Scopes map[string]string         `json:"scopes"`
			Hints  map[string]map[string]any `json:"scope_hints"`
		} `json:"auth"`
		Web struct {
			Unscoped bool `json:"unscoped"`
		} `json:"web"`
	}
	json.Unmarshal(w.Body.Bytes(), &doc)
	if doc.Org.Domain != "shop.test" || !doc.Web.Unscoped || len(doc.Auth.Scopes) != len(poppyScopes) ||
		doc.Auth.Hints["orders:write"]["changes"] != "irreversible" || doc.Auth.Scopes["poppy:browser-sign-in"] == "" {
		t.Errorf("poppy.json: %s", w.Body)
	}

	call := func(aud, tool, token string) *httptest.ResponseRecorder {
		body := `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"` + tool + `","arguments":{}}}`
		r := poppyRequest("POST", "https://shop.test/mcp", a.sessionJWT(t, jwt{aud: aud, sid: "sid_" + tool}),
			strings.NewReader(body))
		if token != "" {
			r.Header.Set("Authorization", "Bearer "+token)
		}
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, r)
		return w
	}
	// The domain is no longer the audience.
	if w := call("https://shop.test", "view_cart", ""); w.Code != 400 || errorCode(t, w) != "invalid_session" {
		t.Errorf("aud = domain: %d %s", w.Code, w.Body)
	}
	if w := call(testIssuer, "view_cart", ""); w.Code != 200 || last() == nil {
		t.Errorf("aud = issuer: %d %s", w.Code, w.Body)
	}
	w = call(testIssuer, "checkout", "")
	if challenge := w.Header().Get("WWW-Authenticate"); w.Code != 401 || last() != nil ||
		!strings.Contains(challenge, `resource_metadata="https://shop.test/.well-known/oauth-protected-resource/mcp"`) ||
		!strings.Contains(challenge, `scope="`+checkoutScopes+`"`) || strings.Contains(challenge, "error=") {
		t.Errorf("signed-out checkout: %d %q %s", w.Code, challenge, w.Body)
	}
	w = call(testIssuer, "checkout", "some-token")
	if w.Code != 401 || !strings.Contains(w.Header().Get("WWW-Authenticate"), `error="invalid_token"`) || last() != nil {
		t.Errorf("with a token: %d %q", w.Code, w.Header().Get("WWW-Authenticate"))
	}
}

func TestIssuerFromEnv(t *testing.T) {
	for v, ok := range map[string]bool{"": true, testIssuer: true, "http://idp.test": false, "https://idp.test/?x": false} {
		if _, err := issuerFromEnv(v); (err == nil) != ok {
			t.Errorf("%q: %v", v, err)
		}
	}
}
