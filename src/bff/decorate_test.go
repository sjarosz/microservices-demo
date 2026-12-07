package main

import (
	"bytes"
	"io"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"os"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"
)

// The fixtures in testdata are the stock frontend's pages (home, cart with one item, order confirmation, product),
// captured from a frontend that got no context header.

func fixture(t *testing.T, name string) []byte {
	t.Helper()
	b, err := os.ReadFile("testdata/" + name)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func decorated(t *testing.T, page, method, path string, st *reqState) string {
	t.Helper()
	b := &BFF{assets: newPageAssets()}
	out, ok := b.decorateHTML(fixture(t, page), httptest.NewRequest(method, "https://shop.test"+path, nil), st)
	if !ok {
		t.Fatalf("%s was not decorated", page)
	}
	return string(out)
}

func member() pageContext {
	c := pageContext{AuthEnabled: true, SignedIn: true,
		User:           &ctxUser{Name: "Eve Tester", GivenName: "Eve", Email: "eve@example.com"},
		Rewards:        &ctxRewards{Tier: "Bronze", Points: 120, EarnRate: 1},
		Address:        &address{Street: "1 Identity Way", City: "Austin", State: "TX", Zip: "73301", Country: "United States"},
		PaymentMethods: []paymentMethod{{ID: "c0ffee", Brand: "Visa", Last4: "0454", ExpMonth: 1, ExpYear: 2030}}}
	return c
}

func mustContain(t *testing.T, page string, want ...string) {
	t.Helper()
	for _, w := range want {
		if !strings.Contains(page, w) {
			t.Errorf("page lacks %q", w)
		}
	}
}

func mustLack(t *testing.T, page string, unwanted ...string) {
	t.Helper()
	for _, w := range unwanted {
		if strings.Contains(page, w) {
			t.Errorf("page has %q", w)
		}
	}
}

func TestDecorateHeader(t *testing.T) {
	// Sign-in off: the stock shop, plus only the stylesheet (the home page's product rows use it).
	page := decorated(t, "home.html", "GET", "/", &reqState{})
	mustContain(t, page, `href="/bff/assets/identity.css?v=`)
	mustLack(t, page, "Sign in", "id-account")

	// Anonymous: "Sign in" in front of the cart icon, returning to this page.
	page = decorated(t, "product.html", "GET", "/product/OLJCESPC7Z", &reqState{page: pageContext{AuthEnabled: true}})
	signIn := strings.Index(page, `<a href="/auth/login?return_to=%2Fproduct%2FOLJCESPC7Z" class="id-link">Sign in</a>`)
	cart := strings.Index(page, `class="cart-link"`)
	if signIn < 0 || cart < 0 || signIn > cart {
		t.Errorf("sign-in link at %d, cart icon at %d", signIn, cart)
	}
	mustLack(t, page, "id-account")

	// A member: name, tier and points, and a sign-out form; the notice follows the header once.
	c := member()
	c.Notice = "Welcome <back>"
	page = decorated(t, "home.html", "GET", "/", &reqState{page: c})
	mustContain(t, page, `<span class="id-name">Hi, Eve</span>`, "Bronze · 120 pts",
		`<form method="POST" action="/auth/logout" class="id-logout"><button type="submit">Sign out</button></form>`,
		`</header><div class="id-notice" role="status">Welcome &lt;back&gt;</div>`)
	mustLack(t, page, ">Sign in<")
	if strings.Count(page, "hot-product-card") != strings.Count(string(fixture(t, "home.html")), "hot-product-card") {
		t.Error("the page's own content changed")
	}
}

func TestDecorateEscapes(t *testing.T) {
	c := member()
	c.User.GivenName = `<img src=x onerror=alert(1)>`
	page := decorated(t, "home.html", "GET", "/", &reqState{page: c})
	mustLack(t, page, "<img src=x")
	mustContain(t, page, "Hi, &lt;img src=x onerror=alert(1)&gt;")
}

func TestDecorateCart(t *testing.T) {
	// Anonymous, not yet chosen: the choice replaces the form.
	page := decorated(t, "cart.html", "GET", "/cart", &reqState{page: pageContext{AuthEnabled: true}})
	mustContain(t, page, "How would you like to check out?", `href="/auth/login?return_to=/cart"`,
		`href="/auth/register?return_to=/cart"`, `href="/cart?checkout=guest"`)
	mustLack(t, page, "Place Order", "cart-checkout-form")

	// A guest: the stock form, a note, nothing to remember.
	page = decorated(t, "cart.html", "GET", "/cart", &reqState{page: pageContext{AuthEnabled: true, CheckoutMode: "guest"}})
	mustContain(t, page, "Place Order", "One-time purchase: your details are used for this order only.",
		`value="someone@example.com"`, `value="4432801561520454"`)
	mustLack(t, page, "remember_", "saved_payment_id", "identity.js")

	// A member: saved address and card, and the options to remember new ones.
	page = decorated(t, "cart.html", "GET", "/cart", &reqState{page: member()})
	mustContain(t, page, "Signed in as eve@example.com. Bronze members earn 1 pt per $1 on this order.",
		`value="eve@example.com"`, `value="1 Identity Way"`, `value="73301"`, `value="Austin"`, `value="TX"`,
		`name="remember_address"`, `name="remember_payment"`, "Visa ending in 0454 · expires 1/2030",
		`<fieldset id="new-card-fields" disabled="" hidden="">`, `src="/bff/assets/identity.js?v=`, "Place Order")
	mustLack(t, page, "How would you like to check out?", `value="someone@example.com"`, `value="1600 Amphitheatre`)
	// What e2e.py looks for: the first saved card is checked, and the card number only appears in the hidden fields.
	if !regexp.MustCompile(`name="saved_payment_id" value="c0ffee" checked`).MatchString(page) {
		t.Error("the saved card is not checked")
	}
	before, after, _ := strings.Cut(page, "new-card-fields")
	if strings.Contains(before, "4432801561520454") || !strings.Contains(after, "4432801561520454") {
		t.Error("the card fields are not inside the fieldset")
	}
	if i, j := strings.Index(page, `name="remember_payment"`), strings.Index(page, "</fieldset>"); i > j {
		t.Error("remember this card is outside the card fields")
	}
	if i, j := strings.Index(page, "</fieldset>"), strings.Index(page, "Place Order"); i > j {
		t.Error("the button moved into the card fields")
	}

	// A member without saved cards: card fields shown, no radios, no script.
	c := member()
	c.PaymentMethods = nil
	page = decorated(t, "cart.html", "GET", "/cart", &reqState{page: c})
	mustContain(t, page, `<fieldset id="new-card-fields">`, `name="remember_payment"`)
	mustLack(t, page, "saved_payment_id", "identity.js")
}

func TestDecorateOrder(t *testing.T) {
	page := decorated(t, "order.html", "POST", "/cart/checkout", &reqState{page: member(),
		result: &orderResult{SignedIn: true, PointsEarned: 28, Balance: 148, Tier: "Bronze", CardSaved: true}})
	mustContain(t, page, "You earned 28 points on this order. Your balance is 148 points (Bronze). "+
		"Your card was saved for next time.")
	if strings.Index(page, "id-order-rewards") > strings.Index(page, "Continue Shopping") {
		t.Error("the rewards box is not above Continue Shopping")
	}
	page = decorated(t, "order.html", "POST", "/cart/checkout", &reqState{page: pageContext{AuthEnabled: true},
		result: &orderResult{ClaimablePoints: 28}})
	mustContain(t, page, "keep the 28 points this order earned", `href="/auth/register?return_to=/account"`)
	page = decorated(t, "order.html", "POST", "/cart/checkout", &reqState{page: pageContext{}, result: &orderResult{}})
	mustLack(t, page, "id-order-rewards")
}

// Upstream markup the BFF does not recognise means no addition, never a broken page.
func TestDecorateUnknownMarkup(t *testing.T) {
	b := &BFF{assets: newPageAssets()}
	in := []byte(`<!DOCTYPE html><html><head><title>x</title></head><body><p>hello</p></body></html>`)
	out, ok := b.decorateHTML(in, httptest.NewRequest("GET", "/cart", nil), &reqState{page: member()})
	if !ok || !strings.Contains(string(out), "<p>hello</p>") || strings.Contains(string(out), "Sign in") {
		t.Fatalf("%s", out)
	}
}

func TestDecorateOnlyPlainHTML(t *testing.T) {
	b := &BFF{assets: newPageAssets()}
	for _, h := range []http.Header{
		{"Content-Type": {"application/json"}},
		{"Content-Type": {"text/html"}, "Content-Encoding": {"gzip"}},
	} {
		res := &http.Response{StatusCode: 200, Header: h, Body: io.NopCloser(bytes.NewReader(fixture(t, "home.html"))),
			Request: httptest.NewRequest("GET", "/", nil)}
		b.decorate(res, &reqState{page: member()})
		got, _ := io.ReadAll(res.Body)
		if !bytes.Equal(got, fixture(t, "home.html")) {
			t.Errorf("%v was changed", h)
		}
	}
	res := &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": {"text/html; charset=utf-8"}},
		Body: io.NopCloser(bytes.NewReader(fixture(t, "home.html"))), Request: httptest.NewRequest("GET", "/", nil)}
	b.decorate(res, &reqState{page: member()})
	got, _ := io.ReadAll(res.Body)
	if !bytes.Contains(got, []byte("Hi, Eve")) || res.Header.Get("Content-Length") != strconv.Itoa(len(got)) {
		t.Errorf("decorated page: length header %s for %d bytes", res.Header.Get("Content-Length"), len(got))
	}
}

// Through the proxy, as in main: a guest order's confirmation page from the frontend comes back with what the order
// could still earn, the X-Order-* headers stop at the BFF, and the frontend was asked for a page it need not compress.
func TestDecorateThroughProxy(t *testing.T) {
	var gotEncoding string
	frontend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotEncoding = r.Header.Get("Accept-Encoding")
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("X-Order-Id", "f5d1f270-f243-11f1-bc12-aaa52864b793")
		w.Header().Set("X-Order-Total-Usd", "28.98")
		w.Header().Set("X-Order-Items", "OLJCESPC7Z")
		w.Write(fixture(t, "order.html"))
	}))
	defer frontend.Close()
	target, _ := url.Parse(frontend.URL)
	public, _ := url.Parse("https://shop.test")
	b := &BFF{cfg: config{publicURL: public, frontend: target, contextKey: []byte("0123456789abcdef"),
		gatewayKey: []byte("k"), sessionTTL: time.Hour}, sessions: newSessionStore(""), assets: newPageAssets()}
	b.proxy = &httputil.ReverseProxy{Rewrite: func(pr *httputil.ProxyRequest) { pr.SetURL(target) },
		ModifyResponse: b.afterFrontend}

	r := httptest.NewRequest("POST", "https://shop.test/cart/checkout", strings.NewReader("email=a%40b.co"))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	r.Header.Set("Accept-Encoding", "gzip, br")
	w := httptest.NewRecorder()
	b.checkout(w, r)
	page := w.Body.String()
	if w.Code != 200 || !strings.Contains(page, "keep the 28 points this order earned") {
		t.Fatalf("%d %s", w.Code, page[:min(len(page), 300)])
	}
	if w.Header().Get("X-Order-Id") != "" || w.Header().Get("Content-Length") != strconv.Itoa(len(page)) {
		t.Errorf("headers: %v", w.Header())
	}
	if strings.Contains(gotEncoding, "br") {
		t.Errorf("the frontend was asked for %q", gotEncoding)
	}
}
