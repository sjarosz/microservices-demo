package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Poppy conversations (section 8): how a personal agent talks with Cymbal's Company Agent, the concierge.
//
//	POST /poppy/conversations                     start one, with its first message (8.3), or a Direct Conversation (8.10)
//	POST /poppy/conversations/{id}/messages       another message
//	GET  /poppy/conversations/{id}/events         what happened since a cursor, waiting up to ?wait= seconds (8.5)
//	POST /poppy/conversations/{id}/handoff        ask for a person (8.9): Cymbal has none, and says so
//	POST /poppy/conversations/{id}/handoff/cancel
//	POST /poppy/conversations/{id}/close          (8.12)
//
// The BFF keeps each conversation in Redis: its owner, its events and its state. It hands the conversation's messages
// to the concierge one at a time, in the order it accepted them, and records the replies. The concierge needs the
// client's access token to act for them, so each message goes with the token the agent sent it with, if any.
// Events are read as JSON; the BFF doesn't stream them (8.6 lets a Company choose).
//
// One BFF replica: the order of a conversation's messages is kept in memory.

const (
	conversationsPath = "/poppy/conversations"
	conversationTTL   = 24 * time.Hour
	maxWait           = 30 * time.Second
	maxEventsPerRead  = 100
)

var poppyID = regexp.MustCompile(`^[A-Za-z0-9_-]{1,256}$`)

type convMessage struct {
	ID          string         `json:"id,omitempty"`
	Role        string         `json:"role,omitempty"`
	AsOfRequest string         `json:"as_of_request,omitempty"`
	AsOfCursor  string         `json:"as_of_cursor,omitempty"`
	Author      map[string]any `json:"author"`
	Text        string         `json:"text,omitempty"`
	Data        map[string]any `json:"data,omitempty"`
	Context     map[string]any `json:"context,omitempty"`
	Extensions  map[string]any `json:"extensions,omitempty"`
}

type convEvent struct {
	ID        string       `json:"id"`
	Type      string       `json:"type"`
	CreatedAt string       `json:"created_at"`
	Message   *convMessage `json:"message,omitempty"`
	Handoff   string       `json:"handoff,omitempty"`
	Responder string       `json:"responder,omitempty"`
	Closed    *bool        `json:"closed,omitempty"`
	Error     string       `json:"error,omitempty"`
	Scope     string       `json:"scope,omitempty"`
	Conv      string       `json:"conversation_id,omitempty"`
}

type conversation struct {
	ID        string         `json:"id"`
	Agent     string         `json:"agent"`             // the personal agent's client_id
	User      string         `json:"user"`              // the User ID it gave Cymbal (5.1)
	Account   string         `json:"account,omitempty"` // the client's account in AIC, once a request used it
	Parent    string         `json:"parent,omitempty"`  // set on a Direct Conversation
	Direct    string         `json:"direct,omitempty"`  // the open Direct Conversation of this one
	Events    []convEvent    `json:"events"`
	Pending   int            `json:"pending"` // requests accepted but not acted on yet
	Handoff   string         `json:"handoff"`
	Responder string         `json:"responder"`
	Closed    bool           `json:"closed"`
	Context   map[string]any `json:"context,omitempty"`
}

func conversationKey(id string) string { return "bff:poppy:cnv:" + id }

// requestRecord remembers an accepted request, so a retry gets the same answer (8.3).
type requestRecord struct {
	Path   string `json:"path"`
	Body   string `json:"body"` // a hash
	Status int    `json:"status"`
	Conv   string `json:"conversation_id"`
}

func requestKey(agent, user, id string) string {
	h := sha256.Sum256([]byte(agent + "\x00" + user + "\x00" + id))
	return "bff:poppy:req:" + hex.EncodeToString(h[:])
}

// conversations runs the conversations: a lock for their records, and a queue of work for each.
type conversations struct {
	mu     sync.Mutex
	queues map[string]chan convJob
	locks  sync.Map // id -> *sync.Mutex
}

type convJob struct {
	kind      string // message, handoff, cancel
	requestID string
	message   *convMessage
	token     string
}

func (b *BFF) conversationRoutes(mux *http.ServeMux) {
	mux.HandleFunc("POST "+conversationsPath, b.whenOn(b.startConversation))
	mux.HandleFunc("POST "+conversationsPath+"/{id}/messages", b.whenOn(b.conversationPost("message")))
	mux.HandleFunc("POST "+conversationsPath+"/{id}/handoff", b.whenOn(b.conversationPost("handoff")))
	mux.HandleFunc("POST "+conversationsPath+"/{id}/handoff/cancel", b.whenOn(b.conversationPost("cancel")))
	mux.HandleFunc("POST "+conversationsPath+"/{id}/close", b.whenOn(b.conversationPost("close")))
	mux.HandleFunc("GET "+conversationsPath+"/{id}/events", b.whenOn(b.conversationEvents))
}

func convError(w http.ResponseWriter, status int, code string, extra ...any) {
	body := map[string]any{"error": code}
	for i := 0; i+1 < len(extra); i += 2 {
		body[extra[i].(string)] = extra[i+1]
	}
	writeJSON(w, status, body)
}

// caller is who sent a conversation request: the agent and User the Session names, and the client's account if the
// request carries a valid access token for it.
type caller struct {
	who   *poppyIdentity
	token *agentToken
	raw   string
}

// conversationCaller checks the Session header, which every request must carry, and the access token, if any.
func (b *BFF) conversationCaller(w http.ResponseWriter, r *http.Request) (*caller, bool) {
	who, perr := b.agents.verify.verify(r.Context(), r)
	if perr != nil {
		log.Printf("agent: conversation refused: %v", perr)
		writeJSON(w, perr.Status, map[string]string{"error": perr.Code, "error_description": perr.Description})
		return nil, false
	}
	c := &caller{who: who, raw: bearer(r)}
	if c.raw == "" {
		return c, true
	}
	t, err := b.aic.agentToken(r.Context(), c.raw, b.agents.public)
	if err == nil && t.Agent != who.ClientID {
		err = errors.New("the token belongs to another agent")
	}
	if err == nil {
		// The agent is connected while its link lasts: the webhook removes it when the client's sign-in ends
		// (sessionend.go), and it expires with linkTTL otherwise.
		var link agentLink
		var found bool
		if found, err = b.agents.store.get(r.Context(), linkKey(t.Agent, t.Sub), &link); err == nil && !found {
			err = errors.New("the client's sign-in has ended")
		}
	}
	if err != nil {
		log.Printf("agent: %s: token refused: %v", who.ClientID, err)
		b.challenge(w, http.StatusUnauthorized, "invalid_token", "")
		return nil, false
	}
	c.token = t
	return c, true
}

// challenge tells the agent to sign in (again), as OAuth and Poppy (section 7) say.
func (b *BFF) challenge(w http.ResponseWriter, status int, code, scope string) {
	w.Header().Set("WWW-Authenticate", b.challengeValue(code, scope))
	writeJSON(w, status, map[string]string{"error": code, "error_description": "The client has to sign in again."})
}

// challengeValue is a Bearer challenge that points at Cymbal's protected resource metadata.
func (b *BFF) challengeValue(code, scope string) string {
	v := fmt.Sprintf("Bearer resource_metadata=%q", b.agents.public+"/.well-known/oauth-protected-resource")
	if scope != "" {
		v += fmt.Sprintf(", scope=%q", scope)
	}
	if code != "" {
		v += fmt.Sprintf(", error=%q", code)
	}
	return v
}

// owns says whether the caller may use this conversation (8.2), and binds it to the caller's account the first time
// they use one. A conversation that used an account needs that account's token; anything else is not found.
func (c *caller) owns(conv *conversation) (ok, needsSignIn bool) {
	if conv.Agent != c.who.ClientID || conv.User != c.who.Sub {
		return false, false
	}
	if conv.Account == "" {
		if c.token != nil {
			conv.Account = c.token.Sub
		}
		return true, false
	}
	if c.token == nil {
		return false, true
	}
	return c.token.Sub == conv.Account, false
}

type convPost struct {
	ID                   string          `json:"id"`
	Message              json.RawMessage `json:"message"`
	ParentConversationID string          `json:"parent_conversation_id"`
	UserRequestedEventID string          `json:"user_requested_event_id"`
}

// readPost reads a POST body, checks its request ID, and answers a retry of an accepted request with its first answer.
func (b *BFF) readPost(w http.ResponseWriter, r *http.Request, c *caller) (*convPost, string, bool) {
	raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 1<<16))
	var p convPost
	if err != nil || json.Unmarshal(raw, &p) != nil || !poppyID.MatchString(p.ID) {
		convError(w, http.StatusBadRequest, "invalid_request", "error_description", "send JSON with a request id")
		return nil, "", false
	}
	sum := sha256.Sum256(raw)
	hash := hex.EncodeToString(sum[:])
	var prior requestRecord
	found, err := b.agents.store.get(r.Context(), requestKey(c.who.ClientID, c.who.Sub, p.ID), &prior)
	if err != nil {
		http.Error(w, "Try again in a minute.", http.StatusServiceUnavailable)
		return nil, "", false
	}
	if found {
		if prior.Path != r.URL.Path || prior.Body != hash {
			convError(w, http.StatusConflict, "request_id_conflict")
		} else {
			b.respondAfterPost(w, r, prior.Status, prior.Conv)
		}
		return nil, "", false
	}
	return &p, hash, true
}

func (b *BFF) remember(ctx context.Context, c *caller, id, path, hash string, status int, conv string) {
	rec := requestRecord{Path: path, Body: hash, Status: status, Conv: conv}
	if err := b.agents.store.set(ctx, requestKey(c.who.ClientID, c.who.Sub, id), rec, conversationTTL); err != nil {
		log.Printf("agent: conversation request not remembered: %v", err)
	}
}

func parseMessage(raw json.RawMessage) (*convMessage, error) {
	var m convMessage
	if len(raw) == 0 || json.Unmarshal(raw, &m) != nil {
		return nil, errors.New("message must be an object")
	}
	if m.Text == "" && m.Data == nil && m.Context == nil && m.Extensions == nil {
		return nil, errors.New("a message needs text, data, context or extensions")
	}
	t, _ := m.Author["type"].(string)
	if t != "human" {
		t = "agent" // an author.type Cymbal doesn't know is an agent (8.4)
	}
	m.Author = map[string]any{"type": t}
	if t == "human" {
		m.AsOfCursor = ""
	}
	m.ID, m.Role, m.AsOfRequest, m.Extensions = "", "", "", nil
	return &m, nil
}

func (b *BFF) startConversation(w http.ResponseWriter, r *http.Request) {
	c, ok := b.conversationCaller(w, r)
	if !ok {
		return
	}
	p, hash, ok := b.readPost(w, r, c)
	if !ok {
		return
	}
	var msg *convMessage
	if len(p.Message) > 0 {
		var err error
		if msg, err = parseMessage(p.Message); err != nil {
			convError(w, http.StatusBadRequest, "invalid_request", "error_description", err.Error())
			return
		}
	}
	conv := &conversation{ID: "cnv_" + randomToken()[:22], Agent: c.who.ClientID, User: c.who.Sub, Handoff: "none",
		Responder: "agent"}
	if c.token != nil {
		conv.Account = c.token.Sub
	}

	if p.ParentConversationID != "" {
		// Cymbal never asks to talk with the User (no user_requested events), so no event ID can name one.
		if p.UserRequestedEventID != "" || msg == nil {
			convError(w, http.StatusBadRequest, "invalid_request", "error_description", "there is no such user_requested event")
			return
		}
		unlock := b.lockConversation(p.ParentConversationID)
		defer unlock()
		parent, err := b.loadConversation(r.Context(), p.ParentConversationID)
		owned, needsSignIn := false, false
		if parent != nil {
			owned, needsSignIn = c.owns(parent)
		}
		switch {
		case err != nil:
			http.Error(w, "Try again in a minute.", http.StatusServiceUnavailable)
			return
		case needsSignIn:
			b.challenge(w, http.StatusUnauthorized, "invalid_token", "")
			return
		case parent == nil || !owned:
			convError(w, http.StatusNotFound, "conversation_not_found")
			return
		case parent.Closed:
			convError(w, http.StatusConflict, "conversation_closed")
			return
		case parent.Parent != "":
			convError(w, http.StatusBadRequest, "invalid_request", "error_description", "that is a Direct Conversation")
			return
		case parent.Direct != "":
			convError(w, http.StatusConflict, "direct_conversation_open", "conversation_id", parent.Direct)
			return
		}
		conv.Parent, conv.Account = parent.ID, parent.Account
		parent.Direct = conv.ID
		parent.addEvent(convEvent{Type: "direct_opened", Conv: conv.ID})
		if err := b.saveConversation(r.Context(), parent); err != nil {
			http.Error(w, "Try again in a minute.", http.StatusServiceUnavailable)
			return
		}
	} else if msg == nil {
		convError(w, http.StatusBadRequest, "invalid_request", "error_description", "a conversation starts with a message")
		return
	}

	conv.accept(msg, p.ID)
	if err := b.saveConversation(r.Context(), conv); err != nil {
		http.Error(w, "Try again in a minute.", http.StatusServiceUnavailable)
		return
	}
	b.remember(r.Context(), c, p.ID, r.URL.Path, hash, http.StatusCreated, conv.ID)
	log.Printf("agent: %s started a conversation%s", c.who.ClientID, map[bool]string{true: " (direct)"}[conv.Parent != ""])
	b.enqueue(conv.ID, convJob{kind: "message", requestID: p.ID, message: msg, token: c.raw})
	b.respondAfterPost(w, r, http.StatusCreated, conv.ID)
}

// accept records a message from the agent and counts it as work to do.
func (conv *conversation) accept(msg *convMessage, requestID string) {
	recorded := *msg
	recorded.ID, recorded.Role = requestID, "user"
	conv.addEvent(convEvent{Type: "message", Message: &recorded})
	for k, v := range msg.Context {
		if conv.Context == nil {
			conv.Context = map[string]any{}
		}
		if v == nil {
			delete(conv.Context, k)
		} else {
			conv.Context[k] = v
		}
	}
	conv.Pending++
}

func (conv *conversation) addEvent(e convEvent) {
	e.ID = "evt_" + strconv.Itoa(len(conv.Events)+1)
	e.CreatedAt = time.Now().UTC().Format(time.RFC3339)
	conv.Events = append(conv.Events, e)
}

func (conv *conversation) stateEvent() {
	closed := conv.Closed
	conv.addEvent(convEvent{Type: "state", Handoff: conv.Handoff, Responder: conv.Responder, Closed: &closed})
}

func (b *BFF) conversationPost(kind string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		c, ok := b.conversationCaller(w, r)
		if !ok {
			return
		}
		p, hash, ok := b.readPost(w, r, c)
		if !ok {
			return
		}
		var msg *convMessage
		if kind == "message" {
			var err error
			if msg, err = parseMessage(p.Message); err != nil {
				convError(w, http.StatusBadRequest, "invalid_request", "error_description", err.Error())
				return
			}
		}
		id := r.PathValue("id")
		unlock := b.lockConversation(id)
		conv, err := b.loadConversation(r.Context(), id)
		owned, needsSignIn := false, false
		if conv != nil {
			owned, needsSignIn = c.owns(conv)
		}
		fail := func(f func()) { unlock(); f() }
		switch {
		case err != nil:
			fail(func() { http.Error(w, "Try again in a minute.", http.StatusServiceUnavailable) })
			return
		case needsSignIn:
			fail(func() { b.challenge(w, http.StatusUnauthorized, "invalid_token", "") })
			return
		case conv == nil || !owned:
			fail(func() { convError(w, http.StatusNotFound, "conversation_not_found") })
			return
		case kind == "close":
			if !conv.Closed {
				b.closeConversation(r.Context(), conv)
			}
		case conv.Closed:
			fail(func() { convError(w, http.StatusConflict, "conversation_closed") })
			return
		case conv.Direct != "":
			fail(func() { convError(w, http.StatusConflict, "direct_conversation_open", "conversation_id", conv.Direct) })
			return
		case kind == "message":
			conv.accept(msg, p.ID)
		default:
			conv.Pending++
		}
		err = b.saveConversation(r.Context(), conv)
		unlock()
		if err != nil {
			http.Error(w, "Try again in a minute.", http.StatusServiceUnavailable)
			return
		}
		b.remember(r.Context(), c, p.ID, r.URL.Path, hash, http.StatusAccepted, conv.ID)
		if kind != "close" {
			b.enqueue(conv.ID, convJob{kind: kind, requestID: p.ID, message: msg, token: c.raw})
		}
		b.respondAfterPost(w, r, http.StatusAccepted, conv.ID)
	}
}

// closeConversation closes conv, and its open Direct Conversation, or tells its parent it closed. The caller holds
// conv's lock and saves it.
func (b *BFF) closeConversation(ctx context.Context, conv *conversation) {
	conv.Closed, conv.Handoff, conv.Pending = true, "none", 0
	conv.stateEvent()
	other := conv.Direct
	if conv.Parent != "" {
		other = conv.Parent
	}
	if other == "" {
		return
	}
	go func() { // the other conversation has its own lock; take it after this one is saved
		unlock := b.lockConversation(other)
		defer unlock()
		o, err := b.loadConversation(context.WithoutCancel(ctx), other)
		if err != nil || o == nil {
			return
		}
		if conv.Parent != "" && o.Direct == conv.ID {
			o.Direct = ""
			o.addEvent(convEvent{Type: "direct_closed", Conv: conv.ID})
		} else if conv.Parent == "" && !o.Closed {
			o.Closed, o.Handoff, o.Pending = true, "none", 0
			o.stateEvent()
		} else {
			return
		}
		b.saveConversation(context.WithoutCancel(ctx), o)
	}()
	conv.Direct = ""
}

// respondAfterPost answers an accepted POST with the conversation's ID, or, with ?wait=, as a read of its events
// would (8.3). The wait is for what came after the request: its own message doesn't end it.
func (b *BFF) respondAfterPost(w http.ResponseWriter, r *http.Request, status int, id string) {
	if r.URL.Query().Get("wait") == "" {
		writeJSON(w, status, map[string]string{"conversation_id": id})
		return
	}
	b.readEvents(w, r, status, id, true)
}

func (b *BFF) conversationEvents(w http.ResponseWriter, r *http.Request) {
	c, ok := b.conversationCaller(w, r)
	if !ok {
		return
	}
	id := r.PathValue("id")
	conv, err := b.loadConversation(r.Context(), id)
	if err != nil {
		http.Error(w, "Try again in a minute.", http.StatusServiceUnavailable)
		return
	}
	owned, needsSignIn := false, false
	if conv != nil {
		unlock := b.lockConversation(id)
		if conv, err = b.loadConversation(r.Context(), id); err == nil && conv != nil {
			if owned, needsSignIn = c.owns(conv); owned {
				err = b.saveConversation(r.Context(), conv) // it may have just been bound to the account
			}
		}
		unlock()
	}
	switch {
	case err != nil:
		http.Error(w, "Try again in a minute.", http.StatusServiceUnavailable)
	case needsSignIn:
		b.challenge(w, http.StatusUnauthorized, "invalid_token", "")
	case conv == nil || !owned:
		convError(w, http.StatusNotFound, "conversation_not_found")
	default:
		b.readEvents(w, r, http.StatusOK, id, false)
	}
}

// readEvents answers with the events after the cursor, waiting up to ?wait= seconds for one, or for the concierge
// to finish replying (8.5). After a POST, only events that came after it end the wait.
func (b *BFF) readEvents(w http.ResponseWriter, r *http.Request, status int, id string, afterPost bool) {
	q := r.URL.Query()
	cursor := q.Get("cursor")
	if last := r.Header.Get("Last-Event-ID"); last != "" {
		cursor = last
	}
	var wait time.Duration
	if v := q.Get("wait"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 0 {
			convError(w, http.StatusBadRequest, "invalid_request", "error_description", "wait is a whole number of seconds")
			return
		}
		wait = min(time.Duration(n)*time.Second, maxWait)
	}
	deadline := time.Now().Add(wait)
	wasWorking, seen := false, -1
	for first := true; ; first = false {
		conv, err := b.loadConversation(r.Context(), id)
		if err != nil || conv == nil {
			http.Error(w, "Try again in a minute.", http.StatusServiceUnavailable)
			return
		}
		start := 0
		if cursor != "" {
			i := slices.IndexFunc(conv.Events, func(e convEvent) bool { return e.ID == cursor })
			if i < 0 {
				convError(w, http.StatusBadRequest, "invalid_cursor")
				return
			}
			start = i + 1
		}
		events := conv.Events[start:]
		working := conv.Pending > 0
		if first {
			wasWorking = working
			if seen = start; afterPost {
				seen = len(conv.Events)
			}
		}
		if len(conv.Events) > seen || (wasWorking && !working) || !time.Now().Before(deadline) {
			hasMore := len(events) > maxEventsPerRead
			if hasMore {
				events = events[:maxEventsPerRead]
			}
			next := cursor
			if len(events) > 0 {
				next = events[len(events)-1].ID
			}
			// A read that returns an authorization event also carries the matching challenge (8.11), as an
			// account action's response would: the event and the header are one need, and the status stays 200.
			for _, e := range events {
				if e.Type == "authorization" {
					w.Header().Set("WWW-Authenticate", b.challengeValue(e.Error, e.Scope))
				}
			}
			writeJSON(w, status, map[string]any{"conversation_id": id, "events": events, "cursor": next,
				"has_more": hasMore, "working": working, "handoff": conv.Handoff, "responder": conv.Responder,
				"closed": conv.Closed})
			return
		}
		select {
		case <-r.Context().Done():
			return
		case <-time.After(200 * time.Millisecond):
		}
	}
}

// --- storage and order ----------------------------------------------------------------------------------------------

func (b *BFF) lockConversation(id string) func() {
	m, _ := b.convs.locks.LoadOrStore(id, &sync.Mutex{})
	m.(*sync.Mutex).Lock()
	return m.(*sync.Mutex).Unlock
}

func (b *BFF) loadConversation(ctx context.Context, id string) (*conversation, error) {
	if !poppyID.MatchString(id) {
		return nil, nil
	}
	var conv conversation
	found, err := b.agents.store.get(ctx, conversationKey(id), &conv)
	if err != nil || !found {
		return nil, err
	}
	return &conv, nil
}

func (b *BFF) saveConversation(ctx context.Context, conv *conversation) error {
	return b.agents.store.set(ctx, conversationKey(conv.ID), conv, conversationTTL)
}

// enqueue hands work to the conversation's worker, which acts on it in the order it was accepted (8.3).
func (b *BFF) enqueue(id string, job convJob) {
	b.convs.mu.Lock()
	defer b.convs.mu.Unlock()
	if b.convs.queues == nil {
		b.convs.queues = map[string]chan convJob{}
	}
	q, ok := b.convs.queues[id]
	if !ok {
		q = make(chan convJob, 256)
		b.convs.queues[id] = q
		go b.work(id, q)
	}
	select {
	case q <- job:
	default:
		log.Printf("agent: conversation queue full, a request is dropped")
		b.update(id, func(conv *conversation) { conv.Pending = max(conv.Pending-1, 0) })
	}
}

func (b *BFF) work(id string, q chan convJob) {
	for {
		select {
		case job := <-q:
			b.act(id, job)
		case <-time.After(time.Minute):
			b.convs.mu.Lock()
			if len(q) == 0 {
				delete(b.convs.queues, id)
				b.convs.mu.Unlock()
				return
			}
			b.convs.mu.Unlock()
		}
	}
}

// update changes a stored conversation under its lock. It returns false if the conversation is gone.
func (b *BFF) update(id string, change func(*conversation)) bool {
	unlock := b.lockConversation(id)
	defer unlock()
	conv, err := b.loadConversation(context.Background(), id)
	if err != nil || conv == nil {
		return false
	}
	change(conv)
	if err := b.saveConversation(context.Background(), conv); err != nil {
		log.Printf("agent: conversation not saved: %v", err)
		return false
	}
	return true
}

func (b *BFF) act(id string, job convJob) {
	conv, err := b.loadConversation(context.Background(), id)
	if err != nil || conv == nil {
		return
	}
	done := func(change func(*conversation)) {
		b.update(id, func(c *conversation) {
			if c.Closed { // a close drops what's left (8.12)
				return
			}
			if change != nil {
				change(c)
			}
			c.Pending = max(c.Pending-1, 0)
		})
	}
	if conv.Closed {
		return
	}
	switch job.kind {
	case "handoff":
		done(func(c *conversation) {
			if c.Responder == "human" {
				return
			}
			c.Handoff = "pending"
			c.stateEvent()
			c.addEvent(convEvent{Type: "message", Message: &convMessage{ID: "msg_" + randomToken()[:16], Role: "company",
				AsOfRequest: job.requestID, Author: conciergeAuthor(),
				Text: "No one at Cymbal can join this conversation right now. The concierge can keep helping, or the " +
					"client can call Cymbal during business hours."}})
			c.Handoff = "none"
			c.stateEvent()
		})
	case "cancel":
		done(nil) // a handoff is never left pending, so there is nothing to withdraw
	case "message":
		if job.message.Text == "" && job.message.Data == nil {
			done(nil) // only context: kept, and sent along with the next message
			return
		}
		contextID := id
		if conv.Parent != "" {
			contextID = conv.Parent // the concierge keeps the earlier history (8.10)
		}
		meta := map[string]any{"author": job.message.Author["type"], "poppy_client": conv.Agent}
		if job.message.Data != nil {
			meta["data"] = job.message.Data
		}
		if len(conv.Context) > 0 {
			meta["context"] = conv.Context
		}
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
		reply, err := b.agents.concierge.send(ctx, contextID, job.requestID, job.message.Text, meta, job.token)
		cancel()
		if err != nil {
			log.Printf("agent: concierge: %v", err)
			reply = &conciergeReply{Text: "Cymbal can't answer right now. Try again in a minute."}
		}
		done(func(c *conversation) {
			c.addEvent(convEvent{Type: "message", Message: &convMessage{ID: "msg_" + randomToken()[:16], Role: "company",
				AsOfRequest: job.requestID, Author: conciergeAuthor(), Text: reply.Text}})
			if scope := offeredScopes(reply.Scope); scope != "" {
				c.addEvent(convEvent{Type: "authorization", Error: "insufficient_scope", Scope: scope})
			}
		})
		log.Printf("agent: %s: concierge replied%s", conv.Agent, map[bool]string{true: ", asks for " + reply.Scope}[reply.Scope != ""])
	}
}

// offeredScopes keeps the scopes in a concierge reply that Cymbal offers personal agents, in the order the concierge
// gave them. A personal agent can't sign in for any other, so asking for one would leave it stuck.
func offeredScopes(scope string) string {
	var keep []string
	for _, want := range strings.Fields(scope) {
		for _, s := range agentScopes {
			if s.name == want {
				keep = append(keep, want)
				break
			}
		}
	}
	return strings.Join(keep, " ")
}

func conciergeAuthor() map[string]any {
	return map[string]any{"type": "agent", "id": "concierge", "name": "Cymbal concierge"}
}
