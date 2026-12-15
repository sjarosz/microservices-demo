# Poppy Sessions: the signed header on every agent request

Every request a personal agent such as Muse sends to Cymbal's conversations carries a signed `Poppy-Session` header. The
header names the agent, the user and the conversation, and it binds the access token to the agent that holds it.
A stolen access token is useless on its own: whoever uses it also needs the agent's keys.

This is part of the Personal Agent Protocol (Poppy) 1.0, not something Cymbal added. Muse and our test agent both do
it, and Cymbal's BFF refuses an access token that arrives without a valid header. Section numbers below refer to the
Poppy 1.0 specification.

See [poppy.md](poppy.md) for the sign-in that gets the agent its access token.

## What a request looks like

```
POST /poppy/conversations/<id>/messages
Authorization: Bearer <access token issued by AIC>
Poppy-Version: 1.0
Poppy-Session: <session JWT, with the delegation inside its header>
```

The header holds two JWTs, each signed by a different key:

```
agent's published key (in agent.json's jwks_uri)
   │ signs
   ▼
delegation  "this agent vouches for session key K until exp"
   │ carried inside
   ▼
session JWT "this exact request, for this site, for this user, with this token", signed by K
```

## The delegation (5.2, Delegated keys)

Signed with one of the keys the agent publishes in `agent.json`, the same keys it uses to sign its client
assertions at AIC's token endpoint.

```json
{ "alg": "ES256", "typ": "poppy-delegation+jwt", "kid": "<a key in the agent's jwks_uri>" }
{
  "iss": "https://muse.ai/poppy/agent.json",
  "cnf": { "jwk": { "kty": "EC", "crv": "P-256", "x": "…", "y": "…" } },
  "iat": 1797320552,
  "exp": 1797324152,
  "jti": "WJyQvpogwPnIZ_4y2Wv0pQ"
}
```

| Claim | Meaning |
|---|---|
| `iss` | The agent's `client_id` |
| `cnf.jwk` | The public part of a short-lived session key (RFC 7800) |
| `iat`, `exp` | Lifetime, chosen by the agent, at most 24 hours. Our test agent uses one hour. |
| `jti` | A unique ID for the delegation |

**Why have it:** the agent's published keys never sign individual requests. A delegation names no user and no
site, so it says nothing about which sites a user works with. The agent uses each session key for one user at one
site only. A leaked session key is good only until `exp`, and only for that user at that site.

## The session JWT (5.2, The Session header)

Signed with the session key, new for every request:

```json
{ "alg": "ES256", "typ": "poppy-session+jwt", "kid": "<thumbprint of the session key>", "poppy_dlg": "<the delegation>" }
{
  "iss": "https://muse.ai/poppy/agent.json",
  "aud": "https://<site>",
  "sid": "9LTzBH1z8qWOwo16tQN_TA",
  "sub": "usr_zfw6VMbbPUbqgVRUY5mEtg",
  "htm": "POST",
  "htu": "https://<site>/poppy/conversations/<id>/messages",
  "iat": 1797320552,
  "jti": "Eel5FWHW5cxcdhVht2R7nA",
  "ath": "Z1P3Ll-e0JrOBqzfbrTX…"
}
```

| Claim | Meaning | What it prevents |
|---|---|---|
| `iss` | Which agent | Another agent claiming the request |
| `aud` | The site the request is for: Cymbal's issuer, character for character | Reusing a header made for another site |
| `htm`, `htu` | Method and URL, as in a DPoP proof (RFC 9449) | Reusing the header on another endpoint |
| `iat` | When it was signed | Reusing an old header |
| `jti` | A unique ID | Lets a site reject replays if it wants to (optional) |
| `ath` | Base64url SHA-256 of the access token, as in DPoP | Using the token with a header not made for it |
| `sid` | The agent's conversation (Session) ID | Mixing up conversations |
| `sub` | The user's ID for this site, chosen by the agent and different at every site | Sites matching one user across sites. It isn't AIC's user ID. |

Without an access token, `ath` is left out and the request counts as signed out.

## How Cymbal checks it

In `src/bff/poppyjwt.go` and `src/bff/conversations.go`, following section 5.3:

1. **Known agent.** `iss` must be in `POPPY_AGENTS`. Cymbal fetches only those agents' `agent.json` and keys,
   with SSRF checks and no redirects, and caches them for 10 minutes.
2. **Delegation.** Its signature verifies with the published key named by its `kid`. Its `typ` is right, its
   `iss` equals the session JWT's `iss`, it hasn't expired, and it lasts at most 24 hours.
3. **Session JWT.** Its signature verifies with the key in `cnf.jwk`, and its `kid` is that key's thumbprint
   (RFC 7638). A session JWT signed directly with a published key is refused.
4. **Claims.** `aud` is Cymbal's issuer. `htm` and `htu` match the request. `iat` is within one minute of
   Cymbal's clock. `sid` has the allowed characters, and `jti` is present.
5. **Token binding.** With an access token, `ath` must equal the token's hash. Without one, `ath` must be absent.
6. **The access token itself.** AIC's signature, issuer, audience (`<site>`, set by the AIC token script),
   `tokenName`, scope and expiry. Its `client_id` must equal the session JWT's `iss`.
7. **The link.** A live record in Redis for this agent and user, made when the client allowed access, which holds
   their AIC session.

Any failure in steps 2 to 5 answers HTTP 400 with `{"error": "invalid_session"}`. Poppy uses 400 rather than 401,
so OAuth libraries don't throw away a valid token. Token problems answer 401 `invalid_token`, with the `WWW-Authenticate`
challenge OAuth specifies. A missing scope isn't an error: the conversation carries an authorization event, and
the read carries the same challenge.

**Replays:** Cymbal doesn't keep a list of `jti` values it has seen. Section 5.3 makes that optional. A replayed
header is still limited to the same method and URL, within a minute of signing, and with the same token.

## What a thief can and can't do

| What is stolen | Result at Cymbal |
|---|---|
| The access token alone, for example from a log or a proxy | Refused: no session JWT can be made with a matching `ath` |
| One complete request: token and header | Works only as the same request to the same URL, within about a minute |
| A session key and its delegation | Signed-out requests as that user, until the delegation expires. No account access without a token. |
| A key the agent publishes in `jwks_uri` | Serious: it can sign delegations and client assertions for every user. The agent removes it from `jwks_uri`, and sites drop it when their caches refresh. |

## How it relates to DPoP

The session JWT borrows DPoP's `htm`, `htu` and `ath` (RFC 9449), but it isn't DPoP. It also names the agent, the
user and the conversation, and it covers signed-out requests, which have no token to bind. If a site also
issues DPoP-bound tokens, the agent sends both, each signed with its own key.

## Seeing one

With the test agent's identity, `src/bff/e2e/agent.mjs` sends real headers. The live run on 15 December 2026 sent
one with a wrong `ath` and got 400 ("ath doesn't match the access token"), then a correct one and got the profile.
Muse's `get_profile` call the same morning was accepted, so Muse sent a valid header too.
