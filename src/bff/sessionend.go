package main

import (
	"context"
	"log"
	"net/http"
	"regexp"
	"strings"
	"time"
)

// When a client's sign-in for a personal agent ends in AIC, their agent's access ends with it.
//
// Cymbal-AgentSignInPassword registers the AIC webhook cymbal-agent-session-ended on every session it starts. AIC
// calls it when that session ends: sign-out, idle or maximum time, or removal by an admin (and on an upgrade, which
// isn't an end). The BFF then removes the agent's link, so the agent's next call is refused and it has to bring the
// client back to sign in. Its tokens are made for Cymbal and work nowhere else, so that is where access ends.
//
// The agent is linked to the session it last connected on. An older session ending, say after a step up or after
// connecting again, leaves the current connection alone.
//
// With the AIC service account configured, the BFF also asks AIC to revoke the agent's grant. AIC can't do that yet
// for an agent whose client ID is a URL, as personal agents' are: it refuses the encoded slashes in the request's
// path (docs/aic-cimd-grant-revocation.md). So the refusal is logged, and the link is what ends access.
//
// The webhook carries no signature: only AIC knows the secret header it sends. It isn't retried either: a call the
// BFF misses leaves the link to expire with linkTTL.

const (
	sessionEndedPath   = "/bff/agent-session-ended"
	sessionEndedHeader = "X-Cymbal-Webhook"
)

var aicUserID = regexp.MustCompile(`^[A-Za-z0-9._@-]{1,128}$`)

// webhookUser reads the client from the webhook's user field: their ID, or a universal ID (id=<ID>,ou=user,...).
func webhookUser(v string) string {
	if rest, ok := strings.CutPrefix(v, "id="); ok {
		v, _, _ = strings.Cut(rest, ",")
	}
	if !aicUserID.MatchString(v) {
		return ""
	}
	return v
}

func (b *BFF) agentSessionEnded(w http.ResponseWriter, r *http.Request) {
	if b.cfg.webhookSecret == "" || !constantTimeEqual(r.Header.Get(sessionEndedHeader), b.cfg.webhookSecret) {
		http.Error(w, "", http.StatusUnauthorized)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 4096)
	if err := r.ParseForm(); err != nil {
		http.Error(w, "", http.StatusBadRequest)
		return
	}
	event, user := r.PostForm.Get("event"), webhookUser(r.PostForm.Get("user"))
	if user == "" {
		log.Printf("agent: session ended (%q), but the webhook names no client", event)
		http.Error(w, "", http.StatusBadRequest)
		return
	}
	w.WriteHeader(http.StatusOK) // AIC doesn't wait for, or retry, what follows
	if event == "UPGRADE" {      // a step up replaced the session; the new one has its own webhook
		log.Printf("agent: a sign-in for client=%.8s was upgraded", user)
		return
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), time.Minute)
	go func() {
		defer cancel()
		b.endAgentAccess(ctx, event, user)
	}()
}

// endAgentAccess ends each agent's access for the client, unless the agent is connected on a session that's still
// live.
func (b *BFF) endAgentAccess(ctx context.Context, event, user string) {
	for _, agent := range b.cfg.agents {
		key := linkKey(agent, user)
		var link agentLink
		found, err := b.agents.store.get(ctx, key, &link)
		if err != nil {
			log.Printf("agent store: %v", err)
			continue
		}
		if !found {
			continue // not connected
		}
		if b.aic.sessionLive(ctx, link.AICSession) {
			log.Printf("agent: %s stays connected for client=%.8s: its sign-in is still live (%s ended an older one)",
				agent, user, event)
			continue
		}
		var now agentLink
		if took, err := b.agents.store.take(ctx, key, &now); err != nil {
			log.Printf("agent store: %v", err)
			continue
		} else if took && now.AICSession != link.AICSession { // a new sign-in linked the agent meanwhile
			b.agents.store.set(ctx, key, now, linkTTL)
			continue
		}
		log.Printf("agent: %s access ended for client=%.8s (%s)", agent, user, event)
		if b.aic.admin == nil {
			continue
		}
		switch status, err := b.aic.revokeAgent(ctx, user, agent); {
		case err != nil:
			log.Printf("agent: %s: AIC wasn't asked to revoke its grant: %v", agent, err)
		case status == http.StatusOK || status == http.StatusNotFound:
			log.Printf("agent: %s: AIC revoked its grant (HTTP %d)", agent, status)
		default:
			log.Printf("agent: %s: AIC didn't revoke its grant (HTTP %d); its tokens are refused here all the same", agent, status)
		}
	}
}
