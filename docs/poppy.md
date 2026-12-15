# Personal agents (Poppy)

Branch `cymbal-poppy`. A client can ask their personal agent, such as Muse, to read their Cymbal profile or change
their email or phone. The agent opens Cymbal in the client's browser, where they sign in, approve on their phone and
allow the access. The agent then gets tokens from AIC. It never sees the password.

This follows the [Personal Agent Protocol](https://personalagentprotocol.org) 1.0 (Poppy). The core app doesn't change.

## How it works

```
agent                         BFF                                     AIC
  │ tools/call, signed out ──> /mcp: 401, "sign in, here is how"
  │ reads the metadata ──────> /.well-known/...: the issuer is this site
  │ opens the browser ───────> /oauth/authorize, then /connect
  │                              modal: Cymbal-AgentSignIn ─────────> password, push
  │                              "Connect Muse to your account?" ──> consent, code
  │ <── redirect with code ──    (iss = this site)
  │ code, refresh, revoke ──────────────────────────────────────────> tokens, straight to the agent
  │ tools/call + token ──────> /mcp: checks both, runs Cymbal-Contact as the client
```

**AIC issues every token.** The BFF only carries the authorization code. Poppy wants issuer metadata that lists this
site, and the same issuer name on the redirect. AIC can do neither, so the site gives its own name as the issuer.

| What the agent asks for | What it allows |
|---|---|
| `profile:read` | `get_profile`: name, email, phone and postal address |
| `contact:write` | `update_contact`: a new email, a new phone or both |

Agents that browse the site without these tools stay ordinary visitors.

## What is checked

- Only the agents in `POPPY_AGENTS` are accepted. No other agent's metadata is fetched.
- Every sign-in for an agent asks for the password and the phone, even if the client is signed in to the site.
  It doesn't sign the browser in to the site.
- A tool call needs a token from AIC made for this MCP server, the needed scope, and a request signed by the agent
  that the token was issued to. A stolen token is worth nothing without the agent's key. See [poppy-session.md](poppy-session.md).
- Changes go through `Cymbal-Contact`, so they get the same checks as Edit profile.
- The log has the agent, the tool and the outcome. It never has what was read or changed.

## Set up

`<site>` is `PUBLIC_URL`. In the AIC realm:

1. Import `Cymbal-AgentSignIn` and `Cymbal-PushSetup` from `src/bff/journeys`. The realm needs the push service.
2. Add an access token modification script with one statement: `accessToken.setField('aud', '<site>/mcp');`
3. Add a CIMD profile:
   - client ID patterns: the same URLs as in `POPPY_AGENTS`
   - metadata deny list: include `scope`, so the profile's scopes apply
   - scopes: `profile:read`, `contact:write`
   - token endpoint signing algorithm: empty, because agents use ES256 and the default is RS256
   - consent not implied; overrides on, with the script from step 2 and stateless tokens
4. In the OAuth provider, add `<site>` to **Additional Audience Values**. Agents address their client assertions to it.

Then set `POPPY_AGENTS` for the BFF, for example `https://muse.ai/poppy/agent.json`. Empty turns all of this off.

Each client first signs in to the site and chooses **Set up phone approval** in the menu under their name.

## Try it without Muse

`src/bff/e2e/agent.mjs` plays the agent, with an identity made by Poppy's company kit and served over HTTPS:

```
node src/bff/e2e/agent.mjs <site> <identity folder>
```

It prints an address to open. Sign in there, then paste the address you land on.

## Known limits

- **The connection ends with the AIC session.** A refresh token can outlive it, but the tools then ask for sign-in.
- **There is no page to disconnect an agent.** The agent can revoke its tokens; the client can't yet from here.
- **Approval is per connection.** Changing an email or phone doesn't ask on the phone again.
- **The first phone needs only a signed-in client.** Replacing a phone needs approval on the old one.
