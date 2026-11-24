// agentservice is where AI agents meet the shop. It is the shop's MCP server (search, cart, a checkout link for a
// person) and holds everything that is specific to agents, so that the stock services and the frontend need no
// change: it calls the cart and product catalog services over their existing gRPC APIs and NLWeb for language.
//
// It is reached through the BFF, on the shop's own host: /mcp for agents, and an internal API the BFF uses to show
// and take over a cart an agent prepared.
package main

import (
	"crypto/subtle"
	"encoding/json"
	"log"
	"net/http"
	"os"
	"strings"
	"time"

	pb "github.com/GoogleCloudPlatform/microservices-demo/src/agentservice/genproto"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
)

type app struct {
	shop  *shop
	store store
	token string // the BFF's bearer token for /internal/
}

func env(k, def string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return def
}

func dial(addr string) *grpc.ClientConn {
	c, err := grpc.NewClient(addr, grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		log.Fatalf("grpc %s: %v", addr, err)
	}
	return c
}

func main() {
	a := &app{
		shop: &shop{
			cart:      pb.NewCartServiceClient(dial(env("CART_SERVICE_ADDR", "cartservice:7070"))),
			catalog:   pb.NewProductCatalogServiceClient(dial(env("PRODUCT_CATALOG_SERVICE_ADDR", "productcatalogservice:3550"))),
			nlweb:     strings.TrimRight(os.Getenv("NLWEB_ADDR"), "/"),
			site:      env("NLWEB_SITE", "boutique"),
			publicURL: strings.TrimRight(env("PUBLIC_URL", "http://localhost:8080"), "/"),
			http:      &http.Client{Timeout: 45 * time.Second},
		},
		store: newStore(os.Getenv("REDIS_ADDR")),
		token: os.Getenv("INTERNAL_API_TOKEN"),
	}
	if a.token == "" {
		log.Fatal("INTERNAL_API_TOKEN must be set: it is how the BFF proves itself on /internal/")
	}

	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) { w.Write([]byte("ok")) })
	mux.HandleFunc("/mcp", a.mcp)
	mux.HandleFunc("GET /internal/handoff/{code}", a.internal(a.handoffView))
	mux.HandleFunc("POST /internal/handoff/{code}/adopt", a.internal(a.handoffAdopt))

	addr := ":" + env("PORT", "8080")
	log.Printf("agentservice on %s, public %s, nlweb %q", addr, a.shop.publicURL, a.shop.nlweb)
	log.Fatal((&http.Server{Addr: addr, Handler: mux, ReadHeaderTimeout: 10 * time.Second}).ListenAndServe())
}

func (a *app) internal(h http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		got := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
		if subtle.ConstantTimeCompare([]byte(got), []byte(a.token)) != 1 {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		h(w, r)
	}
}

// handoffView shows what a checkout link leads to, without using the link up.
func (a *app) handoffView(w http.ResponseWriter, r *http.Request) {
	cartID, err := a.store.get("handoff:"+r.PathValue("code"), 0)
	if err != nil || cartID == "" {
		http.Error(w, "not found", http.StatusNotFound)
		return
	}
	v, err := a.shop.viewCart(r.Context(), cartID)
	if err != nil {
		http.Error(w, "unavailable", http.StatusServiceUnavailable)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(v)
}

// handoffAdopt moves the prepared cart into the person's own cart and uses the link up.
func (a *app) handoffAdopt(w http.ResponseWriter, r *http.Request) {
	var in struct {
		CartID string `json:"cart_id"`
	}
	if json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&in) != nil || in.CartID == "" {
		http.Error(w, "cart_id is required", http.StatusBadRequest)
		return
	}
	from, err := a.store.take("handoff:" + r.PathValue("code"))
	if err != nil || from == "" {
		http.Error(w, "not found", http.StatusNotFound)
		return
	}
	n, err := a.shop.copyCart(r.Context(), from, in.CartID)
	if err != nil {
		log.Printf("adopt: %v", err)
		http.Error(w, "unavailable", http.StatusServiceUnavailable)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]int{"products": n})
}
