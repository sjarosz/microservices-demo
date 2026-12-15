package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"strings"
	"time"
)

// The concierge, Cymbal's Company Agent, is an A2A agent (https://a2a-protocol.org, version 1.0, JSON-RPC binding).
// The BFF sends it each message of a Poppy conversation, with the conversation's ID as the A2A context, and the
// client's access token, if the agent sent one. The concierge does the rest: see src/agentfleet.
//
// When the concierge sits behind the Privilege gateway, every call needs a token. Without a client's, the BFF sends
// its own: a Kubernetes service-account token for the gateway (WORKLOAD_TOKEN_FILE). It names the BFF, not a client,
// so the concierge treats the conversation as signed out.

type concierge struct {
	url       string
	tokenFile string // the BFF's own token, re-read on every call because the kubelet renews it; empty sends none
	http      *http.Client
}

func newConcierge(url, tokenFile string) *concierge {
	if url == "" {
		return nil
	}
	return &concierge{url: url, tokenFile: tokenFile, http: &http.Client{Timeout: 5 * time.Minute}}
}

// ownToken is the BFF's workload token, or "" without one.
func (c *concierge) ownToken() string {
	if c.tokenFile == "" {
		return ""
	}
	b, err := os.ReadFile(c.tokenFile)
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(b))
}

// conciergeReply is the concierge's answer to one message. Scope names what the client has to approve first, when
// the concierge couldn't do everything without it.
type conciergeReply struct {
	Text  string
	Scope string
}

type a2aPart struct {
	Text string `json:"text,omitempty"`
}

type a2aMessage struct {
	MessageID string         `json:"messageId"`
	ContextID string         `json:"contextId,omitempty"`
	Role      string         `json:"role"`
	Parts     []a2aPart      `json:"parts"`
	Metadata  map[string]any `json:"metadata,omitempty"`
}

func (c *concierge) send(ctx context.Context, contextID, messageID, text string, meta map[string]any, token string) (*conciergeReply, error) {
	body, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": messageID, "method": "SendMessage",
		"params": map[string]any{"message": a2aMessage{MessageID: messageID, ContextID: contextID, Role: "ROLE_USER",
			Parts: []a2aPart{{Text: text}}, Metadata: meta}}})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.url, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("A2A-Version", "1.0")
	if token == "" {
		token = c.ownToken()
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	res, err := c.http.Do(req)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	var out struct {
		Result struct {
			Task *struct {
				Status struct {
					State   string      `json:"state"`
					Message *a2aMessage `json:"message"`
				} `json:"status"`
			} `json:"task"`
			Message *a2aMessage `json:"message"`
		} `json:"result"`
		Error *struct {
			Code    int    `json:"code"`
			Message string `json:"message"`
		} `json:"error"`
	}
	if err := json.NewDecoder(res.Body).Decode(&out); err != nil {
		return nil, fmt.Errorf("concierge: HTTP %d: %w", res.StatusCode, err)
	}
	if out.Error != nil {
		return nil, fmt.Errorf("concierge: %d %s", out.Error.Code, out.Error.Message)
	}
	msg, state := out.Result.Message, "TASK_STATE_COMPLETED"
	if t := out.Result.Task; t != nil {
		msg, state = t.Status.Message, t.Status.State
	}
	if msg == nil {
		return nil, errors.New("concierge: no answer")
	}
	reply := &conciergeReply{}
	var texts []string
	for _, p := range msg.Parts {
		if p.Text != "" {
			texts = append(texts, p.Text)
		}
	}
	reply.Text = strings.Join(texts, "\n")
	switch state {
	case "TASK_STATE_COMPLETED", "TASK_STATE_INPUT_REQUIRED":
	case "TASK_STATE_AUTH_REQUIRED":
		reply.Scope, _ = msg.Metadata["scope"].(string)
	default:
		return nil, fmt.Errorf("concierge: task %s", state)
	}
	return reply, nil
}
