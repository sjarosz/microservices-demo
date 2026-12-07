package main

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// The BFF names a verified Poppy Session's cart in X-Poppy-Cart. Only the BFF may: the header counts only with the
// internal token, and only as a frontend-style cart id.
func TestPoppyCartOnlyFromBFF(t *testing.T) {
	a := &app{store: newStore(""), token: "internal-secret"}
	post := func(body string, h map[string]string) *httptest.ResponseRecorder {
		r := httptest.NewRequest("POST", "/mcp", strings.NewReader(body))
		for k, v := range h {
			r.Header.Set(k, v)
		}
		w := httptest.NewRecorder()
		a.mcp(w, r)
		return w
	}
	w := post(`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18"}}`, nil)
	session := w.Header().Get(sessionHdr)
	if w.Code != http.StatusOK || session == "" {
		t.Fatalf("initialize: %d", w.Code)
	}
	ping := `{"jsonrpc":"2.0","id":2,"method":"ping"}`
	cart := "0b1c2d3e-4f50-4617-8899-aabbccddeeff"
	for name, c := range map[string]struct {
		h    map[string]string
		code int
	}{
		"no Poppy cart":              {map[string]string{}, http.StatusOK},
		"Poppy cart from the BFF":    {map[string]string{"X-Poppy-Cart": cart, "X-Internal-Token": "internal-secret"}, http.StatusOK},
		"Poppy cart without a token": {map[string]string{"X-Poppy-Cart": cart}, http.StatusForbidden},
		"Poppy cart, wrong token":    {map[string]string{"X-Poppy-Cart": cart, "X-Internal-Token": "guess"}, http.StatusForbidden},
		"not a cart id":              {map[string]string{"X-Poppy-Cart": "cart-of-someone", "X-Internal-Token": "internal-secret"}, http.StatusForbidden},
	} {
		c.h[sessionHdr] = session
		if got := post(ping, c.h).Code; got != c.code {
			t.Errorf("%s: %d, want %d", name, got, c.code)
		}
	}
}
