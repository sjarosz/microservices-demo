package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"html/template"
	"log"
	"net/http"
	"net/http/httputil"
	"net/url"
	"strings"
	"time"

	"golang.org/x/net/html"
	"golang.org/x/net/html/atom"
)

// AI agents come in through the same door as people. Two things happen here:
//
//   - /mcp, the shop's MCP endpoint, is forwarded to agentservice. An agent has no browser session: its cart
//     belongs to its MCP session, which agentservice keeps.
//   - /agent/cart/<code> is where a person lands from the link an agent gave them. They see what the agent
//     prepared and, if they agree, it is added to their own cart. Checkout is then the normal one: guest or
//     member, saved card, points. The agent never pays.

type agentClient struct {
	base, token string
	http        *http.Client
}

type agentCart struct {
	Items []struct {
		ID       string  `json:"product_id"`
		Name     string  `json:"name"`
		Price    float64 `json:"price_usd"`
		Picture  string  `json:"image"`
		Quantity int     `json:"quantity"`
	} `json:"items"`
	TotalUSD float64 `json:"subtotal_usd"`
}

func (c *agentClient) do(ctx context.Context, method, path string, in, out any) (int, error) {
	var body bytes.Buffer
	if in != nil {
		json.NewEncoder(&body).Encode(in)
	}
	req, _ := http.NewRequestWithContext(ctx, method, c.base+path, &body)
	req.Header.Set("Authorization", "Bearer "+c.token)
	req.Header.Set("Content-Type", "application/json")
	res, err := c.http.Do(req)
	if err != nil {
		return 0, err
	}
	defer res.Body.Close()
	if res.StatusCode == http.StatusOK && out != nil {
		return res.StatusCode, json.NewDecoder(res.Body).Decode(out)
	}
	return res.StatusCode, nil
}

func newMCPProxy(target *url.URL) http.Handler {
	return &httputil.ReverseProxy{
		Rewrite: func(pr *httputil.ProxyRequest) {
			pr.SetURL(target)
			pr.Out.URL.Path = "/mcp"
			pr.Out.Header.Del("Cookie") // an agent's session is its MCP session, never a person's cookies
			pr.Out.Header.Del(contextHeader)
		},
		FlushInterval: -1,
	}
}

var handoffPage = template.Must(template.New("handoff").Parse(`<!DOCTYPE html>
<html lang="en"><head><meta charset="UTF-8"><meta name="viewport" content="width=device-width, initial-scale=1">
<title>Cart from your assistant - Online Boutique</title>
<link rel="stylesheet" href="https://stackpath.bootstrapcdn.com/bootstrap/4.1.1/css/bootstrap.min.css">
<link rel="stylesheet" type="text/css" href="/static/styles/styles.css">
<link rel="stylesheet" type="text/css" href="/static/styles/identity.css">
<style>
 .ho{max-width:720px;margin:48px auto;padding:0 16px}.ho h1{font-size:28px;margin-bottom:8px}
 .ho table{width:100%;margin:24px 0}.ho td,.ho th{padding:10px 8px;border-bottom:1px solid #e3e6e8;vertical-align:middle}
 .ho img{width:56px;height:56px;object-fit:cover;border-radius:6px}.ho .r{text-align:right}
 .ho .actions{display:flex;gap:16px;align-items:center;flex-wrap:wrap}
</style></head><body>
<main class="ho">
{{ if .Gone }}
  <h1>This link is no longer valid</h1>
  <p class="id-muted">A cart link from an assistant works once and for 30 minutes. Ask your assistant for a new one, or keep shopping.</p>
  <a class="cymbal-button-primary" href="/">Go to the shop</a>
{{ else }}
  <h1>Your assistant prepared a cart</h1>
  <p class="id-muted">Nothing has been bought. Check the items, then add them to your cart and check out yourself, as a guest or signed in.</p>
  <table>
    <tr><th></th><th>Product</th><th class="r">Qty</th><th class="r">Price (USD)</th></tr>
    {{ range .Cart.Items }}
    <tr><td><img src="{{ .Picture }}" alt=""></td><td><a href="/product/{{ .ID }}">{{ .Name }}</a></td>
        <td class="r">{{ .Quantity }}</td><td class="r">${{ printf "%.2f" .Price }}</td></tr>
    {{ end }}
    <tr><td></td><td><strong>Subtotal</strong> <span class="id-muted">before shipping</span></td><td></td>
        <td class="r"><strong>${{ printf "%.2f" .Cart.TotalUSD }}</strong></td></tr>
  </table>
  <form method="POST" class="actions">
    <button class="cymbal-button-primary" type="submit">Add to my cart</button>
    <a href="/">No thanks, just browse</a>
  </form>
{{ end }}
</main></body></html>`))

func (b *BFF) handoff(w http.ResponseWriter, r *http.Request) {
	code := r.PathValue("code")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Referrer-Policy", "no-referrer") // the link is a secret until it is used
	if r.Method == http.MethodGet {
		var cart agentCart
		status, err := b.agent.do(r.Context(), "GET", "/internal/handoff/"+url.PathEscape(code), nil, &cart)
		if err != nil || (status != http.StatusOK && status != http.StatusNotFound) {
			log.Printf("agentservice: %v (status %d)", err, status)
			http.Error(w, "The shop cannot show this cart right now. Please try again.", http.StatusServiceUnavailable)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		if status == http.StatusNotFound {
			w.WriteHeader(http.StatusNotFound)
		}
		handoffPage.Execute(w, map[string]any{"Gone": status == http.StatusNotFound, "Cart": cart})
		return
	}
	if !b.sameOrigin(r) {
		http.Error(w, "cross-site request refused", http.StatusForbidden)
		return
	}
	// The stock frontend keys a cart by its own session cookie. A person who has not visited yet gets one here,
	// in the frontend's own format, so the cart they take over is the cart they see.
	cartID := ""
	if c, err := r.Cookie("shop_session-id"); err == nil && c.Value != "" {
		cartID = c.Value
	} else {
		cartID = newUUID()
		http.SetCookie(w, &http.Cookie{Name: "shop_session-id", Value: cartID, Path: "/", MaxAge: 60 * 60 * 48})
	}
	status, err := b.agent.do(r.Context(), "POST", "/internal/handoff/"+url.PathEscape(code)+"/adopt",
		map[string]string{"cart_id": cartID}, nil)
	if err != nil || status != http.StatusOK {
		if status == http.StatusNotFound {
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			w.WriteHeader(http.StatusNotFound)
			handoffPage.Execute(w, map[string]any{"Gone": true})
			return
		}
		log.Printf("agentservice adopt: %v (status %d)", err, status)
		http.Error(w, "The cart could not be added right now. Please try again.", http.StatusServiceUnavailable)
		return
	}
	s := b.session(r)
	if s == nil {
		s = &Session{}
	}
	s.Assisted = true
	s.Notice = "The items your assistant picked are in your cart. Nothing is bought until you place the order."
	if _, err := b.save(w.Header(), s); err != nil {
		log.Printf("session store: %v", err)
	}
	http.Redirect(w, r, "/cart", http.StatusSeeOther)
}

func newUUID() string {
	var u [16]byte
	if _, err := rand.Read(u[:]); err != nil {
		panic(err)
	}
	u[6], u[8] = u[6]&0x0f|0x40, u[8]&0x3f|0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", u[0:4], u[4:6], u[6:8], u[8:10], u[10:])
}

func newAgentClient(base, token string) *agentClient {
	return &agentClient{base: base, token: token, http: &http.Client{Timeout: 15 * time.Second}}
}

// assistedOrders marks, on the account page's order list, the orders whose cart an AI assistant prepared. The page
// shows each order by the first 8 characters of its ID; the label goes in that cell.
func assistedOrders(doc *html.Node, orders []customerOrder) {
	marked := map[string]bool{}
	for _, o := range orders {
		if o.Assisted && len(o.ID) >= 8 {
			marked[o.ID[:8]] = true
		}
	}
	if len(marked) == 0 {
		return
	}
	var walk func(*html.Node)
	walk = func(n *html.Node) {
		if n.DataAtom == atom.Td && n.FirstChild != nil && n.FirstChild == n.LastChild &&
			n.FirstChild.Type == html.TextNode && marked[strings.TrimSpace(n.FirstChild.Data)] &&
			ancestor(n, atom.Table) != nil {
			n.AppendChild(text(" "))
			n.AppendChild(el("span", attrs("class", "id-muted",
				"title", "An AI assistant prepared this cart; you placed the order."), text("· with an assistant")))
			return
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			walk(c)
		}
	}
	walk(doc)
}
