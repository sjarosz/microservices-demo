package main

import (
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"sort"
	"strings"
)

// Sign-in for personal agents (Poppy sections 3.2, 4, 5.4, 7), first step: with POPPY_ISSUER set, the shop names its
// OAuth issuer in protected resource metadata, describes its scopes in poppy.json, and answers a signed-out checkout
// with a challenge that asks the agent to sign the person in. Access tokens are not accepted yet: a request that
// carries one is still refused (invalid_token). See docs/poppy-signin.md.
//
// Naming an issuer makes it the shop's identifier (3.2): Session JWTs are addressed to the issuer, not to
// https://{organization.domain}, and agents start new User IDs and Sessions for it.

// poppyScope is one scope the shop offers personal agents, with its description and hints for poppy.json (4.7).
type poppyScope struct {
	description  string
	changes      string // none, reversible or irreversible
	personalData bool
}

var poppyScopes = map[string]poppyScope{
	"rewards:read": {"See your points, tier and what an order would earn. Not needed to shop or check out",
		"none", true},
	"checkout:read": {"See your saved shipping address and saved cards (brand and last 4 digits only). Needed to " +
		"check out with your saved details", "none", true},
	"orders:read":   {"See your past orders, including the ones an assistant helped with", "none", true},
	"account:write": {"Save a shipping address and change your preferences. Nothing is deleted", "reversible", true},
	"orders:write": {"Place an order and pay with a saved card, after you confirm the total. Needed for the " +
		"assistant to place an order for you", "irreversible", true},
	"poppy:browser-sign-in": {"Use the website signed in as you, and see and do anything your account can do " +
		"there, including placing orders. Needed to open your cart in the assistant's browser signed in",
		"irreversible", true},
}

// checkoutScopes are what the checkout challenge asks for: either way to finish needs the saved details, and the
// person chooses each time between the agent placing the order and the agent's browser, signed in.
const checkoutScopes = "checkout:read orders:write poppy:browser-sign-in"

// checkoutTool is the MCP tool that needs the person's account.
const checkoutTool = "tools/call checkout"

func scopeNames() []string {
	names := make([]string, 0, len(poppyScopes))
	for n := range poppyScopes {
		names = append(names, n)
	}
	sort.Strings(names)
	return names
}

// authDocument is poppy.json's auth (3.1).
func authDocument() map[string]any {
	scopes, hints := map[string]string{}, map[string]any{}
	for n, s := range poppyScopes {
		scopes[n] = s.description
		hints[n] = map[string]any{"changes": s.changes, "personal_data": s.personalData}
	}
	return map[string]any{"scopes": scopes, "scope_hints": hints}
}

// resourceMetadata serves RFC 9728 protected resource metadata: for the domain, whose resource is exactly
// https://{organization.domain} (3.2), and for the MCP server, whose resource is its url in poppy.json (7).
func (p *poppy) resourceMetadata(resource string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		log.Printf("poppy: protected resource metadata for %s read by %q", resource, clip(r.UserAgent(), 160))
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Cache-Control", "public, max-age=300")
		w.Header().Set("Access-Control-Allow-Origin", "*")
		json.NewEncoder(w).Encode(map[string]any{
			"resource":                 resource,
			"authorization_servers":    []string{p.issuer},
			"scopes_supported":         scopeNames(),
			"bearer_methods_supported": []string{"header"},
			"resource_name":            "Online Boutique",
		})
	}
}

func (p *poppy) mcpMetadataURL() string {
	return p.public + "/.well-known/oauth-protected-resource/mcp"
}

// challenge refuses a request that needs the person's account. Without a token, a 401 with no error code that names
// the scopes (RFC 6750 §3, Poppy 7); with one, invalid_token, as the shop cannot accept access tokens yet.
func (p *poppy) challenge(w http.ResponseWriter, withToken bool) {
	v := fmt.Sprintf(`Bearer resource_metadata=%q, scope=%q`, p.mcpMetadataURL(), checkoutScopes)
	if withToken {
		v = fmt.Sprintf(`Bearer error="invalid_token", error_description="the shop does not accept access tokens yet", resource_metadata=%q`,
			p.mcpMetadataURL())
	}
	w.Header().Set("WWW-Authenticate", v)
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusUnauthorized)
	body := map[string]string{"error": "sign_in_required",
		"error_description": "Checkout needs the person's shop account: sign them in, or have them create an account."}
	if withToken {
		body = map[string]string{"error": "invalid_token", "error_description": "the shop does not accept access tokens yet"}
	}
	json.NewEncoder(w).Encode(body)
}

// issuerFromEnv checks POPPY_ISSUER: an https URL, used exactly as given, since agents compare it character for
// character with the issuer's own metadata (3.2).
func issuerFromEnv(v string) (string, error) {
	if v == "" {
		return "", nil
	}
	if !strings.HasPrefix(v, "https://") || strings.ContainsAny(v, "?# ") {
		return "", fmt.Errorf("POPPY_ISSUER must be an https URL with no query or fragment: %q", v)
	}
	return v, nil
}
