package main

import (
	"bytes"
	"crypto/sha256"
	"embed"
	"encoding/hex"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"golang.org/x/net/html"
	"golang.org/x/net/html/atom"
)

// The shop's pages come from the stock frontend. What identity shows on them (sign-in in the header, a one-time
// notice, the checkout choice, a member's saved details at checkout, what an order earned) is added here, by the BFF,
// as each page passes through: the frontend's templates for those pages stay as upstream has them. The BFF finds its
// places by the stock markup (header .controls, form.cart-checkout-form, h3.payment-method-heading, the order page's
// "Continue Shopping" row); if upstream changes that markup, the page is passed on without the addition, never broken.

//go:embed assets/identity.css assets/identity.js
var assetFiles embed.FS

const maxDecorateBody = 4 << 20

type pageAssets struct {
	css, js []byte
	version string // changes with the content, so browsers may keep the files for good
}

func newPageAssets() *pageAssets {
	css, _ := assetFiles.ReadFile("assets/identity.css")
	js, _ := assetFiles.ReadFile("assets/identity.js")
	sum := sha256.Sum256(append(append([]byte{}, css...), js...))
	return &pageAssets{css: css, js: js, version: hex.EncodeToString(sum[:6])}
}

func (a *pageAssets) serve(w http.ResponseWriter, r *http.Request) {
	var body []byte
	switch r.PathValue("file") {
	case "identity.css":
		w.Header().Set("Content-Type", "text/css; charset=utf-8")
		body = a.css
	case "identity.js":
		w.Header().Set("Content-Type", "text/javascript; charset=utf-8")
		body = a.js
	default:
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Write(body)
}

// decorate adds identity to an HTML page from the frontend. Anything that is not a plain HTML document of a
// reasonable size is passed on as it came.
func (b *BFF) decorate(res *http.Response, st *reqState) error {
	if st == nil || res.StatusCode != http.StatusOK || res.Header.Get("Content-Encoding") != "" ||
		!strings.HasPrefix(res.Header.Get("Content-Type"), "text/html") || res.ContentLength > maxDecorateBody {
		return nil
	}
	body, err := io.ReadAll(io.LimitReader(res.Body, maxDecorateBody+1))
	res.Body.Close()
	if err != nil {
		return err
	}
	if len(body) <= maxDecorateBody {
		if out, ok := b.decorateHTML(body, res.Request, st); ok {
			body = out
		}
	}
	res.Body = io.NopCloser(bytes.NewReader(body))
	res.ContentLength = int64(len(body))
	res.Header.Set("Content-Length", strconv.Itoa(len(body)))
	return nil
}

func (b *BFF) decorateHTML(body []byte, r *http.Request, st *reqState) ([]byte, bool) {
	doc, err := html.Parse(bytes.NewReader(body))
	if err != nil {
		return nil, false
	}
	head := find(doc, func(n *html.Node) bool { return n.DataAtom == atom.Head })
	if head == nil {
		return nil, false
	}
	c := st.page
	head.AppendChild(el("link", attrs("rel", "stylesheet", "type", "text/css",
		"href", "/bff/assets/identity.css?v="+b.assets.version)))
	if c.AuthEnabled {
		headerControls(doc, c, r.URL.Path)
	}
	if c.Notice != "" {
		if h := find(doc, func(n *html.Node) bool { return n.DataAtom == atom.Header }); h != nil && h.Parent != nil {
			insertAfter(h, el("div", attrs("class", "id-notice", "role", "status"), text(c.Notice)))
		}
	}
	if c.AuthEnabled && r.Method == http.MethodGet && r.URL.Path == "/cart" {
		if cartCheckout(doc, c) {
			head.AppendChild(el("script", attrs("defer", "", "src", "/bff/assets/identity.js?v="+b.assets.version)))
		}
	}
	if c.AuthEnabled && st.result != nil {
		orderRewards(doc, st.result)
	}
	if c.SignedIn && r.URL.Path == "/account" {
		assistedOrders(doc, c.Orders)
	}
	var out bytes.Buffer
	if err := html.Render(&out, doc); err != nil {
		return nil, false
	}
	return out.Bytes(), true
}

// headerControls puts "Sign in", or the member's name, tier and points with "Sign out", in front of the cart icon.
func headerControls(doc *html.Node, c pageContext, path string) {
	controls := find(doc, func(n *html.Node) bool {
		return n.DataAtom == atom.Div && hasClass(n, "controls") && ancestor(n, atom.Header) != nil
	})
	if controls == nil {
		return
	}
	var nodes []*html.Node
	if c.SignedIn && c.User != nil {
		account := el("a", attrs("href", "/account", "class", "id-account", "title", "Your account"),
			el("span", attrs("class", "id-name"), text("Hi, "+c.User.GivenName)))
		if c.Rewards != nil && c.Rewards.Tier != "" {
			account.AppendChild(el("span", attrs("class", "id-points"),
				text(fmt.Sprintf("%s · %d pts", c.Rewards.Tier, c.Rewards.Points))))
		}
		nodes = append(nodes, account, el("form", attrs("method", "POST", "action", "/auth/logout", "class", "id-logout"),
			el("button", attrs("type", "submit"), text("Sign out"))))
	} else {
		nodes = append(nodes, el("a", attrs("href", "/auth/login?return_to="+url.QueryEscape(path), "class", "id-link"),
			text("Sign in")))
	}
	cart := find(controls, func(n *html.Node) bool {
		return n.DataAtom == atom.A && hasClass(n, "cart-link") &&
			strings.HasSuffix(attr(n, "href"), "/cart")
	})
	for _, n := range nodes {
		if cart != nil {
			controls.InsertBefore(n, cart)
		} else {
			controls.AppendChild(n)
		}
	}
}

// cartCheckout makes the stock checkout form the point where a shopper chooses who to be. An anonymous shopper who
// has not chosen gets the choice instead of the form; a member gets their saved address and cards, and the options
// to remember new ones. It reports whether the page needs the saved-card script.
func cartCheckout(doc *html.Node, c pageContext) bool {
	form := find(doc, func(n *html.Node) bool { return n.DataAtom == atom.Form && hasClass(n, "cart-checkout-form") })
	if form == nil || form.Parent == nil {
		return false
	}
	if !c.SignedIn && c.CheckoutMode != "guest" {
		for _, n := range checkoutChoice() {
			form.Parent.InsertBefore(n, form)
		}
		form.Parent.RemoveChild(form)
		return false
	}

	var note *html.Node
	if c.SignedIn && c.User != nil {
		msg := "Signed in as " + c.User.Email + "."
		if c.Rewards != nil && c.Rewards.Tier != "" {
			msg += fmt.Sprintf(" %s members earn %s pt per $1 on this order.", c.Rewards.Tier,
				strconv.FormatFloat(c.Rewards.EarnRate, 'f', -1, 64))
		}
		note = el("div", attrs("class", "id-note"), text(msg))
	} else {
		note = el("div", attrs("class", "id-note"), text("One-time purchase: your details are used for this order only. "),
			el("a", attrs("href", "/auth/login?return_to=/cart"), text("Sign in instead")))
	}
	form.InsertBefore(note, form.FirstChild)
	if !c.SignedIn {
		return false
	}

	setValue(form, "email", c.User.Email)
	if a := c.Address; a != nil {
		setValue(form, "street_address", a.Street)
		setValue(form, "zip_code", a.Zip)
		setValue(form, "city", a.City)
		setValue(form, "state", a.State)
		setValue(form, "country", a.Country)
	}

	heading := find(form, func(n *html.Node) bool { return n.DataAtom == atom.H3 && hasClass(n, "payment-method-heading") })
	submit := find(form, func(n *html.Node) bool { return n.DataAtom == atom.Button && attr(n, "type") == "submit" })
	headingRow, submitRow := childOf(form, heading), childOf(form, submit)
	if headingRow == nil || submitRow == nil {
		return false
	}
	form.InsertBefore(check("remember_address", "Save this address to my account"), headingRow)

	// The card fields, between the heading and the button, go in a fieldset that a saved card disables.
	fields := el("fieldset", attrs("id", "new-card-fields"))
	for n := headingRow.NextSibling; n != nil && n != submitRow; {
		next := n.NextSibling
		form.RemoveChild(n)
		fields.AppendChild(n)
		n = next
	}
	fields.AppendChild(check("remember_payment", "Remember this card for next time"))
	form.InsertBefore(fields, submitRow)
	if len(c.PaymentMethods) == 0 {
		return false
	}
	fields.Attr = append(fields.Attr, html.Attribute{Key: "disabled"}, html.Attribute{Key: "hidden"})
	for i, k := range c.PaymentMethods {
		radio := el("input", attrs("type", "radio", "name", "saved_payment_id", "value", k.ID))
		if i == 0 {
			radio.Attr = append(radio.Attr, html.Attribute{Key: "checked"})
		}
		form.InsertBefore(el("label", attrs("class", "id-saved-card"), radio,
			text(fmt.Sprintf(" %s ending in %s · expires %d/%d", k.Brand, k.Last4, k.ExpMonth, k.ExpYear))), fields)
	}
	form.InsertBefore(el("label", attrs("class", "id-saved-card"),
		el("input", attrs("type", "radio", "name", "saved_payment_id", "value", "new")), text(" Use a different card")), fields)
	return true
}

func checkoutChoice() []*html.Node {
	choice := func(title, body, class, href, label string) *html.Node {
		return el("div", attrs("class", "id-choice"), el("h4", nil, text(title)), el("p", nil, text(body)),
			el("a", attrs("class", class, "href", href, "role", "button"), text(label)))
	}
	return []*html.Node{
		el("div", attrs("class", "row"), el("div", attrs("class", "col"), el("h3", nil, text("How would you like to check out?")))),
		choice("Sign in", "Use your saved address and cards, and earn points on this order.",
			"cymbal-button-primary", "/auth/login?return_to=/cart", "Sign in"),
		choice("Create an account", "Join Boutique Rewards: 100 bonus points now, points on every order, and a faster "+
			"checkout next time.", "cymbal-button-secondary", "/auth/register?return_to=/cart", "Create an account"),
		choice("Check out as a guest", "A one-time purchase. Your details are used for this order only and nothing is "+
			"saved.", "cymbal-button-secondary", "/cart?checkout=guest", "Continue as guest"),
	}
}

// orderRewards says on the confirmation page what the order earned, or what a guest could still claim.
func orderRewards(doc *html.Node, res *orderResult) {
	button := find(doc, func(n *html.Node) bool {
		return n.DataAtom == atom.A && hasClass(n, "cymbal-button-primary") && ancestor(n, atom.Main) != nil
	})
	row := button
	for row != nil && !(row.DataAtom == atom.Div && hasClass(row, "row")) {
		row = row.Parent
	}
	if row == nil || row.Parent == nil {
		return
	}
	box := el("div", attrs("class", "id-order-rewards", "id", "order-rewards"))
	if res.SignedIn {
		msg := fmt.Sprintf("You earned %d points on this order. Your balance is %d points", res.PointsEarned, res.Balance)
		if res.Tier != "" {
			msg += " (" + res.Tier + ")."
		} else {
			msg += "."
		}
		if res.CardSaved {
			msg += " Your card was saved for next time."
		}
		box.AppendChild(el("div", nil, text(msg)))
	} else {
		box.AppendChild(el("div", nil, text(fmt.Sprintf("This was a one-time purchase: nothing about you was saved. "+
			"Create an account now and keep the %d points this order earned, plus a welcome bonus.", res.ClaimablePoints))))
		box.AppendChild(el("a", attrs("class", "cymbal-button-secondary", "href", "/auth/register?return_to=/account"),
			text("Create an account")))
	}
	row.Parent.InsertBefore(box, row)
}

// --- a few helpers over golang.org/x/net/html -----------------------------------------------------------------------

func find(n *html.Node, match func(*html.Node) bool) *html.Node {
	if n.Type == html.ElementNode && match(n) {
		return n
	}
	for c := n.FirstChild; c != nil; c = c.NextSibling {
		if f := find(c, match); f != nil {
			return f
		}
	}
	return nil
}

func attr(n *html.Node, key string) string {
	for _, a := range n.Attr {
		if a.Key == key {
			return a.Val
		}
	}
	return ""
}

func hasClass(n *html.Node, class string) bool {
	for _, c := range strings.Fields(attr(n, "class")) {
		if c == class {
			return true
		}
	}
	return false
}

func ancestor(n *html.Node, a atom.Atom) *html.Node {
	for p := n.Parent; p != nil; p = p.Parent {
		if p.DataAtom == a {
			return p
		}
	}
	return nil
}

// childOf is the child of parent that contains n (or is n).
func childOf(parent, n *html.Node) *html.Node {
	for ; n != nil; n = n.Parent {
		if n.Parent == parent {
			return n
		}
	}
	return nil
}

func insertAfter(n, add *html.Node) {
	if n.NextSibling != nil {
		n.Parent.InsertBefore(add, n.NextSibling)
	} else {
		n.Parent.AppendChild(add)
	}
}

func setValue(form *html.Node, id, value string) {
	in := find(form, func(n *html.Node) bool { return n.DataAtom == atom.Input && attr(n, "id") == id })
	if in == nil || value == "" {
		return
	}
	for i := range in.Attr {
		if in.Attr[i].Key == "value" {
			in.Attr[i].Val = value
			return
		}
	}
	in.Attr = append(in.Attr, html.Attribute{Key: "value", Val: value})
}

func check(name, label string) *html.Node {
	return el("div", attrs("class", "id-check"),
		el("label", nil, el("input", attrs("type", "checkbox", "name", name)), text(label)))
}

func attrs(kv ...string) []html.Attribute {
	out := make([]html.Attribute, 0, len(kv)/2)
	for i := 0; i+1 < len(kv); i += 2 {
		out = append(out, html.Attribute{Key: kv[i], Val: kv[i+1]})
	}
	return out
}

func el(tag string, as []html.Attribute, children ...*html.Node) *html.Node {
	n := &html.Node{Type: html.ElementNode, Data: tag, DataAtom: atom.Lookup([]byte(tag)), Attr: as}
	for _, c := range children {
		n.AppendChild(c)
	}
	return n
}

func text(s string) *html.Node { return &html.Node{Type: html.TextNode, Data: s} }
