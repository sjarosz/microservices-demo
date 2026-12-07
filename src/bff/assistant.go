package main

import (
	"bytes"
	"crypto/sha256"
	"embed"
	"encoding/hex"
	"io"
	"net/http"
	"strconv"
	"strings"
)

// The shop assistant is the on-site way to ask: a panel on every page that calls /ask and shows the answer as
// product cards. The frontend knows nothing about it. The BFF serves the panel's script and stylesheet itself and
// adds two tags to the head of each page the frontend renders.

//go:embed assets/assistant.js assets/assistant.css
var assistantFiles embed.FS

const maxInjectBody = 4 << 20

type assistant struct {
	js, css []byte
	tags    []byte // what goes in front of </head>
}

func newAssistant() *assistant {
	js, _ := assistantFiles.ReadFile("assets/assistant.js")
	css, _ := assistantFiles.ReadFile("assets/assistant.css")
	sum := sha256.Sum256(append(append([]byte{}, js...), css...))
	v := hex.EncodeToString(sum[:6]) // the address changes with the content, so browsers may keep it for good
	return &assistant{js: js, css: css, tags: []byte(
		`<link rel="stylesheet" href="/bff/assets/assistant.css?v=` + v + `">` +
			`<script defer src="/bff/assets/assistant.js?v=` + v + `"></script>`)}
}

func (a *assistant) serve(w http.ResponseWriter, r *http.Request) {
	var body []byte
	switch r.PathValue("file") {
	case "assistant.js":
		w.Header().Set("Content-Type", "text/javascript; charset=utf-8")
		body = a.js
	case "assistant.css":
		w.Header().Set("Content-Type", "text/css; charset=utf-8")
		body = a.css
	default:
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Write(body)
}

// inject adds the assistant's tags to an HTML page from the frontend. Anything that is not a plain, uncompressed
// HTML document with a head is passed on as it came.
func (a *assistant) inject(res *http.Response) error {
	if res.Request.Method != http.MethodGet || res.StatusCode != http.StatusOK ||
		!strings.HasPrefix(res.Header.Get("Content-Type"), "text/html") || res.Header.Get("Content-Encoding") != "" ||
		res.ContentLength > maxInjectBody {
		return nil
	}
	body, err := io.ReadAll(io.LimitReader(res.Body, maxInjectBody+1))
	res.Body.Close()
	if err != nil {
		return err
	}
	if i := bytes.Index(body, []byte("</head>")); i >= 0 && len(body) <= maxInjectBody {
		out := make([]byte, 0, len(body)+len(a.tags))
		out = append(append(append(out, body[:i]...), a.tags...), body[i:]...)
		body = out
	}
	res.Body = io.NopCloser(bytes.NewReader(body))
	res.ContentLength = int64(len(body))
	res.Header.Set("Content-Length", strconv.Itoa(len(body)))
	return nil
}
