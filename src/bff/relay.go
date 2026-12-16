package main

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"log"
	"net/http"
	"net/url"
	"strings"
)

// The Ping SDK in the browser is configured with these paths on the BFF's own origin, spelled the way it derives
// them from a discovery document. It never talks to AIC itself.
const (
	relayOAuthPath = "/am/oauth2/realms/root/realms/alpha"
	relayJSONPath  = "/am/json/realms/root/realms/alpha"
	maxStep        = 1 << 20
)

type journeyKind int

const (
	signsIn   journeyKind = iota
	forClient             // changes the profile of a signed-in client: acts on the AIC session, which the BFF adds
	forAgent              // signs the client in for a personal agent's request, and not to the site
)

// journeys are the only ones the relay runs: the tenant has others, and some ask for less.
var journeys = map[string]journeyKind{"Cymbal-SignIn": signsIn, "Cymbal-Register": signsIn, "Cymbal-Contact": forClient,
	"Cymbal-Password": forClient, "Cymbal-PushSetup": forClient, agentSignIn: forAgent}

func (b *BFF) discovery(w http.ResponseWriter, _ *http.Request) {
	base := b.cfg.publicURL.String() + relayOAuthPath
	writeJSON(w, http.StatusOK, map[string]string{"issuer": base, "authorization_endpoint": base + "/authorize",
		"token_endpoint": base + "/access_token", "userinfo_endpoint": base + "/userinfo"})
}

// authenticate relays one step. The reply goes back as AIC sent it, except on success: then the BFF signs the
// client in and keeps the AIC session token to itself.
func (b *BFF) authenticate(w http.ResponseWriter, r *http.Request) {
	if !b.sameOrigin(r) || !strings.HasPrefix(r.Header.Get("Content-Type"), "application/json") {
		refuse(w, http.StatusForbidden, "This request isn't allowed.")
		return
	}
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxStep))
	if err != nil {
		refuse(w, http.StatusRequestEntityTooLarge, "That was too much to send.")
		return
	}
	q := url.Values{}
	var step struct {
		AuthID string `json:"authId"`
	}
	if len(strings.TrimSpace(string(body))) > 0 && json.Unmarshal(body, &step) != nil {
		refuse(w, http.StatusBadRequest, "This step can't be read.")
		return
	}
	name := r.URL.Query().Get("authIndexValue")
	if step.AuthID != "" {
		name = journeyOf(step.AuthID)
	} else {
		body = nil
		q.Set("authIndexType", "service")
		q.Set("authIndexValue", name)
	}
	kind, known := journeys[name]
	if !known {
		refuse(w, http.StatusForbidden, "This journey isn't available here.")
		return
	}
	connectID, connect := "", (*connectRequest)(nil)
	if kind == forAgent {
		if connectID, connect = b.connecting(r); connect == nil {
			refuse(w, http.StatusForbidden, "This request has expired. Go back to your assistant and start again.")
			return
		}
	}
	s, session := b.session(r), ""
	if kind == forAgent {
		// This browser signed in for the same agent before: the journey runs on that AIC session and only asks the
		// phone (a step up), not the password again.
		if session = b.agentBrowserSession(r, connect.Agent); session != "" && body == nil {
			q.Set("ForceAuth", "true")
		}
	}
	if kind == forClient {
		if !s.signedIn() {
			refuse(w, http.StatusForbidden, "Your session has ended. Sign in again to continue.")
			return
		}
		session = s.AICSession
		if body == nil {
			q.Set("ForceAuth", "true") // run it even though there is a session
		}
	}

	code, out, err := b.aic.authenticate(r.Context(), q, body, session)
	if err == nil && kind == forAgent && session != "" && body == nil && code == http.StatusUnauthorized {
		// That session has ended: start over with the password.
		q.Del("ForceAuth")
		session = ""
		code, out, err = b.aic.authenticate(r.Context(), q, body, "")
	}
	if err != nil {
		log.Printf("journey %s: %v", name, err)
		refuse(w, http.StatusBadGateway, "We can't reach sign-in right now. Try again in a minute.")
		return
	}
	var done struct {
		TokenID    string `json:"tokenId"`
		SuccessURL string `json:"successUrl"`
	}
	if json.Unmarshal(out, &done) != nil {
		log.Printf("journey %s: unreadable reply, HTTP %d", name, code)
		refuse(w, http.StatusBadGateway, "We can't reach sign-in right now. Try again in a minute.")
		return
	}
	if kind == forClient {
		b.profileStep(w, r, s, name, code, out, body == nil, done.SuccessURL != "" || done.TokenID != "")
		return
	}
	if done.TokenID == "" {
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Cache-Control", "no-store")
		w.WriteHeader(code)
		w.Write(out)
		return
	}
	// From here on the browser may go away; the sign-in is finished or undone either way.
	ctx := context.WithoutCancel(r.Context())
	old := s
	if kind == forAgent {
		err = b.connectSignedIn(ctx, connectID, connect, done.TokenID)
	} else if s, err = b.aic.signIn(ctx, done.TokenID); err == nil {
		if _, err = b.save(w.Header(), s); err == nil && old != nil {
			b.sessions.Delete(old.ID) // an id seen before sign-in is worth nothing afterwards
		}
	}
	if err != nil {
		log.Printf("journey %s: sign-in: %v", name, err)
		if err := b.aic.signOut(ctx, done.TokenID); err != nil {
			log.Print(err)
		}
		w.Header().Del("Set-Cookie")
		refuse(w, http.StatusBadGateway, "We couldn't finish signing you in. Try again in a minute.")
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"tokenId": "kept-by-the-bff", "successUrl": "/", "realm": "/alpha"})
}

// profileStep answers a step of a journey that changes the profile. These journeys start no session of their own.
func (b *BFF) profileStep(w http.ResponseWriter, r *http.Request, s *Session, name string, code int, out []byte, first, done bool) {
	if !done {
		if first && code == http.StatusUnauthorized { // the AIC session is gone, so ours is worth nothing
			b.end(w.Header(), s)
			refuse(w, http.StatusForbidden, "Your session has ended. Sign in again to continue.")
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Cache-Control", "no-store")
		w.WriteHeader(code)
		w.Write(out)
		return
	}
	log.Printf("profile change saved: %s client=%.8s agent=%q", name, s.Sub, r.UserAgent()) // never what changed
	// The change is saved. Read the name and email again, so the pages show the new ones.
	fresh, err := b.aic.signIn(context.WithoutCancel(r.Context()), s.AICSession)
	if err != nil {
		log.Printf("journey %s: the change is saved, but the session still has the old details: %v", name, err)
	} else if fresh.Sub != s.Sub {
		log.Printf("journey %s: the AIC session names someone else", name)
		b.end(w.Header(), s)
	} else {
		s.Name, s.GivenName, s.Email = fresh.Name, fresh.GivenName, fresh.Email
		if _, err := b.save(w.Header(), s); err != nil {
			log.Printf("session store: %v", err)
		}
	}
	writeJSON(w, http.StatusOK, map[string]string{"tokenId": "kept-by-the-bff", "successUrl": "/", "realm": "/alpha"})
}

// journeyOf reads which journey a step belongs to. It doesn't check the signature: AIC does, and refuses a step
// that was changed.
func journeyOf(authID string) string {
	parts := strings.Split(authID, ".")
	if len(parts) != 3 {
		return ""
	}
	raw, err := base64.RawURLEncoding.DecodeString(strings.TrimRight(parts[1], "="))
	var c struct {
		Type  string `json:"authIndexType"`
		Value string `json:"authIndexValue"`
	}
	if err != nil || json.Unmarshal(raw, &c) != nil || c.Type != "service" {
		return ""
	}
	return c.Value
}

func (b *BFF) logout(w http.ResponseWriter, r *http.Request) {
	if !b.sameOrigin(r) {
		http.Error(w, "This request isn't allowed.", http.StatusForbidden)
		return
	}
	s := b.session(r)
	b.end(w.Header(), s)
	// The next person at this browser starts with an empty proposal.
	http.SetCookie(w, &http.Cookie{Name: "invest_session-id", Path: "/", MaxAge: -1})
	if s.signedIn() {
		if err := b.aic.signOut(r.Context(), s.AICSession); err != nil {
			log.Print(err)
		}
	}
	http.Redirect(w, r, "/", http.StatusSeeOther)
}

// sameOrigin refuses requests that another site made the browser send.
func (b *BFF) sameOrigin(r *http.Request) bool {
	u, err := url.Parse(r.Header.Get("Origin"))
	return err == nil && u.Scheme == b.cfg.publicURL.Scheme && u.Host == b.cfg.publicURL.Host
}

// refuse answers in the form AIC uses for a failed journey, which the SDK understands.
func refuse(w http.ResponseWriter, code int, message string) {
	writeJSON(w, code, map[string]any{"code": code, "reason": http.StatusText(code), "message": message})
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(code)
	json.NewEncoder(w).Encode(v)
}
