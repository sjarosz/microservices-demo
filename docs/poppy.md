# Personal agents (Poppy)

Branch `cymbal-poppy`. A client can ask their personal agent, such as Muse, to read their Cymbal profile, change
their email or phone, look at Cymbal's funds, or build a proposal and place an order. The agent talks with Cymbal's
concierge. When the concierge needs the client's approval, the agent opens Cymbal in the client's browser, where
they sign in, approve on their phone and allow the access. The agent then gets tokens from AIC. It never sees the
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
  │                              modal: Cymbal-AgentSignIn ─────────> password, push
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
- Every sign-in for an agent asks for the password and the phone, even if the client is signed in to the site.
  It doesn't sign the browser in to the site.
- Every conversation request is signed by the agent. One that carries a token needs a token from AIC made for this
  site, issued to the agent that signed the request. A stolen token is worth nothing without the agent's key.
  See [poppy-session.md](poppy-session.md).
- A conversation belongs to the agent and client who started it.
- The BFF only asks for scopes Cymbal offers.
- From there, AIC decides what each of Cymbal's agents may do with the token. See [agent-fleet.md](agent-fleet.md).
- The log has the agent and the outcome. It never has what was said, read or changed.

## Set up

`<site>` is `PUBLIC_URL`. In the AIC realm:

1. Import `Cymbal-AgentSignIn` and `Cymbal-PushSetup` from `src/bff/journeys`. The realm needs the push service.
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

- **The connection ends with the AIC session.** A refresh token can outlive it, but the concierge then asks for sign-in.
- **There is no page to disconnect an agent.** The agent can revoke its tokens; the client can't yet from here.
- **Approval is per connection.** Changing an email or phone, or placing an order, doesn't ask on the phone again.
  The order needs the client's confirmation in the conversation.
- **The first phone needs only a signed-in client.** Replacing a phone needs approval on the old one.
