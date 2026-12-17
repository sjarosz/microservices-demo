// The BFF is the only public entry to Cymbal Investments. It relays the sign-in journeys between the modal in the
// browser and AIC, keeps the AIC session and the tokens on the server, and passes everything else to the frontend.
package main

import (
	"context"
	"log"
	"net/http"
	"net/http/httputil"
	"net/url"
	"os"
	"strings"
	"time"
)

type config struct {
	publicURL     *url.URL // how browsers reach the BFF
	frontend      *url.URL
	issuer        string // as AIC's discovery document spells it
	clientID      string
	clientSecret  string
	sessionTTL    time.Duration
	agents        []string // client_ids of the personal agents the site accepts; none turns them off
	concierge     string   // the concierge's A2A endpoint, for Poppy conversations; empty offers none
	workloadToken string   // a file holding the BFF's own token for the Privilege gateway, sent when a client sends none

	webhookSecret     string // the header AIC sends with cymbal-agent-session-ended; empty turns the webhook off
	serviceAccountID  string // optional: the AIC service account that also asks AIC to revoke an agent's grant
	serviceAccountKey string // its private key, a JWK
}

type BFF struct {
	cfg      config
	sessions SessionStore
	aic      *aicClient
	proxy    *httputil.ReverseProxy
	assets   *pageAssets
	agents   *agents // nil when the site accepts none
	convs    conversations
}

func env(key, def string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return def
}

func mustURL(key, def string) *url.URL {
	u, err := url.Parse(env(key, def))
	if err != nil || u.Host == "" {
		log.Fatalf("%s must be an absolute URL", key)
	}
	return u
}

func main() {
	cfg := config{
		publicURL:     mustURL("PUBLIC_URL", "http://localhost:18090"),
		frontend:      mustURL("FRONTEND_ADDR", "http://frontend:80"),
		issuer:        os.Getenv("OIDC_ISSUER"),
		clientID:      os.Getenv("OIDC_CLIENT_ID"),
		clientSecret:  os.Getenv("OIDC_CLIENT_SECRET"),
		sessionTTL:    8 * time.Hour,
		agents:        strings.Fields(os.Getenv("POPPY_AGENTS")),
		concierge:     os.Getenv("CONCIERGE_URL"),
		workloadToken: os.Getenv("WORKLOAD_TOKEN_FILE"),

		webhookSecret:     os.Getenv("AGENT_SESSION_WEBHOOK_SECRET"),
		serviceAccountID:  os.Getenv("AIC_SERVICE_ACCOUNT_ID"),
		serviceAccountKey: os.Getenv("AIC_SERVICE_ACCOUNT_KEY"),
	}
	if !strings.Contains(cfg.issuer, "/oauth2/") || cfg.clientID == "" || cfg.clientSecret == "" {
		log.Fatal("OIDC_ISSUER (an AIC realm), OIDC_CLIENT_ID and OIDC_CLIENT_SECRET must be set")
	}
	b := newBFF(cfg, newSessionStore(os.Getenv("REDIS_ADDR")), newKVStore(os.Getenv("REDIS_ADDR")))
	addr := ":" + env("PORT", "8080")
	log.Printf("bff listening on %s, public %s, sessions in %s, agents %v", addr, cfg.publicURL, b.sessions.Name(), cfg.agents)
	if len(cfg.agents) > 0 && cfg.webhookSecret == "" {
		log.Print("agent: AGENT_SESSION_WEBHOOK_SECRET is missing: an agent's access ends when its link expires, not " +
			"when the client's sign-in does")
	}
	srv := &http.Server{Addr: addr, Handler: b.routes(), ReadHeaderTimeout: 10 * time.Second}
	log.Fatal(srv.ListenAndServe())
}

func newBFF(cfg config, sessions SessionStore, records kvStore) *BFF {
	b := &BFF{cfg: cfg, sessions: sessions, aic: newAICClient(cfg), assets: newPageAssets(), agents: newAgents(cfg, records)}
	b.proxy = &httputil.ReverseProxy{
		Rewrite: func(pr *httputil.ProxyRequest) {
			pr.SetURL(cfg.frontend)
			pr.Out.Host = pr.In.Host
			pr.SetXForwarded()
			pr.Out.Header.Del("Accept-Encoding") // decorate reads the page
			dropCookie(pr.Out, b.cookieName())
			dropCookie(pr.Out, b.connectCookie("", 0).Name)
		},
		ModifyResponse: b.afterFrontend,
	}
	return b
}

func (b *BFF) routes() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /bff/healthz", func(w http.ResponseWriter, _ *http.Request) { w.Write([]byte("ok")) })
	mux.HandleFunc("GET /bff/assets/{file}", b.assets.serve)
	mux.HandleFunc("POST /bff/logout", b.logout)
	mux.HandleFunc("GET "+relayOAuthPath+"/.well-known/openid-configuration", b.discovery)
	mux.HandleFunc("POST "+relayJSONPath+"/authenticate", b.authenticate)
	for _, p := range []string{"/bff/", "/am/"} { // nothing else here reaches the frontend or AIC
		mux.HandleFunc(p, http.NotFound)
	}
	if b.agents != nil {
		b.agentRoutes(mux)
	}
	mux.HandleFunc("/", b.page)
	return mux
}

type sessionKeyCtx struct{}

// page passes a request to the frontend, with the session along for decorate.
func (b *BFF) page(w http.ResponseWriter, r *http.Request) {
	if s := b.session(r); s != nil {
		r = r.WithContext(context.WithValue(r.Context(), sessionKeyCtx{}, s))
	}
	b.proxy.ServeHTTP(w, r)
}

// dropCookie removes one cookie from a request: the frontend has no use for the BFF's session.
func dropCookie(r *http.Request, name string) {
	cookies := r.Cookies()
	r.Header.Del("Cookie")
	for _, c := range cookies {
		if c.Name != name {
			r.AddCookie(c)
		}
	}
}
