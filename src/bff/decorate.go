package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"embed"
	"encoding/hex"
	"io"
	"net/http"
	"strconv"
	"strings"

	"golang.org/x/net/html"
	"golang.org/x/net/html/atom"
)

// The pages come from the frontend. The BFF adds to them as they pass through, in the places the frontend marks with
// data-slot (see CORE_CHANGES.md). A page without the slot is passed on without the addition.

//go:embed assets
var assetFiles embed.FS

const maxPage = 4 << 20

type pageAssets struct {
	files   map[string][]byte
	version string // changes with the content, so browsers may keep the files for good
}

func newPageAssets() *pageAssets {
	a := &pageAssets{files: map[string][]byte{}}
	sum := sha256.New()
	for _, name := range []string{"bff.css", "modal.js"} {
		a.files[name], _ = assetFiles.ReadFile("assets/" + name)
		sum.Write(a.files[name])
	}
	a.version = hex.EncodeToString(sum.Sum(nil)[:6])
	return a
}

func (a *pageAssets) serve(w http.ResponseWriter, r *http.Request) {
	body := a.files[r.PathValue("file")]
	if body == nil {
		http.NotFound(w, r)
		return
	}
	kind := "text/css; charset=utf-8"
	if strings.HasSuffix(r.PathValue("file"), ".js") {
		kind = "text/javascript; charset=utf-8"
	}
	w.Header().Set("Content-Type", kind)
	w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Write(body)
}

func (b *BFF) afterFrontend(res *http.Response) error {
	res.Header.Del("X-Order-Report") // for the BFF only
	if !strings.HasPrefix(res.Header.Get("Content-Type"), "text/html") || res.Header.Get("Content-Encoding") != "" ||
		res.ContentLength > maxPage || res.Request.Method == http.MethodHead {
		return nil
	}
	body, err := io.ReadAll(io.LimitReader(res.Body, maxPage+1))
	if err != nil {
		return err
	}
	if len(body) > maxPage {
		res.Body = struct {
			io.Reader
			io.Closer
		}{io.MultiReader(bytes.NewReader(body), res.Body), res.Body}
		return nil
	}
	res.Body.Close()
	in := res.Request.Context().Value(sessionKeyCtx{})
	s, _ := in.(*Session)
	if out, ok := b.decorate(res.Request.Context(), body, s); ok {
		body = out
	}
	res.Body = io.NopCloser(bytes.NewReader(body))
	res.ContentLength = int64(len(body))
	res.Header.Set("Content-Length", strconv.Itoa(len(body)))
	res.Header.Set("Cache-Control", "private, no-store") // the page may name the client
	return nil
}

func (b *BFF) decorate(ctx context.Context, page []byte, s *Session) ([]byte, bool) {
	doc, err := html.Parse(bytes.NewReader(page))
	if err != nil {
		return nil, false
	}
	head := find(doc, func(n *html.Node) bool { return n.DataAtom == atom.Head })
	nav := slot(doc, "header-nav")
	if head == nil || nav == nil {
		return nil, false
	}
	v := "?v=" + b.assets.version
	head.AppendChild(el("link", attrs("rel", "stylesheet", "href", "/bff/assets/bff.css"+v)))
	head.AppendChild(el("script", attrs("defer", "", "src", "/bff/assets/modal.js"+v)))
	if s.signedIn() {
		items := el("div", nil,
			el("button", attrs("type", "button", "data-journey", "Cymbal-Contact"), text("Edit profile")),
			el("button", attrs("type", "button", "data-journey", "Cymbal-Password"), text("Change password")))
		if b.poppyOn(ctx) {
			items.AppendChild(el("button", attrs("type", "button", "data-journey", "Cymbal-PushSetup"), text("Set up phone approval")))
		}
		items.AppendChild(el("form", attrs("method", "POST", "action", "/bff/logout"),
			el("button", attrs("type", "submit"), text("Sign out"))))
		nav.AppendChild(el("details", attrs("class", "bff-menu"), el("summary", nil, text(s.GivenName)), items))
	} else {
		nav.AppendChild(el("button", attrs("type", "button", "class", "bff-link", "data-journey", "Cymbal-SignIn"),
			text("Sign in")))
		nav.AppendChild(el("button", attrs("type", "button", "class", "button quiet", "data-journey", "Cymbal-Register"),
			text("Open an account")))
	}
	var out bytes.Buffer
	if html.Render(&out, doc) != nil {
		return nil, false
	}
	return out.Bytes(), true
}

func slot(doc *html.Node, name string) *html.Node {
	return find(doc, func(n *html.Node) bool {
		for _, a := range n.Attr {
			if a.Key == "data-slot" && a.Val == name {
				return true
			}
		}
		return false
	})
}

func find(n *html.Node, match func(*html.Node) bool) *html.Node {
	if n.Type == html.ElementNode && match(n) {
		return n
	}
	for c := n.FirstChild; c != nil; c = c.NextSibling {
		if m := find(c, match); m != nil {
			return m
		}
	}
	return nil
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
