package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"html/template"
	"log"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/coreos/go-oidc/v3/oidc"
)

// Personal agents, such as Muse, through Poppy: the Personal Agent Protocol 1.0 (https://personalagentprotocol.org).
// See docs/poppy.md. Cymbal names itself as the OAuth issuer, because AIC can't publish the metadata Poppy needs:
//
//	GET  /.well-known/poppy.json                      what the site offers agents
//	GET  /.well-known/oauth-protected-resource        names the issuer
//	GET  /.well-known/oauth-authorization-server      the issuer: /oauth/authorize here, the token endpoint in AIC
//	GET  /oauth/authorize                             an agent asks for access, in the client's own browser
//	GET  /connect                                     the client signs in with AIC, then decides
//	POST /connect                                     the decision
//	/poppy/conversations                              talking with Cymbal's concierge (conversations.go)
//
// AIC runs the sign-in and issues, refreshes and revokes the tokens, straight to the agent. The BFF only fetches the
// authorization code, because AIC would send it back under its own issuer name, which the agent must refuse.

const (
	agentSignIn = "Cymbal-AgentSignInPassword" // a password only: Cymbal-StepUp asks the phone for each high-risk action
	connectTTL  = 10 * time.Minute
	linkTTL     = 8 * time.Hour // AIC ends its session sooner; the link is worth nothing after that

	scopeRead   = "profile:read"
	scopeWrite  = "contact:write"
	scopeOrders = "orders:write"
)

type agentScope struct {
	name, forAgent, forClient, changes string
}

var agentScopes = []agentScope{
	{scopeRead, "See the client's name, email, phone and postal address. Needed to answer questions about their profile.",
		"See your name, email, phone and postal address", "none"},
	{scopeWrite, "Change the client's email or phone. Needed only to make a change they asked for.",
		"Change your email and phone", "reversible"},
	{scopeOrders, "Build the client's investment proposal and place orders, each one only after the client confirms it. " +
		"Needed to invest.", "Build your investment proposal, and place orders you confirm", "irreversible"},
}

type agents struct {
	public string // the site's address, and the issuer's name
	verify *poppyVerifier
	store  kvStore

	concierge *concierge // nil when no Company Agent is configured

	mu      sync.Mutex
	on      bool
	checked time.Time
}

// switchKey holds "on" or "off" in Redis: Poppy can be turned off and on while the site runs, for a before and after.
// Without the key it is on. See docs/poppy.md.
const switchKey = "bff:poppy:switch"

// poppyOn says whether the site offers Poppy now. It asks Redis at most every two seconds, and keeps the last answer
// if Redis can't be reached.
func (b *BFF) poppyOn(ctx context.Context) bool {
	a := b.agents
	if a == nil {
		return false
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if time.Since(a.checked) < 2*time.Second {
		return a.on
	}
	a.checked = time.Now()
	var v string
	found, err := a.store.get(ctx, switchKey, &v)
	if err != nil {
		log.Printf("agent switch: %v", err)
		return a.on
	}
	on := !found || v != "off"
	if on != a.on {
		log.Printf("agent: Poppy is %s", map[bool]string{true: "on", false: "off"}[on])
	}
	a.on = on
	return on
}

// whenOn serves h while Poppy is on. Otherwise the request goes to the site, as if Poppy had never been there.
func (b *BFF) whenOn(h http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !b.poppyOn(r.Context()) {
			b.page(w, r)
			return
		}
		h(w, r)
	}
}

// newAgents returns nil when the site accepts no agents: then none of this is served.
func newAgents(cfg config, store kvStore) *agents {
	if len(cfg.agents) == 0 {
		return nil
	}
	v := newPoppyVerifier(cfg.publicURL, false, nil)
	v.accepted = map[string]bool{}
	for _, id := range cfg.agents {
		v.accepted[id] = true
	}
	return &agents{public: cfg.publicURL.String(), verify: v, store: store, on: true, concierge: newConcierge(cfg.concierge, cfg.workloadToken)}
}

func (b *BFF) agentRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /.well-known/poppy.json", b.whenOn(b.poppyDocument))
	mux.HandleFunc("GET /.well-known/oauth-protected-resource", b.whenOn(b.resourceMetadata(b.agents.public)))
	mux.HandleFunc("GET /.well-known/oauth-authorization-server", b.whenOn(b.issuerMetadata))
	mux.HandleFunc("GET /oauth/authorize", b.whenOn(b.agentAuthorize))
	mux.HandleFunc("GET /connect", b.whenOn(b.connectPage))
	mux.HandleFunc("POST /connect", b.whenOn(b.connectDecision))
	mux.HandleFunc("/oauth/", b.whenOn(http.NotFound))
	mux.HandleFunc("POST "+sessionEndedPath, b.agentSessionEnded) // even while Poppy is off: access still has to end
	if b.agents.concierge != nil {
		b.conversationRoutes(mux)
	}
}

func scopeNames() []string {
	names := make([]string, len(agentScopes))
	for i, s := range agentScopes {
		names[i] = s.name
	}
	return names
}

// --- discovery (section 3) ----------------------------------------------------------------------------------------

func publicJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Access-Control-Allow-Origin", "*")
	writeJSON(w, http.StatusOK, v)
}

func (b *BFF) poppyDocument(w http.ResponseWriter, r *http.Request) {
	log.Printf("agent: poppy.json read by %q", r.UserAgent())
	scopes, hints := map[string]string{}, map[string]any{}
	for _, s := range agentScopes {
		scopes[s.name] = s.forAgent
		hints[s.name] = map[string]any{"changes": s.changes, "personal_data": true}
	}
	doc := map[string]any{
		"protocol_version": "1.0",
		"organization": map[string]any{"name": "Cymbal Investments", "domain": companyDomain(b.cfg.publicURL),
			"logo_uri": b.agents.public + "/static/icons/BrandMark.svg"},
		"auth": map[string]any{"scopes": scopes, "scope_hints": hints},
	}
	if b.agents.concierge != nil {
		doc["agent"] = map[string]any{"protocols": []any{map[string]any{"type": "poppy",
			"endpoint": b.agents.public + conversationsPath,
			"description": "Cymbal's concierge: the client's profile and contact details, Cymbal's funds and market " +
				"insights, and investing: building a proposal and placing orders the client confirms."}}}
	} else {
		doc["web"] = map[string]any{} // the site itself is all there is
	}
	publicJSON(w, doc)
}

func (b *BFF) resourceMetadata(resource string) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) {
		publicJSON(w, map[string]any{"resource": resource, "resource_name": "Cymbal Investments",
			"authorization_servers": []string{b.agents.public}, "scopes_supported": scopeNames(),
			"bearer_methods_supported": []string{"header"}})
	}
}

func (b *BFF) issuerMetadata(w http.ResponseWriter, _ *http.Request) {
	if err := b.aic.ready(); err != nil {
		log.Print(err)
		http.Error(w, "We can't reach sign-in right now.", http.StatusServiceUnavailable)
		return
	}
	publicJSON(w, map[string]any{
		"issuer":                                           b.agents.public,
		"authorization_endpoint":                           b.agents.public + "/oauth/authorize",
		"token_endpoint":                                   b.aic.oauth.Endpoint.TokenURL,
		"revocation_endpoint":                              b.cfg.issuer + "/token/revoke",
		"grant_types_supported":                            []string{"authorization_code", "refresh_token"},
		"response_types_supported":                         []string{"code"},
		"code_challenge_methods_supported":                 []string{"S256"},
		"scopes_supported":                                 scopeNames(),
		"token_endpoint_auth_methods_supported":            []string{"private_key_jwt"},
		"token_endpoint_auth_signing_alg_values_supported": []string{"ES256", "PS384"},
		"authorization_response_iss_parameter_supported":   true,
		"client_id_metadata_document_supported":            true,
		"protected_resources":                              []string{b.agents.public},
	})
}

// --- sign-in (section 4.2) ----------------------------------------------------------------------------------------

// connectRequest is one agent's request for access, from /oauth/authorize until the client decides. Its cookie ties
// it to the browser that opened it. Once the client has signed in, it also says who they are.
type connectRequest struct {
	Agent     string   `json:"agent"` // client_id
	AgentName string   `json:"agent_name"`
	Redirect  string   `json:"redirect"`
	Scopes    []string `json:"scopes"`
	State     string   `json:"state"`
	Challenge string   `json:"challenge"`

	Sub        string `json:"sub,omitempty"`
	Name       string `json:"name,omitempty"`
	AICSession string `json:"aic_session,omitempty"`
}

// agentLink says an agent is connected for a client, on which AIC session: its calls are accepted while the link lasts,
// the step up in the same browser runs on that session, and the link is removed when that session ends
// (sessionend.go).
type agentLink struct {
	AICSession string `json:"aic_session"`
}

// agentBrowser remembers, for one browser, which client signed in there for which agent. When the agent comes back
// to this browser for more access, the client steps up on their phone instead of typing the password again.
type agentBrowser map[string]string // agent (client_id) -> client (sub)

func agentBrowserKey(id string) string { return "bff:agent:browser:" + id }

func (b *BFF) agentBrowserCookie(id string, maxAge int) *http.Cookie {
	name := "bff_agent_browser"
	if b.secure() {
		name = "__Host-bff_agent_browser"
	}
	return &http.Cookie{Name: name, Value: id, Path: "/", MaxAge: maxAge, HttpOnly: true, Secure: b.secure(),
		SameSite: http.SameSiteLaxMode}
}

func (b *BFF) agentBrowserOf(r *http.Request) (string, agentBrowser) {
	c, err := r.Cookie(b.agentBrowserCookie("", 0).Name)
	if err != nil || c.Value == "" {
		return "", nil
	}
	var m agentBrowser
	if found, err := b.agents.store.get(r.Context(), agentBrowserKey(c.Value), &m); err != nil || !found {
		return "", nil
	}
	return c.Value, m
}

// agentBrowserSession is the AIC session this browser's client signed in with for this agent, if it still lasts.
func (b *BFF) agentBrowserSession(r *http.Request, agent string) string {
	_, m := b.agentBrowserOf(r)
	sub := m[agent]
	if sub == "" {
		return ""
	}
	var link agentLink
	if found, err := b.agents.store.get(r.Context(), linkKey(agent, sub), &link); err != nil || !found {
		return ""
	}
	return link.AICSession
}

// rememberAgentBrowser notes that this client signed in here for this agent.
func (b *BFF) rememberAgentBrowser(ctx context.Context, w http.ResponseWriter, r *http.Request, agent, sub string) {
	id, m := b.agentBrowserOf(r)
	if id == "" {
		id, m = randomToken(), agentBrowser{}
	}
	m[agent] = sub
	if err := b.agents.store.set(ctx, agentBrowserKey(id), m, linkTTL); err != nil {
		log.Printf("agent store: %v", err)
		return
	}
	http.SetCookie(w, b.agentBrowserCookie(id, int(linkTTL.Seconds())))
}

func linkKey(agent, sub string) string {
	h := sha256.Sum256([]byte(agent + "\x00" + sub))
	return "bff:agent:link:" + hex.EncodeToString(h[:])
}

func connectKey(id string) string { return "bff:agent:connect:" + id }

func (b *BFF) connectCookie(id string, maxAge int) *http.Cookie {
	name := "bff_connect"
	if b.secure() {
		name = "__Host-bff_connect"
	}
	return &http.Cookie{Name: name, Value: id, Path: "/", MaxAge: maxAge, HttpOnly: true, Secure: b.secure(),
		SameSite: http.SameSiteLaxMode}
}

// connecting is the request this browser is in the middle of, if any.
func (b *BFF) connecting(r *http.Request) (string, *connectRequest) {
	if !b.poppyOn(r.Context()) {
		return "", nil
	}
	c, err := r.Cookie(b.connectCookie("", 0).Name)
	if err != nil || c.Value == "" {
		return "", nil
	}
	var req connectRequest
	if found, err := b.agents.store.get(r.Context(), connectKey(c.Value), &req); err != nil || !found {
		return "", nil
	}
	return c.Value, &req
}

var challengePattern = regexp.MustCompile(`^[A-Za-z0-9_-]{43}$`)

func (b *BFF) agentAuthorize(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	for name, values := range q {
		if len(values) > 1 {
			b.connectProblem(w, http.StatusBadRequest, "The request repeats "+name+".")
			return
		}
	}
	client, perr := b.agents.verify.client(r.Context(), q.Get("client_id"), false)
	if perr != nil {
		log.Printf("agent: sign-in refused: %v", perr)
		b.connectProblem(w, http.StatusBadRequest, "We don't recognize the assistant that sent you here.")
		return
	}
	redirect := q.Get("redirect_uri")
	if !slices.Contains(client.redirects, redirect) || !strings.HasPrefix(redirect, "https://") {
		b.connectProblem(w, http.StatusBadRequest, "The assistant gave a return address it hasn't registered.")
		return
	}
	// From here on the agent hears about problems itself.
	refuse := func(code, why string) {
		http.Redirect(w, r, b.agents.backTo(redirect, url.Values{"error": {code}, "error_description": {why}}, q.Get("state")),
			http.StatusSeeOther)
	}
	scopes := strings.Fields(q.Get("scope"))
	switch {
	case q.Get("response_type") != "code":
		refuse("unsupported_response_type", "use response_type=code")
		return
	case q.Get("code_challenge_method") != "S256" || !challengePattern.MatchString(q.Get("code_challenge")):
		refuse("invalid_request", "PKCE with S256 is required")
		return
	case len(scopes) == 0 || slices.ContainsFunc(scopes, func(s string) bool { return !slices.Contains(scopeNames(), s) }):
		refuse("invalid_scope", "ask for one or more of: "+strings.Join(scopeNames(), " "))
		return
	case q.Get("prompt") == "none":
		refuse("login_required", "the client has to sign in and approve")
		return
	}
	slices.Sort(scopes)
	id := randomToken()
	if err := b.agents.store.set(r.Context(), connectKey(id), connectRequest{Agent: q.Get("client_id"), AgentName: client.name,
		Redirect: redirect, Scopes: slices.Compact(scopes), State: q.Get("state"), Challenge: q.Get("code_challenge")},
		connectTTL); err != nil {
		log.Printf("agent store: %v", err)
		refuse("temporarily_unavailable", "try again in a minute")
		return
	}
	log.Printf("agent: %s asks for %v", q.Get("client_id"), scopes)
	http.SetCookie(w, b.connectCookie(id, int(connectTTL.Seconds())))
	http.Redirect(w, r, "/connect", http.StatusSeeOther)
}

// backTo is the agent's return address with an answer. iss tells the agent who answered (RFC 9207).
func (a *agents) backTo(redirect string, answer url.Values, state string) string {
	u, _ := url.Parse(redirect)
	q := u.Query()
	for k, v := range answer {
		q[k] = v
	}
	if state != "" {
		q.Set("state", state)
	}
	q.Set("iss", a.public)
	u.RawQuery = q.Encode()
	return u.String()
}

// connectSignedIn records who signed in for an agent's request. It doesn't sign this browser in to the site.
func (b *BFF) connectSignedIn(ctx context.Context, id string, req *connectRequest, session string) error {
	who, err := b.aic.signIn(ctx, session)
	if err != nil {
		return err
	}
	req.Sub, req.Name, req.AICSession = who.Sub, who.Name, session
	return b.agents.store.set(ctx, connectKey(id), req, connectTTL)
}

func (b *BFF) connectDecision(w http.ResponseWriter, r *http.Request) {
	if !b.sameOrigin(r) {
		http.Error(w, "This request isn't allowed.", http.StatusForbidden)
		return
	}
	id, req := b.connecting(r)
	if req != nil { // each request is decided once
		if found, err := b.agents.store.take(r.Context(), connectKey(id), req); err != nil || !found {
			req = nil
		}
	}
	http.SetCookie(w, b.connectCookie("", -1))
	if req == nil {
		b.connectProblem(w, http.StatusBadRequest, "This request has expired.")
		return
	}
	ctx := context.WithoutCancel(r.Context())
	signOut := func() {
		if req.AICSession != "" {
			if err := b.aic.signOut(ctx, req.AICSession); err != nil {
				log.Print(err)
			}
		}
	}
	if r.PostFormValue("decision") != "allow" || req.Sub == "" {
		signOut()
		log.Printf("agent: %s refused by client=%.8s", req.Agent, req.Sub)
		http.Redirect(w, r, b.agents.backTo(req.Redirect, url.Values{"error": {"access_denied"}}, req.State), http.StatusSeeOther)
		return
	}
	code, err := b.aic.codeFor(ctx, req)
	if err == nil {
		var old agentLink
		found, _ := b.agents.store.get(ctx, linkKey(req.Agent, req.Sub), &old)
		// The new link first: when the older session's end reaches the webhook, the agent is already connected on
		// this one, so its access stays.
		if err = b.agents.store.set(ctx, linkKey(req.Agent, req.Sub), agentLink{req.AICSession}, linkTTL); err == nil &&
			found && old.AICSession != req.AICSession {
			if err := b.aic.signOut(ctx, old.AICSession); err != nil {
				log.Print(err)
			}
		}
	}
	if err != nil {
		log.Printf("agent: %s: %v", req.Agent, err)
		signOut()
		http.Redirect(w, r, b.agents.backTo(req.Redirect, url.Values{"error": {"server_error"}}, req.State), http.StatusSeeOther)
		return
	}
	b.rememberAgentBrowser(ctx, w, r, req.Agent, req.Sub)
	log.Printf("agent: %s connected by client=%.8s with %v", req.Agent, req.Sub, req.Scopes)
	http.Redirect(w, r, b.agents.backTo(req.Redirect, url.Values{"code": {code}}, req.State), http.StatusSeeOther)
}

// codeFor asks AIC for the agent's authorization code, with the consent the client just gave on our page.
func (a *aicClient) codeFor(ctx context.Context, req *connectRequest) (string, error) {
	if err := a.ready(); err != nil {
		return "", err
	}
	q := url.Values{"client_id": {req.Agent}, "redirect_uri": {req.Redirect}, "response_type": {"code"},
		"scope": {strings.Join(req.Scopes, " ")}, "code_challenge": {req.Challenge}, "code_challenge_method": {"S256"}}
	// AIC wants the session in the form too, as proof that the consent isn't another site's doing.
	form := url.Values{"decision": {"allow"}, "csrf": {req.AICSession}}
	hr, err := http.NewRequestWithContext(ctx, http.MethodPost, a.oauth.Endpoint.AuthURL+"?"+q.Encode(), strings.NewReader(form.Encode()))
	if err != nil {
		return "", err
	}
	hr.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	hr.AddCookie(&http.Cookie{Name: a.cookie, Value: req.AICSession})
	res, err := a.http.Do(hr)
	if err != nil {
		return "", errors.New("consent: AIC can't be reached") // the error itself could carry the request
	}
	res.Body.Close()
	loc, err := res.Location()
	if err != nil {
		return "", fmt.Errorf("consent: no redirect back (HTTP %d)", res.StatusCode)
	}
	if !strings.HasPrefix(loc.String(), req.Redirect+"?") || loc.Query().Get("code") == "" {
		return "", fmt.Errorf("consent: AIC answered %q %q", loc.Query().Get("error"), loc.Query().Get("error_description"))
	}
	return loc.Query().Get("code"), nil
}

// --- the connect page ---------------------------------------------------------------------------------------------

var connectTemplate = template.Must(template.New("connect").Parse(`<!DOCTYPE html>
<html lang="en"><head><meta charset="UTF-8"><meta name="viewport" content="width=device-width, initial-scale=1">
<title>{{ .Title }} - Cymbal Investments</title>
<link rel="stylesheet" href="/static/styles/styles.css"><link rel="stylesheet" href="/bff/assets/bff.css?v={{ .Version }}">
<link rel="icon" type="image/svg+xml" href="/static/icons/BrandMark.svg">
<script defer src="/bff/assets/modal.js?v={{ .Version }}"></script></head>
<body><header class="site-header"><div class="wrap header-row"><a href="/" class="brand">
<img src="/static/icons/BrandMark.svg" alt="" width="32" height="32"><span>Cymbal Investments</span></a></div></header>
<main class="bff-connect">
<h1>{{ .Title }}</h1>
{{ if .Problem }}<p>{{ .Problem }} Go back to your assistant and start again.</p>
{{ else }}<p>Continue only if you just asked {{ .Req.AgentName }} to connect to Cymbal.</p>
{{ if .Req.Sub }}<p>You're signed in as <strong>{{ .Req.Name }}</strong>. {{ .Req.AgentName }} will be able to:</p>
<ul>{{ range .Scopes }}<li>{{ . }}</li>{{ end }}</ul>
<p>It can't see or change your password. Changing your email or phone, and each order, also needs your approval on your phone. Access ends when this sign-in does.</p>
{{ else }}<p>Sign in with your Cymbal password, or, if you signed in here for {{ .Req.AgentName }} before, approve on your phone. You then choose whether to allow access.</p>{{ end }}
<form method="POST" action="/connect">
{{ if .Req.Sub }}<button class="button" name="decision" value="allow">Allow</button>
{{ else }}<button class="button" type="button" data-journey="` + agentSignIn + `" data-open>Sign in</button>{{ end }}
<button class="button quiet" name="decision" value="deny">Don't allow</button></form>
{{ end }}</main></body></html>`))

func (b *BFF) connectPage(w http.ResponseWriter, r *http.Request) {
	_, req := b.connecting(r)
	if req == nil {
		b.connectProblem(w, http.StatusBadRequest, "This request has expired.")
		return
	}
	var scopes []string
	for _, s := range agentScopes {
		if slices.Contains(req.Scopes, s.name) {
			scopes = append(scopes, s.forClient)
		}
	}
	b.writeConnect(w, http.StatusOK, map[string]any{"Title": "Connect " + req.AgentName + " to your account?", "Req": req, "Scopes": scopes})
}

func (b *BFF) connectProblem(w http.ResponseWriter, code int, problem string) {
	b.writeConnect(w, code, map[string]any{"Title": "We can't connect your assistant", "Problem": problem})
}

func (b *BFF) writeConnect(w http.ResponseWriter, code int, data map[string]any) {
	data["Version"] = b.assets.version
	h := w.Header()
	h.Set("Content-Type", "text/html; charset=utf-8")
	h.Set("Cache-Control", "no-store")
	h.Set("Content-Security-Policy", "frame-ancestors 'none'")
	h.Set("Referrer-Policy", "same-origin")
	w.WriteHeader(code)
	if err := connectTemplate.Execute(w, data); err != nil {
		log.Print(err)
	}
}

// --- access tokens (section 4.5) ----------------------------------------------------------------------------------

type agentToken struct {
	Agent, Sub string
	Scopes     []string
}

// agentToken checks an access token from AIC. Its audience is our MCP server, which a script in AIC sees to, so no
// other token of the realm is good here.
func (a *aicClient) agentToken(ctx context.Context, raw, audience string) (*agentToken, error) {
	if err := a.ready(); err != nil {
		return nil, err
	}
	t, err := a.provider.Verifier(&oidc.Config{ClientID: audience}).Verify(oidc.ClientContext(ctx, a.http), raw)
	if err != nil {
		return nil, err
	}
	var c struct {
		TokenName string `json:"tokenName"`
		ClientID  string `json:"client_id"`
		Scope     any    `json:"scope"`
	}
	if err := t.Claims(&c); err != nil {
		return nil, err
	}
	if c.TokenName != "access_token" || c.ClientID == "" {
		return nil, errors.New("not an access token")
	}
	out := &agentToken{Agent: c.ClientID, Sub: t.Subject}
	switch s := c.Scope.(type) {
	case string:
		out.Scopes = strings.Fields(s)
	case []any:
		for _, v := range s {
			out.Scopes = append(out.Scopes, fmt.Sprint(v))
		}
	}
	return out, nil
}
