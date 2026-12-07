package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/x509"
	"encoding/hex"
	"encoding/json"
	"errors"
	"html/template"
	"io"
	"log"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/redis/go-redis/v9"
)

// Poppy, the Personal Agent Protocol 1.0 (https://personalagentprotocol.org), lets a personal agent such as Muse
// find the shop, prove which agent it is and which pseudonymous User it acts for, and keep one Session across the
// shop's MCP server and a browser it controls. The shop offers signed-out Sessions only: it runs no OAuth issuer for
// agents and publishes no protected resource metadata, so nothing here grants access to a member's account.
//
//	GET  /.well-known/poppy.json            discovery (section 3)
//	     /mcp + Poppy-Session               verified here (5.3), then forwarded to agentservice with the Session's
//	                                        cart instead of the header (guides: verify at the edge, pass ids inward)
//	GET  /poppy/browser-session             browser join, step 1: a one-time code tied to this browser (section 6)
//	POST /poppy/browser-session/authorize   step 2: the agent authorizes the code for its Session
//	POST /poppy/browser-session             step 3: the browser submits the code and gets the Session's cookies
//
// A Session's cart is a cart in the stock cartservice under a frontend-style id. Once the agent's browser has joined,
// the shop's own cart page shows what the agent put in it, and checkout there is the normal one, done in the browser.

const (
	poppyCodeTTL      = 2 * time.Minute // a browser-session code is authorized and submitted right away (section 6)
	poppyJoinMaxAge   = 60              // seconds the join cookie lives
	poppyCartHeader   = "X-Poppy-Cart"  // BFF → agentservice: the verified Session's cart
	internalTokenHdr  = "X-Internal-Token"
	poppyHeaderPrefix = "Poppy-"
)

type poppy struct {
	verify   *poppyVerifier
	store    kvStore
	ttl      time.Duration // how long a Session lasts without use; its cookies never outlive it
	public   string        // PUBLIC_URL without a trailing slash
	internal string        // INTERNAL_API_TOKEN, which agentservice checks before it trusts poppyCartHeader
	domain   string        // organization.domain
	issuer   string        // POPPY_ISSUER, the shop's OAuth issuer for agents; empty = signed-out Sessions only
}

// poppySession is the shop's record of one Session, found by client_id, sid and User ID (5.3 step 4).
type poppySession struct {
	ClientID string `json:"client_id"`
	Sub      string `json:"sub"`
	AgentID  string `json:"agent_id,omitempty"`
	CartID   string `json:"cart_id"`
}

// poppyCode is a browser-session code between steps 1 and 3.
type poppyCode struct {
	Join    string `json:"join"`              // SHA-256 of the join cookie set with the code
	Session string `json:"session,omitempty"` // the Session that authorized it (step 2)
}

func newPoppy(cfg config, redisAddr, internalToken string) *poppy {
	var roots *x509.CertPool
	if f := os.Getenv("POPPY_EXTRA_CA_FILE"); f != "" { // local testing with a private CA
		pem, err := os.ReadFile(f)
		if err != nil {
			log.Fatalf("POPPY_EXTRA_CA_FILE: %v", err)
		}
		if roots, err = x509.SystemCertPool(); err != nil {
			roots = x509.NewCertPool()
		}
		if !roots.AppendCertsFromPEM(pem) {
			log.Fatal("POPPY_EXTRA_CA_FILE holds no PEM certificate")
		}
	}
	allowPrivate := os.Getenv("POPPY_ALLOW_PRIVATE_ADDRESSES") == "1"
	if allowPrivate {
		log.Print("poppy: client metadata may be fetched from private addresses (testing only)")
	}
	issuer, err := issuerFromEnv(os.Getenv("POPPY_ISSUER"))
	if err != nil {
		log.Fatal(err)
	}
	verify := newPoppyVerifier(cfg.publicURL, allowPrivate, roots)
	if issuer != "" {
		verify.audience = issuer // the Company's identifier is its issuer when it has one (3.2)
	}
	return &poppy{
		verify:   verify,
		domain:   companyDomain(cfg.publicURL),
		issuer:   issuer,
		store:    newKVStore(redisAddr),
		ttl:      cfg.sessionTTL,
		public:   strings.TrimRight(cfg.publicURL.String(), "/"),
		internal: internalToken,
	}
}

// --- discovery ----------------------------------------------------------------------------------------------------

func (p *poppy) document() map[string]any {
	d := map[string]any{
		"protocol_version": "1.0",
		"organization": map[string]any{
			"name":     "Online Boutique",
			"domain":   p.domain,
			"logo_uri": p.public + "/static/icons/Hipster_NavLogo.svg",
		},
		"apis": []any{map[string]any{
			"type": "mcp",
			"url":  p.public + "/mcp",
			"description": "Search the catalog, look at products and fill the Session's cart. No tool pays or places " +
				"an order: the person checks out in the browser.",
		}},
		"web": map[string]any{"browser_session_endpoint": p.public + "/poppy/browser-session"},
	}
	if p.issuer != "" {
		d["auth"] = authDocument()
		// The website can't apply scopes, so a signed-in browser has the account's full access there (6).
		d["web"].(map[string]any)["unscoped"] = true
		d["apis"].([]any)[0].(map[string]any)["description"] = "Search the catalog, look at products and fill the " +
			"Session's cart, signed out. Checking out needs the person's account: the checkout tool asks you to sign " +
			"them in (or they create an account), then they choose whether you place the order or open it in your browser."
	}
	return d
}

func (p *poppy) serveDocument(w http.ResponseWriter, r *http.Request) {
	log.Printf("poppy: poppy.json read by %q (issuer named: %t)", clip(r.UserAgent(), 160), p.issuer != "")
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "public, max-age=300")
	w.Header().Set("Access-Control-Allow-Origin", "*")
	json.NewEncoder(w).Encode(p.document())
}

// --- Sessions -----------------------------------------------------------------------------------------------------

func sessionRecordKey(id *poppyIdentity) string {
	h := sha256.Sum256([]byte(id.ClientID + "\x00" + id.SID + "\x00" + id.Sub))
	return "bff:poppy:session:" + hex.EncodeToString(h[:])
}

// open finds the Session the identity names or starts a signed-out one, and keeps it alive (5.3 step 4).
func (p *poppy) open(ctx context.Context, id *poppyIdentity) (string, *poppySession, *poppyError) {
	key := sessionRecordKey(id)
	var s poppySession
	found, err := p.store.get(ctx, key, &s)
	if err != nil {
		return "", nil, &poppyError{http.StatusServiceUnavailable, "temporarily_unavailable", "the shop cannot reach its Session store"}
	}
	if found && s.AgentID != id.AgentID { // the same sub and agent_id in every Session JWT of a Session (5.2)
		return "", nil, invalidSession("agent_id differs from earlier requests in this Session")
	}
	if !found {
		s = poppySession{ClientID: id.ClientID, Sub: id.Sub, AgentID: id.AgentID, CartID: newUUID()}
	}
	if err := p.store.set(ctx, key, s, p.ttl); err != nil {
		return "", nil, &poppyError{http.StatusServiceUnavailable, "temporarily_unavailable", "the shop cannot reach its Session store"}
	}
	return key, &s, nil
}

// session verifies the request and opens its Session. The shop offers agents no sign-in, so a request that carries
// an access token is refused as OAuth says (section 7): the token cannot be valid here.
func (p *poppy) session(w http.ResponseWriter, r *http.Request) (string, *poppySession, bool) {
	id, perr := p.verify.verify(r.Context(), r)
	if perr == nil && r.Header.Get("Authorization") != "" && p.issuer != "" {
		p.challenge(w, true)
		return "", nil, false
	}
	if perr == nil && r.Header.Get("Authorization") != "" {
		w.Header().Set("WWW-Authenticate", `Bearer error="invalid_token", error_description="this shop offers personal agents signed-out Sessions only"`)
		writeJSONError(w, http.StatusUnauthorized, "invalid_token", "")
		return "", nil, false
	}
	var key string
	var s *poppySession
	if perr == nil {
		key, s, perr = p.open(r.Context(), id)
	}
	if perr != nil {
		log.Printf("poppy: %s %s refused: %v", r.Method, r.URL.Path, perr)
		writeJSONError(w, perr.Status, perr.Code, perr.Description)
		return "", nil, false
	}
	return key, s, true
}

func writeJSONError(w http.ResponseWriter, status int, code, description string) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	body := map[string]string{"error": code}
	if description != "" {
		body["error_description"] = description
	}
	json.NewEncoder(w).Encode(body)
}

// --- the MCP server -----------------------------------------------------------------------------------------------

// mcp puts a verified Session in front of agentservice. A request without Poppy headers is an ordinary MCP client
// and goes through as before: its cart is its MCP session's. A Poppy request's cart is its Session's, which its
// browser will see. The Session JWT itself goes no further than the BFF.
func (p *poppy) mcp(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		r.Header.Del(poppyCartHeader)
		r.Header.Del(internalTokenHdr)
		if r.Header.Get("Poppy-Session") == "" && r.Header.Get("Poppy-Version") == "" {
			next.ServeHTTP(w, r)
			return
		}
		_, s, ok := p.session(w, r)
		if !ok {
			return
		}
		call := mcpCall(r)
		if p.issuer != "" && call == checkoutTool {
			log.Printf("poppy: %s %s %s %s session %s: sign-in challenge", s.ClientID, r.Method, r.URL.Path, call,
				short(s.CartID))
			p.challenge(w, false)
			return
		}
		for k := range r.Header {
			if strings.HasPrefix(k, poppyHeaderPrefix) {
				r.Header.Del(k)
			}
		}
		r.Header.Set(poppyCartHeader, s.CartID)
		r.Header.Set(internalTokenHdr, p.internal)
		log.Printf("poppy: %s %s %s %s session %s", s.ClientID, r.Method, r.URL.Path, call, short(s.CartID))
		next.ServeHTTP(w, r)
	})
}

// mcpCall names the JSON-RPC call a request carries, for the log: "tools/call add_to_cart", "initialize", or "-"
// for a GET or anything else. It reads at most 1 MB and leaves the body for the MCP server.
func mcpCall(r *http.Request) string {
	if r.Body == nil || r.Method != http.MethodPost {
		return "-"
	}
	raw, err := io.ReadAll(io.LimitReader(r.Body, 1<<20))
	r.Body = io.NopCloser(io.MultiReader(bytes.NewReader(raw), r.Body))
	var call struct {
		Method string `json:"method"`
		Params struct {
			Name string `json:"name"`
		} `json:"params"`
	}
	if err != nil || json.Unmarshal(raw, &call) != nil || call.Method == "" {
		return "-"
	}
	if call.Method == "tools/call" && call.Params.Name != "" {
		return call.Method + " " + call.Params.Name
	}
	return call.Method
}

// short is the start of an ID, enough to find it in Redis without printing a cart ID whole.
func short(id string) string { return id[:min(len(id), 8)] }

// --- browser join (section 6) -------------------------------------------------------------------------------------

func (b *BFF) joinCookieName() string {
	if b.secure() {
		return "__Host-poppy_join" // no other host on the domain can set it
	}
	return "poppy_join"
}

func codeKey(code string) string { return "bff:poppy:code:" + code }

func digest(s string) string {
	h := sha256.Sum256([]byte(s))
	return hex.EncodeToString(h[:])
}

var joinPage = template.Must(template.New("join").Parse(`<!DOCTYPE html>
<html lang="en"><head><meta charset="UTF-8"><meta name="viewport" content="width=device-width, initial-scale=1">
<title>Connecting - Online Boutique</title></head><body>
{{ if .Code }}<form method="post" action="/poppy/browser-session">
  <input type="hidden" name="code" value="{{ .Code }}">
  <button>Continue</button>
</form>{{ else }}<h1>This browser could not join the session</h1>
<p>{{ .Error }} Start again from the beginning.</p>{{ end }}
</body></html>`))

func joinHeaders(w http.ResponseWriter) {
	h := w.Header()
	h.Set("Content-Type", "text/html; charset=utf-8")
	h.Set("Cache-Control", "no-store")
	h.Set("Content-Security-Policy", "frame-ancestors 'none'")
	h.Set("X-Frame-Options", "DENY")
	h.Set("Cross-Origin-Opener-Policy", "same-origin")
	h.Set("Referrer-Policy", "no-referrer")
}

// browserSessionPage is step 1: a form with a one-time code, and a cookie that ties the code to this browser. It
// starts, ends and changes no Session, and touches no other cookie.
func (b *BFF) browserSessionPage(w http.ResponseWriter, r *http.Request) {
	code, join := "bc_"+randomToken(), randomToken()
	if err := b.poppy.store.set(r.Context(), codeKey(code), poppyCode{Join: digest(join)}, poppyCodeTTL); err != nil {
		log.Printf("poppy store: %v", err)
		http.Error(w, "The shop cannot connect a browser right now.", http.StatusServiceUnavailable)
		return
	}
	joinHeaders(w)
	http.SetCookie(w, &http.Cookie{Name: b.joinCookieName(), Value: join, Path: "/", MaxAge: poppyJoinMaxAge,
		Expires: time.Now().Add(poppyJoinMaxAge * time.Second), Secure: b.secure(), HttpOnly: true,
		SameSite: http.SameSiteStrictMode})
	joinPage.Execute(w, map[string]string{"Code": code})
}

// authorizeBrowserSession is step 2: the agent, with its Session header, authorizes a code its browser was given.
func (b *BFF) authorizeBrowserSession(w http.ResponseWriter, r *http.Request) {
	key, s, ok := b.poppy.session(w, r)
	if !ok {
		return
	}
	var body struct {
		Code string `json:"code"`
	}
	raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 4096))
	if err != nil || json.Unmarshal(raw, &body) != nil || !strings.HasPrefix(body.Code, "bc_") {
		writeJSONError(w, http.StatusBadRequest, "invalid_request", "send {\"code\": ...} from the browser-session page")
		return
	}
	var c poppyCode
	found, err := b.poppy.store.get(r.Context(), codeKey(body.Code), &c)
	switch {
	case err != nil:
		writeJSONError(w, http.StatusServiceUnavailable, "temporarily_unavailable", "")
		return
	case !found || c.Session != "":
		writeJSONError(w, http.StatusBadRequest, "invalid_request", "the code is unknown, expired or already authorized")
		return
	}
	c.Session = key
	if err := b.poppy.store.set(r.Context(), codeKey(body.Code), c, poppyCodeTTL); err != nil {
		writeJSONError(w, http.StatusServiceUnavailable, "temporarily_unavailable", "")
		return
	}
	log.Printf("poppy: %s authorized a browser to join session %s", s.ClientID, short(s.CartID))
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusNoContent)
}

// joinBrowserSession is step 3: the browser submits the code with its join cookie and gets the Session's cookies:
// a shop session and the frontend's cart cookie for the Session's cart. A code is used by the first request that
// submits it, whatever the result.
func (b *BFF) joinBrowserSession(w http.ResponseWriter, r *http.Request) {
	code := r.PostFormValue("code")
	clearJoin := expiring(&http.Cookie{Name: b.joinCookieName(), Value: "", Path: "/", MaxAge: -1, Secure: b.secure(),
		HttpOnly: true, SameSite: http.SameSiteStrictMode})
	fail := func(msg string) {
		http.SetCookie(w, clearJoin)
		joinHeaders(w)
		w.WriteHeader(http.StatusBadRequest)
		joinPage.Execute(w, map[string]string{"Error": msg})
	}
	if !strings.HasPrefix(code, "bc_") {
		fail("The form had no code.")
		return
	}
	var c poppyCode
	found, err := b.poppy.store.take(r.Context(), codeKey(code), &c)
	if err != nil {
		fail("The shop could not check the code.")
		return
	}
	cookie, cerr := r.Cookie(b.joinCookieName())
	switch {
	case !found:
		fail("The code is unknown, expired or already used.")
		return
	case cerr != nil || !constantTimeEqual(digest(cookie.Value), c.Join):
		fail("The code belongs to another browser.")
		return
	case c.Session == "":
		fail("The personal agent has not authorized the code.")
		return
	}
	var s poppySession
	if found, err := b.poppy.store.get(r.Context(), c.Session, &s); err != nil || !found {
		fail("The session has ended.")
		return
	}

	// A login the browser already has stays as it is (a join without an access token, section 6). Otherwise the
	// browser gets a shop session of its own, marked as an assistant's so its orders say so.
	if existing := b.session(r); !existing.signedIn() {
		fresh := &Session{Assisted: true}
		if existing != nil {
			b.sessions.Delete(existing.ID)
		}
		if _, err := b.saveFor(w.Header(), fresh, b.poppy.ttl); err != nil {
			log.Printf("session store: %v", err)
			fail("The shop could not start the session.")
			return
		}
	}
	http.SetCookie(w, &http.Cookie{Name: "shop_session-id", Value: s.CartID, Path: "/", MaxAge: int(b.poppy.ttl.Seconds())})
	http.SetCookie(w, clearJoin)
	log.Printf("poppy: a browser joined %s's session %s", s.ClientID, short(s.CartID))
	w.Header().Set("Cache-Control", "no-store")
	http.Redirect(w, r, "/cart", http.StatusSeeOther)
}

// saveFor is save with a shorter lifetime, so a joined browser's cookie does not outlive its Session.
func (b *BFF) saveFor(h http.Header, s *Session, ttl time.Duration) (*Session, error) {
	if ttl > b.cfg.sessionTTL {
		ttl = b.cfg.sessionTTL
	}
	if s.ID == "" {
		s.ID = randomToken()
	}
	if err := b.sessions.Put(s, ttl); err != nil {
		return s, err
	}
	h.Add("Set-Cookie", b.sessionCookie(s.ID, int(ttl.Seconds())).String())
	return s, nil
}

// --- a small key-value store: Redis when the BFF has it, memory otherwise ------------------------------------------

type kvStore interface {
	get(ctx context.Context, key string, out any) (bool, error)
	set(ctx context.Context, key string, v any, ttl time.Duration) error
	take(ctx context.Context, key string, out any) (bool, error) // get and delete, atomically
}

func newKVStore(addr string) kvStore {
	if addr == "" {
		return &memKV{m: map[string]memEntry{}}
	}
	return &redisKV{redis.NewClient(&redis.Options{Addr: addr})}
}

type redisKV struct{ c *redis.Client }

func (s *redisKV) get(ctx context.Context, key string, out any) (bool, error) {
	raw, err := s.c.Get(ctx, key).Bytes()
	return decodeKV(raw, err, out)
}

func (s *redisKV) set(ctx context.Context, key string, v any, ttl time.Duration) error {
	raw, err := json.Marshal(v)
	if err != nil {
		return err
	}
	return s.c.Set(ctx, key, raw, ttl).Err()
}

func (s *redisKV) take(ctx context.Context, key string, out any) (bool, error) {
	raw, err := s.c.GetDel(ctx, key).Bytes()
	return decodeKV(raw, err, out)
}

func decodeKV(raw []byte, err error, out any) (bool, error) {
	if errors.Is(err, redis.Nil) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return true, json.Unmarshal(raw, out)
}

type memKV struct {
	mu sync.Mutex
	m  map[string]memEntry
}

func (s *memKV) get(_ context.Context, key string, out any) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	e, ok := s.m[key]
	if !ok || time.Now().After(e.expires) {
		delete(s.m, key)
		return false, nil
	}
	return true, json.Unmarshal(e.raw, out)
}

func (s *memKV) set(_ context.Context, key string, v any, ttl time.Duration) error {
	raw, err := json.Marshal(v)
	if err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.m[key] = memEntry{raw, time.Now().Add(ttl)}
	return nil
}

func (s *memKV) take(ctx context.Context, key string, out any) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	e, ok := s.m[key]
	delete(s.m, key)
	if !ok || time.Now().After(e.expires) {
		return false, nil
	}
	return true, json.Unmarshal(e.raw, out)
}
