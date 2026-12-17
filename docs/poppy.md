# Personal agents (Poppy)

Branch `cymbal-poppy`. A client can ask their personal agent, such as Muse, to read their Cymbal profile, change
their email or phone, look at Cymbal's funds, or build a proposal and place an order. The agent talks with Cymbal's
concierge. When the concierge needs the client's approval, the agent opens Cymbal in the client's browser, where
they sign in with their password and allow the access. The agent then gets tokens from AIC. It never sees the
password.

This follows the [Personal Agent Protocol](https://personalagentprotocol.org) 1.0 (Poppy). The core app doesn't change.
The concierge and its specialists are described in [agent-fleet.md](agent-fleet.md).

## How it works

```
agent                         BFF                                     AIC
  │ reads /.well-known/poppy.json: one protocol, the conversations endpoint
  │ POST /poppy/conversations ─> hands the message to the concierge (A2A)
  │ <── authorization event, and WWW-Authenticate: "sign in for profile:read"
  │ reads the metadata ──────> /.well-known/...: the issuer is this site
  │ opens the browser ───────> /oauth/authorize, then /connect
  │                              modal: Cymbal-AgentSignInPassword ─> password
  │                              "Connect Muse to your account?" ──> consent, code
  │ <── redirect with code ──    (iss = this site)
  │ code, refresh, revoke ──────────────────────────────────────────> tokens, straight to the agent
  │ messages + token ────────> concierge, which exchanges the token for each specialist
```

**AIC issues every token.** The BFF only carries the authorization code. Poppy wants issuer metadata that lists this
site, and the same issuer name on the redirect. AIC can do neither, so the site gives its own name as the issuer.

**A conversation** (Poppy section 8) lives in the BFF's Redis: its owner, its events and its state. The BFF hands
each message to the concierge and turns the reply into events. A conversation can start signed out. The markets
specialist answers without a token. When the client's data is needed, the reply carries an authorization event
naming the scope, and the read also carries the matching `WWW-Authenticate` challenge (section 8.11). Cymbal has no
people to hand off to, so a handoff request is answered with that.

| What the agent asks for | What it allows |
|---|---|
| `profile:read` | Read the client's name, email, phone and postal address |
| `contact:write` | Change the client's email or phone |
| `orders:write` | Build the client's proposal and place orders they confirm |

Agents that browse the site without Poppy stay ordinary visitors.

## What is checked

- Only the agents in `POPPY_AGENTS` are accepted. No other agent's metadata is fetched.
- Every sign-in for an agent asks for the password, even if the client is signed in to the site.
  It doesn't sign the browser in to the site.
- Every conversation request is signed by the agent. One that carries a token needs a token from AIC made for this
  site, issued to the agent that signed the request. A stolen token is worth nothing without the agent's key.
  See [poppy-session.md](poppy-session.md).
- A conversation belongs to the agent and client who started it.
- The BFF only asks for scopes Cymbal offers.
- From there, AIC decides what each of Cymbal's agents may do with the token. See [agent-fleet.md](agent-fleet.md).
- The log has the agent and the outcome. It never has what was said, read or changed.

## When the client's sign-in ends

An agent's access lasts as long as the AIC session the client signed in with for it.

```
AIC: the agent's sign-in session ends (sign-out, idle or maximum time, removed by an admin)
  │ webhook cymbal-agent-session-ended, registered by Cymbal-AgentSignInPassword
  │ POST /bff/agent-session-ended   X-Cymbal-Webhook: <secret>   event=<why>&user=<client>
  v
BFF: is the agent connected on a session that's still live (a step up, or connecting again)?
  │ yes: nothing to do
  │ no:  remove the agent's link; its next call gets 401 invalid_token, and it brings the client back to sign in
  v
(with the service account) ask AIC to revoke the agent's grant: AIC refuses for now, see below
```

- The agent's tokens are made for Cymbal (their audience) and work only through the conversations endpoint, so the
  BFF's link check is where access ends. Without the webhook, the link expires after 8 hours.
- The webhook isn't signed: the secret header is all that says it comes from AIC. An `UPGRADE` (a step up replacing
  the session) is ignored; the new session registers the webhook again.
- **AIC can't revoke the grant yet.** Its user-applications API takes the client ID in the path, and AIC refuses the
  encoded slashes of a URL client ID with an empty 400, so grants of CIMD clients such as Muse can't be revoked
  there. See [aic-cimd-grant-revocation.md](aic-cimd-grant-revocation.md). The BFF tries when the service account is
  configured, logs the refusal, and relies on the link.
- Set up in AIC: the realm webhook `cymbal-agent-session-ended` with the URL, the header and the body
  `event=${WebhookEventType}&user=${UserId}`; optionally a service account with `fr:am:*` for the revoke. The
  webhook's secret, and the account's ID and private key (a JWK), go in the Secret `bff-session-hook`.

## Approval on the phone for high-risk actions

Signing in for an agent takes only the password. Changing the email or phone, and placing an order, then ask again on
the client's phone, at the moment the change runs, with no browser and no password:

```
MCP server                                     AIC
  │ as cymbal-mcp-stepup (client_credentials, scope back_channel_authentication)
  │ POST /json/realms/alpha/authenticate/backchannel/initialize ─> a transaction for the client, on
  │      {type: service, value: Cymbal-StepUp-Contact | -Order,     that action's journey
  │       subject: the client's username, redirectUrlType: NONE}
  │ POST /json/realms/alpha/authenticate?authIndexType=transaction&authIndexValue=<id>&noSession=true
  │      ...the journey finds the client and pushes to their phone; the server answers each wait
  │ POST .../authenticate/backchannel/info ──────────────────────> COMPLETED, APPROVED (or DENIED)
  │ only then: saves the change, or places the order
```

- The journeys are transactional only, so AIC runs them only for a transaction: nobody can start one from a browser
  to push a client's phone into a session. They make no session either.
- The server trusts AIC's record of the transaction, for this client, not the journey's reply.
- Declined, no answer in 90 seconds, or no phone set up: nothing changes, and the agent says why. An order keeps its
  confirmation code, so the client can approve when asked again.
- For an order, the Privilege gateway's Cedar rule holds it for Cymbal's trading desk first; the phone comes after.
- In Kubernetes the Secret `cymbal-stepup` gives the MCP servers `STEPUP_CLIENT_ID` and `STEPUP_CLIENT_SECRET`.
  Without it they run these actions without asking the phone, and say so in their log.

## Set up

`<site>` is `PUBLIC_URL`. In the AIC realm:

1. Import `Cymbal-AgentSignInPassword`, `Cymbal-PushSetup`, `Cymbal-StepUp-Contact` and `Cymbal-StepUp-Order` from
   `src/bff/journeys`. The realm needs the push service.
2. Add an access token modification script that gives personal agents' tokens `aud` = `<site>`.
   [agent-fleet.md](agent-fleet.md) shows what else it does for the fleet.
3. Add a CIMD profile:
   - client ID patterns: the same URLs as in `POPPY_AGENTS`
   - metadata deny list: include `scope`, so the profile's scopes apply
   - scopes: `profile:read`, `contact:write`, `orders:write`
   - token endpoint signing algorithm: empty, because agents use ES256 and the default is RS256
   - consent not implied; overrides on, with the script from step 2 and stateless tokens
4. In the OAuth provider, add `<site>` to **Additional Audience Values**. Agents address their client assertions to it.

Then set `POPPY_AGENTS` for the BFF, for example `https://muse.ai/poppy/agent.json`, and `CONCIERGE_URL`, the
concierge's address. Empty `POPPY_AGENTS` turns all of this off.

## Turning it off and on while the site runs

For a before and after, flip the switch in the BFF's Redis. No restart is needed: the BFF looks every two seconds.

```
src/bff/e2e/poppy-switch.sh off     # or on, or status
```

Off looks like a site that never had Poppy: no `poppy.json` or OAuth metadata, no conversations, no agent sign-in, and no
**Set up phone approval** in the menu. Agents then see an ordinary website and can only browse it. On is the default,
and `POPPY_AGENTS` empty turns Poppy off for good. Agents may keep a copy of `poppy.json` for a while, so give an
agent a few minutes, or a new conversation, before judging the change.

Each client first signs in to the site and chooses **Set up phone approval** in the menu under their name.

## Try it without Muse

`src/bff/e2e/agent.mjs` plays the agent, with an identity made by Poppy's company kit and served over HTTPS:

```
node src/bff/e2e/agent.mjs <site> <identity folder>
```

It prints an address to open. Sign in there, then paste the address you land on.

It was written for the MCP tools the BFF served before the concierge. It doesn't work with conversations yet.

## Known limits

- **A missed webhook isn't retried.** If the BFF is down when a sign-in ends, the agent stays connected until its link
  expires (8 hours).
- **The agent's grant stays in AIC** until its tokens expire: AIC can't revoke a CIMD client's grant yet.
- **There is no page to disconnect an agent.** The agent can revoke its tokens; the client can't yet from here.
- **The phone can't show the exact change.** Its push says what kind of action it is, not the new number or the
  order's total: AIC sets the text per journey.
- **The first phone needs only a signed-in client.** Replacing a phone needs approval on the old one.
