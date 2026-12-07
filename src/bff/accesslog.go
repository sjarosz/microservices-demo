package main

import (
	"log"
	"net/http"
	"strings"
	"time"
)

// Access log: one line for every outside request the BFF serves, so a demo can see how a visitor reached the shop
// (a browser, a personal agent over Poppy, a plain MCP client, a signed bot) and what it asked for. Every outside
// request passes through the BFF, so this sees what an extra logging proxy in front of it would. Static files and
// health checks are left out. ACCESS_LOG=off turns it off.
//
//	access: GET /product/OLJCESPC7Z 200 12ms browser visitor=98dab732 accept=html ip=203.0.113.7 ua="Mozilla/5.0 …"
//
// visitor is the start of the shop_session-id cookie, which is the frontend log's "session": the two logs can be
// read side by side. No cookie, token or body is logged whole.

type statusWriter struct {
	http.ResponseWriter
	status int
}

func (s *statusWriter) WriteHeader(code int) {
	if s.status == 0 {
		s.status = code
	}
	s.ResponseWriter.WriteHeader(code)
}

func (s *statusWriter) Write(b []byte) (int, error) {
	if s.status == 0 {
		s.status = http.StatusOK
	}
	return s.ResponseWriter.Write(b)
}

func (s *statusWriter) Flush() {
	if f, ok := s.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}

func (s *statusWriter) Unwrap() http.ResponseWriter { return s.ResponseWriter }

func quiet(path string) bool {
	return strings.HasPrefix(path, "/static/") || strings.HasPrefix(path, "/bff/assets/") ||
		path == "/bff/healthz" || path == "/favicon.ico"
}

func withAccessLog(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if quiet(r.URL.Path) {
			next.ServeHTTP(w, r)
			return
		}
		call := ""
		if r.URL.Path == "/mcp" {
			call = " call=" + strings.ReplaceAll(mcpCall(r), " ", ":")
		}
		start := time.Now()
		sw := &statusWriter{ResponseWriter: w}
		next.ServeHTTP(sw, r)
		if sw.status == 0 {
			sw.status = http.StatusOK
		}
		log.Printf("access: %s %s %d %dms %s%s%s", r.Method, r.URL.Path, sw.status,
			time.Since(start).Milliseconds(), visitorKind(r), call, accessDetails(r))
	})
}

// visitorKind is a best guess from the headers, not proof of who is calling.
func visitorKind(r *http.Request) string {
	ua := strings.ToLower(r.UserAgent())
	switch {
	case r.Header.Get("Poppy-Session") != "" || r.Header.Get("Poppy-Version") != "":
		return "poppy-agent"
	case r.Header.Get("Signature-Agent") != "" || r.Header.Get("Signature-Input") != "":
		return "signed-agent"
	case r.URL.Path == "/mcp":
		return "mcp-client"
	case ua == "" || strings.Contains(ua, "bot") || strings.Contains(ua, "crawl") || strings.Contains(ua, "spider") ||
		strings.Contains(ua, "python") || strings.Contains(ua, "curl") || strings.Contains(ua, "node") ||
		strings.Contains(ua, "go-http") || strings.Contains(ua, "headless"):
		return "script"
	}
	return "browser"
}

func accessDetails(r *http.Request) string {
	var b strings.Builder
	if c, err := r.Cookie("shop_session-id"); err == nil {
		b.WriteString(" visitor=" + short(c.Value))
	} else {
		b.WriteString(" visitor=new")
	}
	accept := r.Header.Get("Accept")
	switch {
	case strings.Contains(accept, "text/html"):
		b.WriteString(" accept=html")
	case strings.Contains(accept, "text/event-stream"):
		b.WriteString(" accept=sse")
	case strings.Contains(accept, "json"):
		b.WriteString(" accept=json")
	}
	if v := r.Header.Get("Signature-Agent"); v != "" {
		b.WriteString(" signature-agent=" + clip(v, 100))
	}
	if r.Header.Get("Authorization") != "" {
		b.WriteString(" authorization=yes")
	}
	if ref := r.Referer(); ref != "" { // without its query, which can hold a join code
		if i := strings.IndexAny(ref, "?#"); i >= 0 {
			ref = ref[:i]
		}
		b.WriteString(" referer=" + clip(ref, 100))
	}
	ip := r.Header.Get("X-Forwarded-For")
	if i := strings.IndexByte(ip, ','); i >= 0 {
		ip = ip[:i]
	}
	if ip = strings.TrimSpace(ip); ip == "" {
		ip = r.RemoteAddr
	}
	b.WriteString(" ip=" + ip)
	b.WriteString(` ua="` + clip(strings.ReplaceAll(r.UserAgent(), `"`, `'`), 160) + `"`)
	return b.String()
}

func clip(s string, n int) string {
	if len(s) > n {
		return s[:n] + "…"
	}
	return s
}
