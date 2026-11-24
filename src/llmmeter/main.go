// llmmeter sits between the shop's AI services and the LLM provider. It does two things:
//
//   - it holds the provider's API key, so no other service (and no image) has it: callers send any key, the meter
//     replaces it with the real one;
//   - it adds up what each call costs from the token usage the provider reports, and refuses calls once the month's
//     budget is spent (HTTP 429). The budget is LLM_MONTHLY_BUDGET_USD and can be changed without a rebuild.
//
// It speaks no API of its own: it forwards whatever it is sent to LLM_UPSTREAM (default https://api.openai.com).
// GET /meter/status shows the month so far.
package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/http/httputil"
	"net/url"
	"os"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/redis/go-redis/v9"
)

// price is US dollars per million tokens.
type price struct {
	In     float64 `json:"in"`
	Cached float64 `json:"cached"`
	Out    float64 `json:"out"`
}

// Defaults for the models NLWeb uses out of the box (OpenAI list prices, November 2026). Override or extend with
// LLM_PRICES, a JSON object of the same shape. A model is matched by the longest name it starts with; a model with
// no match is charged at LLM_UNKNOWN_PRICE so that nothing is free by accident.
var prices = map[string]price{
	"gpt-4.1":                {In: 2.00, Cached: 0.50, Out: 8.00},
	"gpt-4.1-mini":           {In: 0.40, Cached: 0.10, Out: 1.60},
	"gpt-4.1-nano":           {In: 0.10, Cached: 0.025, Out: 0.40},
	"text-embedding-3-small": {In: 0.02},
	"text-embedding-3-large": {In: 0.13},
}
var unknown = price{In: 10, Cached: 10, Out: 40}

func priceOf(model string) (price, bool) {
	names := make([]string, 0, len(prices))
	for n := range prices {
		names = append(names, n)
	}
	sort.Slice(names, func(i, j int) bool { return len(names[i]) > len(names[j]) })
	for _, n := range names {
		if strings.HasPrefix(model, n) {
			return prices[n], true
		}
	}
	return unknown, false
}

// usage covers the shapes of the chat completions, responses and embeddings APIs.
type usage struct {
	Model string `json:"model"`
	Usage *struct {
		PromptTokens     int64 `json:"prompt_tokens"`
		CompletionTokens int64 `json:"completion_tokens"`
		InputTokens      int64 `json:"input_tokens"`
		OutputTokens     int64 `json:"output_tokens"`
		PromptDetails    struct {
			Cached int64 `json:"cached_tokens"`
		} `json:"prompt_tokens_details"`
		InputDetails struct {
			Cached int64 `json:"cached_tokens"`
		} `json:"input_tokens_details"`
	} `json:"usage"`
}

// cost returns micro-dollars.
func cost(u usage) (int64, bool) {
	if u.Usage == nil {
		return 0, false
	}
	in := u.Usage.PromptTokens + u.Usage.InputTokens
	out := u.Usage.CompletionTokens + u.Usage.OutputTokens
	cached := u.Usage.PromptDetails.Cached + u.Usage.InputDetails.Cached
	if cached > in {
		cached = in
	}
	p, known := priceOf(u.Model)
	if !known {
		log.Printf("no price for model %q: charged at the unknown-model rate", u.Model)
	}
	return int64(float64(in-cached)*p.In + float64(cached)*p.Cached + float64(out)*p.Out), true
}

// ledger keeps the month's spend. Redis when REDIS_ADDR is set, so a restart does not forget it.
type ledger struct {
	rdb *redis.Client
	mu  sync.Mutex
	mem map[string]int64
}

func month() string { return time.Now().UTC().Format("2006-01") }

func (l *ledger) add(micro int64) {
	if l.rdb != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		pipe := l.rdb.TxPipeline()
		pipe.IncrBy(ctx, "llm:spend:"+month(), micro)
		pipe.Incr(ctx, "llm:calls:"+month())
		if _, err := pipe.Exec(ctx); err != nil {
			log.Printf("ledger: %v", err)
		}
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	l.mem["spend:"+month()] += micro
	l.mem["calls:"+month()]++
}

func (l *ledger) read() (spend, calls int64, err error) {
	if l.rdb != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		vals, err := l.rdb.MGet(ctx, "llm:spend:"+month(), "llm:calls:"+month()).Result()
		if err != nil {
			return 0, 0, err
		}
		for i, v := range vals {
			if s, ok := v.(string); ok {
				n, _ := strconv.ParseInt(s, 10, 64)
				if i == 0 {
					spend = n
				} else {
					calls = n
				}
			}
		}
		return spend, calls, nil
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.mem["spend:"+month()], l.mem["calls:"+month()], nil
}

func env(k, def string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return def
}

func main() {
	upstream, err := url.Parse(env("LLM_UPSTREAM", "https://api.openai.com"))
	if err != nil || upstream.Host == "" {
		log.Fatal("LLM_UPSTREAM must be an absolute URL")
	}
	apiKey := os.Getenv("LLM_API_KEY")
	if apiKey == "" {
		log.Fatal("LLM_API_KEY must be set: the meter is the only holder of the provider's key")
	}
	budget, err := strconv.ParseFloat(env("LLM_MONTHLY_BUDGET_USD", "200"), 64)
	if err != nil || budget < 0 {
		log.Fatal("LLM_MONTHLY_BUDGET_USD must be a number")
	}
	if v := os.Getenv("LLM_PRICES"); v != "" {
		extra := map[string]price{}
		if err := json.Unmarshal([]byte(v), &extra); err != nil {
			log.Fatalf("LLM_PRICES: %v", err)
		}
		for k, p := range extra {
			prices[k] = p
		}
	}
	if v := os.Getenv("LLM_UNKNOWN_PRICE"); v != "" {
		if err := json.Unmarshal([]byte(v), &unknown); err != nil {
			log.Fatalf("LLM_UNKNOWN_PRICE: %v", err)
		}
	}
	led := &ledger{mem: map[string]int64{}}
	if addr := os.Getenv("REDIS_ADDR"); addr != "" {
		led.rdb = redis.NewClient(&redis.Options{Addr: addr})
	}

	proxy := &httputil.ReverseProxy{
		Rewrite: func(pr *httputil.ProxyRequest) {
			pr.SetURL(upstream)
			pr.Out.Host = upstream.Host
			pr.Out.Header.Set("Authorization", "Bearer "+apiKey)
			pr.Out.Header.Del("Accept-Encoding") // plain JSON back, so usage can be read
		},
		FlushInterval: -1,
		ModifyResponse: func(res *http.Response) error {
			if res.StatusCode != http.StatusOK {
				return nil
			}
			ct := res.Header.Get("Content-Type")
			if strings.HasPrefix(ct, "text/event-stream") {
				res.Body = &streamMeter{body: res.Body, led: led}
				return nil
			}
			if !strings.HasPrefix(ct, "application/json") {
				return nil
			}
			body, err := io.ReadAll(res.Body)
			res.Body.Close()
			if err != nil {
				return err
			}
			res.Body = io.NopCloser(bytes.NewReader(body))
			var u usage
			if json.Unmarshal(body, &u) == nil {
				if c, ok := cost(u); ok {
					led.add(c)
				}
			}
			return nil
		},
	}

	mux := http.NewServeMux()
	mux.HandleFunc("GET /meter/healthz", func(w http.ResponseWriter, _ *http.Request) { w.Write([]byte("ok")) })
	mux.HandleFunc("GET /meter/status", func(w http.ResponseWriter, _ *http.Request) {
		spend, calls, err := led.read()
		if err != nil {
			http.Error(w, "ledger unavailable", http.StatusServiceUnavailable)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(map[string]any{"month": month(), "spent_usd": float64(spend) / 1e6,
			"budget_usd": budget, "metered_calls": calls})
	})
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		spend, _, err := led.read()
		if err != nil { // without a ledger there is no limit to enforce, so nothing goes out
			http.Error(w, `{"error":{"message":"LLM budget ledger unavailable","type":"budget_unavailable"}}`,
				http.StatusServiceUnavailable)
			return
		}
		if float64(spend)/1e6 >= budget {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusTooManyRequests)
			fmt.Fprintf(w, `{"error":{"message":"The monthly LLM budget of $%.2f is spent.","type":"budget_exceeded","code":"budget_exceeded"}}`, budget)
			return
		}
		proxy.ServeHTTP(w, r)
	})

	addr := ":" + env("PORT", "8080")
	log.Printf("llmmeter on %s, upstream %s, budget $%.2f a month, ledger in %s", addr, upstream, budget,
		map[bool]string{true: "redis", false: "memory"}[led.rdb != nil])
	log.Fatal((&http.Server{Addr: addr, Handler: mux, ReadHeaderTimeout: 10 * time.Second}).ListenAndServe())
}

// streamMeter passes a server-sent-event stream through and charges the usage block the provider puts in it (the
// last chunk, when the caller asked for stream_options.include_usage; the final event of the responses API).
type streamMeter struct {
	body io.ReadCloser
	led  *ledger
	buf  []byte
	seen bool
}

func (s *streamMeter) Read(p []byte) (int, error) {
	n, err := s.body.Read(p)
	s.buf = append(s.buf, p[:n]...)
	for {
		i := bytes.IndexByte(s.buf, '\n')
		if i < 0 {
			break
		}
		line := bytes.TrimSpace(s.buf[:i])
		s.buf = s.buf[i+1:]
		if !bytes.HasPrefix(line, []byte("data:")) || !bytes.Contains(line, []byte(`"usage"`)) {
			continue
		}
		data := bytes.TrimSpace(line[5:])
		var u usage
		var wrapped struct {
			Response usage `json:"response"`
		}
		if json.Unmarshal(data, &u) == nil && u.Usage == nil && json.Unmarshal(data, &wrapped) == nil {
			u = wrapped.Response
		}
		if c, ok := cost(u); ok {
			s.led.add(c)
			s.seen = true
		}
	}
	if len(s.buf) > 1<<20 {
		s.buf = nil
	}
	return n, err
}

func (s *streamMeter) Close() error {
	if !s.seen {
		log.Print("a streamed call reported no usage and was not charged")
	}
	return s.body.Close()
}
