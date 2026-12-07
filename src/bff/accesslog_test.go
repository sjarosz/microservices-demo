package main

import (
	"bytes"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
)

func TestAccessLog(t *testing.T) {
	var buf bytes.Buffer
	log.SetOutput(&buf)
	defer log.SetOutput(os.Stderr)
	h := withAccessLog(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusTeapot) }))

	r := httptest.NewRequest("GET", "/product/OLJCESPC7Z", nil)
	r.Header.Set("User-Agent", "Mozilla/5.0 (Macintosh)")
	r.Header.Set("Accept", "text/html")
	r.Header.Set("X-Forwarded-For", "203.0.113.7, 10.0.0.1")
	r.Header.Set("Referer", "https://shop.test/poppy/browser-session?code=secret")
	r.AddCookie(&http.Cookie{Name: "shop_session-id", Value: "98dab732-0aa2-474e-a801"})
	h.ServeHTTP(httptest.NewRecorder(), r)
	line := buf.String()
	for _, want := range []string{"access: GET /product/OLJCESPC7Z 418", "browser", "visitor=98dab732", "accept=html",
		"ip=203.0.113.7", "referer=https://shop.test/poppy/browser-session ", `ua="Mozilla/5.0 (Macintosh)"`} {
		if !strings.Contains(line, want) {
			t.Errorf("missing %q in %s", want, line)
		}
	}
	if strings.Contains(line, "secret") || strings.Contains(line, "474e") {
		t.Errorf("logged a join code or a whole cookie: %s", line)
	}

	buf.Reset()
	r = httptest.NewRequest("POST", "/mcp", strings.NewReader(`{"method":"tools/call","params":{"name":"checkout"}}`))
	r.Header.Set("Poppy-Version", "1.0")
	h.ServeHTTP(httptest.NewRecorder(), r)
	if l := buf.String(); !strings.Contains(l, "poppy-agent call=tools/call:checkout") || !strings.Contains(l, "visitor=new") {
		t.Errorf("mcp line: %s", l)
	}

	buf.Reset()
	h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest("GET", "/static/styles/styles.css", nil))
	if buf.Len() != 0 {
		t.Errorf("static file logged: %s", buf.String())
	}
}

func TestVisitorKind(t *testing.T) {
	for _, c := range []struct{ path, header, value, want string }{
		{"/", "User-Agent", "Mozilla/5.0 Chrome/130", "browser"},
		{"/", "User-Agent", "python-httpx/0.27", "script"},
		{"/", "Signature-Agent", `"https://chatgpt.com"`, "signed-agent"},
		{"/mcp", "User-Agent", "node", "mcp-client"},
		{"/mcp", "Poppy-Session", "x", "poppy-agent"},
	} {
		r := httptest.NewRequest("GET", c.path, nil)
		r.Header.Set("User-Agent", "Mozilla/5.0")
		r.Header.Set(c.header, c.value)
		if got := visitorKind(r); got != c.want {
			t.Errorf("%s %s=%s: %s, want %s", c.path, c.header, c.value, got, c.want)
		}
	}
}
