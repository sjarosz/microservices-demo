package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
)

// fakeConcierge answers A2A SendMessage requests, and remembers them.
type fakeConcierge struct {
	srv   *httptest.Server
	mu    sync.Mutex
	got   []conciergeCall
	scope string // when set, every answer asks the client to approve it
}

type conciergeCall struct {
	auth, contextID, messageID, text string
	meta                             map[string]any
}

func newFakeConcierge(t *testing.T) *fakeConcierge {
	c := &fakeConcierge{}
	c.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Method string `json:"method"`
			ID     any    `json:"id"`
			Params struct {
				Message a2aMessage `json:"message"`
			} `json:"params"`
		}
		json.NewDecoder(r.Body).Decode(&req)
		m := req.Params.Message
		c.mu.Lock()
		c.got = append(c.got, conciergeCall{r.Header.Get("Authorization"), m.ContextID, m.MessageID, m.Parts[0].Text, m.Metadata})
		scope := c.scope
		c.mu.Unlock()
		state, meta := "TASK_STATE_COMPLETED", map[string]any{}
		if scope != "" {
			state, meta = "TASK_STATE_AUTH_REQUIRED", map[string]any{"scope": scope}
		}
		writeJSON(w, 200, map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": map[string]any{"task": map[string]any{
			"id": "t1", "contextId": m.ContextID, "status": map[string]any{"state": state, "message": map[string]any{
				"messageId": "r1", "role": "ROLE_AGENT", "parts": []any{map[string]any{"text": "Re: " + m.Parts[0].Text}},
				"metadata": meta}}}}})
	}))
	t.Cleanup(c.srv.Close)
	return c
}

func (c *fakeConcierge) calls() []conciergeCall {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]conciergeCall(nil), c.got...)
}

type readResult struct {
	ConversationID string      `json:"conversation_id"`
	Events         []convEvent `json:"events"`
	Cursor         string      `json:"cursor"`
	Working        bool        `json:"working"`
	Handoff        string      `json:"handoff"`
	Responder      string      `json:"responder"`
	Closed         bool        `json:"closed"`
	Error          string      `json:"error"`
}

// talk sends one conversation request as the fake agent, and reads the answer.
func (a *fakeAgent) talk(method, path, body, token string, change ...func(map[string]any)) (int, readResult, http.Header) {
	a.s.t.Helper()
	var c func(map[string]any)
	if len(change) > 0 {
		c = change[0]
	}
	res, out := a.s.do(method, path, body, "", a.headers(method, path, token, c))
	var r readResult
	json.Unmarshal([]byte(out), &r)
	return res.StatusCode, r, res.Header
}

func msg(id, text string) string {
	return `{"id":"` + id + `","message":{"author":{"type":"agent"},"text":"` + text + `"}}`
}

func types(r readResult) string {
	var out []string
	for _, e := range r.Events {
		out = append(out, e.Type)
	}
	return strings.Join(out, ",")
}

func TestConversationSignedOut(t *testing.T) {
	s := newSite(t)
	a := newFakeAgent(s)
	status, r, _ := a.talk("POST", conversationsPath+"?wait=5", msg("m1", "Which funds hold bonds?"), "")
	if status != http.StatusCreated || r.ConversationID == "" || r.Working || types(r) != "message,message" {
		t.Fatalf("HTTP %d %+v", status, r)
	}
	if reply := r.Events[1].Message; reply.Role != "company" || reply.Text != "Re: Which funds hold bonds?" ||
		reply.AsOfRequest != "m1" || reply.Author["type"] != "agent" {
		t.Errorf("reply: %+v", reply)
	}
	got := s.concierge.calls()
	if len(got) != 1 || got[0].auth != "" || got[0].contextID != r.ConversationID || got[0].messageID != "m1" ||
		got[0].meta["author"] != "agent" || got[0].meta["poppy_client"] != testAgent {
		t.Errorf("the concierge got %+v", got)
	}
	// Reading from the last cursor finds nothing new.
	status, r2, _ := a.talk("GET", conversationsPath+"/"+r.ConversationID+"/events?cursor="+r.Cursor, "", "")
	if status != 200 || len(r2.Events) != 0 || r2.Cursor != r.Cursor {
		t.Errorf("read again: HTTP %d %+v", status, r2)
	}
	if status, r2, _ = a.talk("GET", conversationsPath+"/"+r.ConversationID+"/events?cursor=evt_99", "", ""); status != 400 || r2.Error != "invalid_cursor" {
		t.Errorf("unknown cursor: HTTP %d %+v", status, r2)
	}
}

func TestConversationAsksForSignInWhenTheConciergeNeedsIt(t *testing.T) {
	s := newSite(t)
	a := newFakeAgent(s)
	s.concierge.scope = "orders:write"
	status, r, h := a.talk("POST", conversationsPath+"?wait=5", msg("m1", "Invest $500 in CIGBL"), "")
	if types(r) != "message,message,authorization" || r.Events[2].Error != "insufficient_scope" || r.Events[2].Scope != "orders:write" {
		t.Errorf("events: %+v", r.Events)
	}
	if c := h.Get("WWW-Authenticate"); status != 201 || !strings.Contains(c, `scope="orders:write"`) ||
		!strings.Contains(c, `error="insufficient_scope"`) || !strings.Contains(c, "resource_metadata=") {
		t.Errorf("HTTP %d, challenge %q", status, c)
	}
}

func TestConversationCarriesTheClientsTokenAndBelongsToTheirAccount(t *testing.T) {
	s := newSite(t)
	a := newFakeAgent(s)
	cookie := s.connect()
	s.do("POST", "/connect", "decision=allow", cookie, form)
	tok := a.token(nil)
	status, r, _ := a.talk("POST", conversationsPath+"?wait=5", msg("m1", "What phone do you have for me?"), tok)
	if status != 201 || len(s.concierge.calls()) != 1 || s.concierge.calls()[0].auth != "Bearer "+tok {
		t.Fatalf("HTTP %d, concierge got %+v", status, s.concierge.calls())
	}
	events := conversationsPath + "/" + r.ConversationID + "/events"
	if status, _, h := a.talk("GET", events, "", ""); status != 401 || !strings.Contains(h.Get("WWW-Authenticate"), "invalid_token") {
		t.Errorf("signed out, after it used the account: HTTP %d", status)
	}
	if status, _, _ := a.talk("GET", events, "", a.token(map[string]any{"sub": "user-2"})); status != 401 {
		t.Errorf("another client's token (not connected): HTTP %d", status)
	}
	if status, r, _ := a.talk("GET", events, "", tok, func(c map[string]any) { c["sub"] = "usr_2" }); status != 404 || r.Error != "conversation_not_found" {
		t.Errorf("another User ID: HTTP %d %+v", status, r)
	}
	for name, c := range map[string]map[string]any{"another agent's token": {"client_id": "https://muse.example/a.json"},
		"a token for another service": {"aud": s.bff.URL + "/mcp"}, "an expired token": {"exp": 1}} {
		if status, _, _ := a.talk("GET", events, "", a.token(c)); status != 401 {
			t.Errorf("%s: HTTP %d", name, status)
		}
	}
	if status, r, _ := a.talk("GET", events, "", tok); status != 200 || len(r.Events) != 2 {
		t.Errorf("the owner: HTTP %d %+v", status, r)
	}
	s.b.agents.store.take(t.Context(), linkKey(testAgent, "user-1"), &agentLink{}) // the client's sign-in ended
	if status, _, h := a.talk("GET", events, "", tok); status != 401 || !strings.Contains(h.Get("WWW-Authenticate"), "invalid_token") {
		t.Errorf("after the sign-in ended: HTTP %d", status)
	}
}

func TestConversationRequestsNeedASessionAndAnID(t *testing.T) {
	s := newSite(t)
	a := newFakeAgent(s)
	if res, body := s.do("POST", conversationsPath, msg("m1", "hi"), ""); res.StatusCode != 400 || !strings.Contains(body, "version_unsupported") {
		t.Errorf("no Poppy headers: HTTP %d %s", res.StatusCode, body)
	}
	if res, body := s.do("POST", conversationsPath, msg("m1", "hi"), "", func(r *http.Request) { r.Header.Set("Poppy-Version", "1.0") }); res.StatusCode != 400 || !strings.Contains(body, "invalid_session") {
		t.Errorf("no Session header: HTTP %d %s", res.StatusCode, body)
	}
	if status, _, _ := a.talk("POST", conversationsPath, msg("m1", "hi"), "", func(c map[string]any) { c["htu"] = s.bff.URL + "/" }); status != 400 {
		t.Errorf("signed for another path: HTTP %d", status)
	}
	for name, body := range map[string]string{"no id": `{"message":{"text":"hi"}}`, "a bad id": msg("m 1", "hi"),
		"no content": `{"id":"m2","message":{"author":{"type":"agent"}}}`, "no message": `{"id":"m3"}`} {
		if status, r, _ := a.talk("POST", conversationsPath, body, ""); status != 400 || r.Error != "invalid_request" {
			t.Errorf("%s: HTTP %d %+v", name, status, r)
		}
	}
}

func TestConversationRetriesAreSafe(t *testing.T) {
	s := newSite(t)
	a := newFakeAgent(s)
	_, first, _ := a.talk("POST", conversationsPath+"?wait=5", msg("m1", "hi"), "")
	status, again, _ := a.talk("POST", conversationsPath, msg("m1", "hi"), "")
	if status != 201 || again.ConversationID != first.ConversationID || len(s.concierge.calls()) != 1 {
		t.Errorf("a retry: HTTP %d %s, concierge called %d times", status, again.ConversationID, len(s.concierge.calls()))
	}
	if status, r, _ := a.talk("POST", conversationsPath, msg("m1", "something else"), ""); status != 409 || r.Error != "request_id_conflict" {
		t.Errorf("the same ID, another body: HTTP %d %+v", status, r)
	}
}

func TestConversationHandoffCloseAndDirect(t *testing.T) {
	s := newSite(t)
	a := newFakeAgent(s)
	_, r, _ := a.talk("POST", conversationsPath+"?wait=5", msg("m1", "hi"), "")
	base := conversationsPath + "/" + r.ConversationID

	_, h, _ := a.talk("POST", base+"/handoff?wait=5&cursor="+r.Cursor, `{"id":"h1"}`, "")
	if types(h) != "state,message,state" || h.Events[0].Handoff != "pending" || h.Events[2].Handoff != "none" || h.Responder != "agent" {
		t.Errorf("handoff: %+v", h)
	}

	status, d, _ := a.talk("POST", conversationsPath+"?wait=5", `{"id":"d1","parent_conversation_id":"`+r.ConversationID+
		`","message":{"author":{"type":"human"},"text":"It's me"}}`, "")
	if status != 201 || d.ConversationID == r.ConversationID || types(d) != "message,message" {
		t.Fatalf("direct: HTTP %d %+v", status, d)
	}
	if last := s.concierge.calls()[len(s.concierge.calls())-1]; last.contextID != r.ConversationID || last.meta["author"] != "human" {
		t.Errorf("the concierge got the direct message as %+v", last)
	}
	if status, e, _ := a.talk("POST", base+"/messages", msg("m2", "hello?"), ""); status != 409 || e.Error != "direct_conversation_open" {
		t.Errorf("message to the parent while direct is open: HTTP %d %+v", status, e)
	}
	if status, _, _ := a.talk("POST", conversationsPath+"/"+d.ConversationID+"/close", `{"id":"c1"}`, ""); status != 202 {
		t.Errorf("close direct: HTTP %d", status)
	}
	var parent readResult
	for range 20 { // the parent hears of it just after
		if _, parent, _ = a.talk("GET", base+"/events?cursor="+h.Cursor, "", ""); len(parent.Events) >= 2 {
			break
		}
	}
	if types(parent) != "direct_opened,direct_closed" {
		t.Errorf("parent after the direct conversation: %+v", parent)
	}

	if status, _, _ := a.talk("POST", base+"/close", `{"id":"c2"}`, ""); status != 202 {
		t.Errorf("close: HTTP %d", status)
	}
	if status, e, _ := a.talk("POST", base+"/messages", msg("m3", "still there?"), ""); status != 409 || e.Error != "conversation_closed" {
		t.Errorf("after close: HTTP %d %+v", status, e)
	}
	if status, _, _ := a.talk("POST", base+"/close", `{"id":"c3"}`, ""); status != 202 {
		t.Errorf("closing again: HTTP %d", status)
	}
}

func TestOnlyOfferedScopesAreAskedFor(t *testing.T) {
	for in, want := range map[string]string{
		"profile:read":               "profile:read",
		"profile":                    "",
		"profile orders:write fleet": "orders:write",
		"contact:write profile:read": "contact:write profile:read",
	} {
		if got := offeredScopes(in); got != want {
			t.Errorf("offeredScopes(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestTheBFFSendsItsOwnTokenOnlyWhenTheClientSentNone(t *testing.T) {
	var got []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = append(got, r.Header.Get("Authorization"))
		w.Write([]byte(`{"jsonrpc":"2.0","id":"1","result":{"message":{"messageId":"r","role":"ROLE_AGENT","parts":[{"text":"ok"}]}}}`))
	}))
	defer srv.Close()
	file := filepath.Join(t.TempDir(), "token")
	os.WriteFile(file, []byte("bff-workload\n"), 0o600)
	c := newConcierge(srv.URL, file)
	ctx := context.Background()
	c.send(ctx, "c1", "m1", "hi", nil, "")
	c.send(ctx, "c1", "m2", "hi", nil, "client-token")
	os.WriteFile(file, []byte("renewed"), 0o600)
	c.send(ctx, "c1", "m3", "hi", nil, "")
	want := []string{"Bearer bff-workload", "Bearer client-token", "Bearer renewed"}
	if !slices.Equal(got, want) {
		t.Errorf("the concierge got %q, want %q", got, want)
	}
	if newConcierge(srv.URL, "").ownToken() != "" {
		t.Error("without a token file the BFF must send no token of its own")
	}
}
