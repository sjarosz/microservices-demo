package main

import (
	"net/http"
	"strings"
	"testing"
	"time"
)

func (s *site) sessionEnded(secret, body string) int {
	res, _ := s.do("POST", sessionEndedPath, body, "", func(r *http.Request) {
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		if secret != "" {
			r.Header.Set(sessionEndedHeader, secret)
		}
	})
	return res.StatusCode
}

// revokedSoon waits for the background revoke the webhook starts.
func (s *site) revokedSoon(want int) ([]string, string) {
	read := func() ([]string, string) {
		s.revokeMu.Lock()
		defer s.revokeMu.Unlock()
		return append([]string(nil), s.revoked...), s.adminAuth
	}
	for range 50 {
		if got, _ := read(); len(got) >= want {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	time.Sleep(50 * time.Millisecond) // and nothing more after it
	return read()
}

func TestOnlyAICCanSayASessionEnded(t *testing.T) {
	s := newSite(t)
	for name, secret := range map[string]string{"no secret": "", "the wrong secret": "guess"} {
		if code := s.sessionEnded(secret, "event=LOGOUT&user=user-1"); code != http.StatusUnauthorized {
			t.Errorf("%s: HTTP %d", name, code)
		}
	}
	for _, user := range []string{"", "a/b", "../users", strings.Repeat("x", 200)} {
		if code := s.sessionEnded("hook-secret", "event=LOGOUT&user="+user); code != http.StatusBadRequest {
			t.Errorf("user %q: HTTP %d", user, code)
		}
	}
	if got, _ := s.revokedSoon(1); len(got) != 0 {
		t.Errorf("revoked %v", got)
	}
}

func TestAnEndedSignInEndsTheAgentsAccess(t *testing.T) {
	s := newSite(t)
	a := newFakeAgent(s)
	cookie := s.connect()
	s.do("POST", "/connect", "decision=allow", cookie, form)
	tok := a.token(nil)
	if status, _, _ := a.talk("POST", conversationsPath+"?wait=5", msg("m1", "What phone do you have for me?"), tok); status != 201 {
		t.Fatalf("connected: HTTP %d", status)
	}

	if code := s.sessionEnded("hook-secret", "event=UPGRADE&user=user-1"); code != 200 {
		t.Fatalf("upgrade: HTTP %d", code)
	}
	s.dead[ssoToken] = true // AIC ended the session the agent is connected on
	if code := s.sessionEnded("hook-secret", "event=IDLE_TIMEOUT&user=id%3Duser-1%2Cou%3Duser%2Co%3Dalpha"); code != 200 {
		t.Fatalf("timeout: HTTP %d", code)
	}
	got, auth := s.revokedSoon(1)
	if len(got) != 1 || got[0] != "user-1 "+testAgent || auth != "Bearer admin-token" {
		t.Fatalf("revoked %v with %q, want only the agent's grant for user-1, as the service account", got, auth)
	}
	var link agentLink
	if found, _ := s.b.agents.store.get(t.Context(), linkKey(testAgent, "user-1"), &link); found {
		t.Errorf("the agent is still linked: %+v", link)
	}
	if status, _, h := a.talk("POST", conversationsPath+"?wait=5", msg("m2", "And my email?"), tok); status != 401 ||
		!strings.Contains(h.Get("WWW-Authenticate"), "invalid_token") {
		t.Errorf("after the sign-in ended: HTTP %d, want the agent sent back to sign-in", status)
	}
}

func TestAnAgentThatIsntConnectedIsLeftAlone(t *testing.T) {
	s := newSite(t)
	if code := s.sessionEnded("hook-secret", "event=LOGOUT&user=user-1"); code != 200 {
		t.Fatalf("HTTP %d", code)
	}
	if got, _ := s.revokedSoon(1); len(got) != 0 {
		t.Errorf("revoked %v for an agent that wasn't connected", got)
	}
}

func TestAnOlderSessionEndingLeavesTheCurrentConnection(t *testing.T) {
	s := newSite(t)
	newFakeAgent(s)
	cookie := s.connect()
	s.do("POST", "/connect", "decision=allow", cookie, form) // connected on a live session
	if code := s.sessionEnded("hook-secret", "event=LOGOUT&user=user-1"); code != 200 {
		t.Fatalf("HTTP %d", code)
	}
	if got, _ := s.revokedSoon(1); len(got) != 0 {
		t.Errorf("revoked %v while the agent's own sign-in is live", got)
	}
}
