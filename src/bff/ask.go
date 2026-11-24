package main

import (
	"net/http"
	"net/http/httputil"
	"net/url"
)

// /ask is the shop's natural-language endpoint, the NLWeb protocol's "ask": people (the on-site chat) and AI agents
// call it on the shop's own host, through the same gateway and BFF as every page. The BFF forwards it to the NLWeb
// service inside the cluster, pinned to the shop's own site and to the parameters the protocol defines, so a caller
// cannot point NLWeb at other data or change its configuration.

var askParams = []string{"query", "prev", "decontextualized_query", "streaming", "query_id", "mode"}

const maxAskQuery = 500

func newAskProxy(target *url.URL, site string) http.Handler {
	proxy := &httputil.ReverseProxy{
		Rewrite: func(pr *httputil.ProxyRequest) {
			in := pr.In.URL.Query()
			out := url.Values{"site": {site}}
			for _, k := range askParams {
				if v := in.Get(k); v != "" {
					out.Set(k, v)
				}
			}
			pr.SetURL(target)
			pr.Out.URL.Path, pr.Out.URL.RawQuery = "/ask", out.Encode()
			pr.Out.Header.Del("Cookie") // NLWeb needs no session of ours
			pr.Out.Header.Del(contextHeader)
		},
		FlushInterval: -1, // answers stream as server-sent events
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query().Get("query")
		if q == "" || len(q) > maxAskQuery {
			http.Error(w, "query is required, up to 500 characters", http.StatusBadRequest)
			return
		}
		proxy.ServeHTTP(w, r)
	})
}
