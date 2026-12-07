package main

import (
	"bytes"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
)

// The account page's order list, as the frontend's account.html renders it: the BFF marks orders whose cart an
// assistant prepared, and only those.
func TestAssistedOrderLabel(t *testing.T) {
	page := []byte(`<!DOCTYPE html><html><head></head><body><main class="id-account-page"><table>
<tr><th>Date</th><th>Order</th><th class="id-right">Total (USD)</th><th class="id-right">Points</th></tr>
<tr><td>Dec 7, 2026</td><td>aaaaaaaa</td><td class="id-right">$19.99</td><td class="id-right">+19</td></tr>
<tr><td>Dec 6, 2026</td><td>bbbbbbbb</td><td class="id-right">$5.00</td><td class="id-right">+5</td></tr>
</table></main></body></html>`)
	c := member()
	c.Orders = []customerOrder{{ID: "aaaaaaaa-1111", Assisted: true}, {ID: "bbbbbbbb-2222"}}
	b := &BFF{assets: newPageAssets()}
	out, ok := b.decorateHTML(page, httptest.NewRequest("GET", "/account", nil), &reqState{page: c})
	got := string(out)
	if !ok || strings.Count(got, "with an assistant") != 1 ||
		!strings.Contains(got, `<td>aaaaaaaa <span class="id-muted"`) || strings.Contains(got, `bbbbbbbb <span`) {
		t.Fatalf("%s", got)
	}
	// Other pages, and signed-out shoppers, are left alone.
	out, _ = b.decorateHTML(page, httptest.NewRequest("GET", "/", nil), &reqState{page: c})
	if strings.Contains(string(out), "with an assistant") {
		t.Error("labelled a page other than the account page")
	}
}

// On this branch the "Ask the shop" panel's tags go in after decorate: a page gets both.
func TestDecorateThenAssistantPanel(t *testing.T) {
	b := &BFF{assets: newPageAssets(), assistant: newAssistant()}
	res := &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": {"text/html; charset=utf-8"}},
		Body: io.NopCloser(bytes.NewReader(fixture(t, "home.html"))), Request: httptest.NewRequest("GET", "/", nil)}
	if err := b.decorate(res, &reqState{page: member()}); err != nil {
		t.Fatal(err)
	}
	if err := b.assistant.inject(res); err != nil {
		t.Fatal(err)
	}
	got, _ := io.ReadAll(res.Body)
	if !bytes.Contains(got, []byte("Hi, Eve")) || !bytes.Contains(got, []byte("/bff/assets/assistant.js")) ||
		res.Header.Get("Content-Length") != strconv.Itoa(len(got)) {
		t.Fatalf("length %s for %d bytes: %s", res.Header.Get("Content-Length"), len(got), got[:300])
	}
}

func TestServeAssetsBoth(t *testing.T) {
	b := &BFF{assets: newPageAssets(), assistant: newAssistant()}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /bff/assets/{file}", b.serveAssets)
	for path, want := range map[string]int{"/bff/assets/identity.css": 200, "/bff/assets/identity.js": 200,
		"/bff/assets/assistant.js": 200, "/bff/assets/assistant.css": 200, "/bff/assets/other.js": 404} {
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, httptest.NewRequest("GET", path, nil))
		if w.Code != want {
			t.Errorf("%s: %d", path, w.Code)
		}
	}
	b.assistant = nil
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, httptest.NewRequest("GET", "/bff/assets/assistant.js", nil))
	if w.Code != 404 {
		t.Errorf("panel off, assistant.js: %d", w.Code)
	}
}
