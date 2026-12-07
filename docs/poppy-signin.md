# Poppy sign-in: findings and plan

Status: Phase 0 read-only checks done; step 1 (issuer and checkout challenge) deployed to `anguilla` 2026-12-07.
Branch `poppy-signin`, from `poppy` (`b622dc18`). Nothing in AIC has been changed.

Goal: a personal agent such as Muse shops the store signed out until checkout. At checkout the person signs in, or
registers first if they have no account, and the agent is registered in AIC and linked to them. After that the
person chooses, each time, whether the agent places the order or opens it in a browser for them.

## Findings

### Muse uses the shop's Poppy interface (2026-12-07)

Muse 15.1 (macOS app, with a Chrome extension bridge) was asked to shop at
`boutique-anguilla.encore.pingidentity.com`. It used `/mcp`, not the website's forms:

- The BFF's Redis held two Poppy Session records with `client_id` `https://muse.ai/poppy/agent.json`. The BFF writes
  one only after verifying a Session JWT: the delegation, the signature against Muse's `jwks_uri`, `aud`, `htu` and
  `Poppy-Version`. A browser posting forms never creates one.
- One Session's cart held `OLJCESPC7Z`. That cart ID is made by the BFF and reachable only from an MCP call with the
  Session's header or from a browser that joined the Session. No browser session pointed at it, so `add_to_cart`
  over MCP filled it.
- Muse did not join a browser in that run.
- Nothing showed in the logs because the BFF logged only refusals, and PingGateway and agentservice log no successful
  requests. The ingress controller's logs are not readable with our access. `b622dc18` now logs each accepted
  request: agent, JSON-RPC call and tool, and the first 8 characters of the Session's cart ID. This is not deployed
  yet.

Muse's client metadata (`https://muse.ai/poppy/agent.json`) is a Client ID Metadata Document (CIMD) ready for
sign-in:

- `redirect_uris` `https://muse.ai/api/hatch/oauth/callback`
- `grant_types` `authorization_code`, `refresh_token`
- `token_endpoint_auth_method` `private_key_jwt`
- `dpop_bound_access_tokens` `true`
- `extensions.operations.version` `2`

### AIC, tenant `openam-anguilla`, realm `alpha` (public metadata, 2026-12-07)

The issuer is `https://openam-anguilla.forgeblocks.com:443/am/oauth2/realms/root/realms/alpha`. Note the `:443`.
Client assertions must carry this exact string as `aud`.

| Poppy needs | AIC | |
|---|---|---|
| CIMD clients (4.1) | `client_id_metadata_document_supported: true`; CIMD profiles per realm gate which URLs are accepted | ok |
| `private_key_jwt` with ES256 and PS384 (4.1) | both listed | ok |
| Authorization code + PKCE, refresh, revocation (3.2, 4.2, 4.4, 4.6) | listed, `revocation_endpoint` present | ok |
| `iss` in the authorization response (4.2) | `authorization_response_iss_parameter_supported: true` | ok |
| PAR (optional) | `pushed_authorization_request_endpoint` present | ok |
| Device grant (optional) | listed | ok |
| DPoP (optional for the Company) | no `dpop_signing_alg_values_supported` | Bearer tokens; Muse accepts them |
| RFC 8414 metadata at `/.well-known/oauth-authorization-server/am/oauth2/realms/root/realms/alpha`, with `protected_resources` listing `https://boutique-anguilla.encore.pingidentity.com` (3.2) | 404 at both the RFC 8414 path and the path-appended form; `openid-configuration` has no `protected_resources` | **blocker** |
| `prompt=consent` shows consent every time (4.2) | not yet checked | check |
| `resource` (RFC 8707) puts the MCP URL in the token's audience (4.5, 7) | not yet checked | check |

The RFC 8414 rule exists so one domain can't claim another Company's issuer. A Personal Agent must refuse to use a
`poppy.json` whose issuer doesn't list the domain, so Muse should not sign in until this is solved.

### The Poppy 1.0 spec on sign-in (from the spec repository, `content/versions/1.0/spec.mdx`)

- Sign-in is plain OAuth. A Session is signed in on each request that carries an access token (5.4). A request
  that needs the account and has no token gets `401` with a `scope` attribute in its challenge. A token without the
  scope gets `403 insufficient_scope` (7). This is how checkout asks the agent to sign in.
- Direct Sign-In: authorization code with PKCE in the person's browser, `prompt=consent`, `iss` checked, and the
  client assertion's `aud` set to the issuer exactly (4.1, 4.2).
- Refresh tokens are not tied to a Session. The agent stays signed in until it revokes them, or until the person
  disconnects it in the Company's account settings, which revokes them (4.4, 5.5).
- MCP: a token for the MCP server is requested with `resource` set to the server's `url`. An MCP server that offers
  account access lists the issuer in its own protected resource metadata (7).
- A browser join with an access token that has `poppy:browser-sign-in` signs the browser in as that account (6). A
  website that can't apply scopes sets `web.unscoped: true` and describes the scope as full access.
- Scope hints (`changes`: `none`, `reversible` or `irreversible`; `personal_data`) let the agent tell how
  consequential a scope is (4.7).
- User IDs are pairwise: one per person per Company, made by the agent. Agent IDs name a person's sub-agents, such
  as a shopping and a travel agent, which share that person's account and tokens (5.1).

## Decisions (2026-12-07)

| Question | Decision |
|---|---|
| Who places the order after sign-in | Either, chosen each time: the agent with `place_order`, or the person in the agent's browser, signed in by the join |
| What "register the agent" is | An agent record in AIC IDM linked to the person, created by a journey step on first sign-in, listed on the shop's account page with Disconnect |
| What a linked agent may do besides checkout | See points and tier; use saved address and card summaries; order history; change preferences (reversible only) |
| Later visits | Stay signed in with the refresh token until the person disconnects |
| Signed-out checkout for an agent's Session | No guest checkout: the agent must sign the person in |

### How agents are counted

One registered agent per OAuth client, one link per person. If 10 people use Muse, AIC holds **one** `alpha_aiagent`
(`oauth2ClientId` `https://muse.ai/poppy/agent.json`) with **ten** `alpha_aiagentprivilege` records, one per person
(see the Frodo results under Phase 0). Each carries what belongs to that
person:

- the Poppy User ID Muse uses for them at this shop;
- the scopes they approved;
- when they linked it, and when it was last used.

A person's Agent IDs (Muse's sub-agents) share that person's link. A different assistant, with its own `client_id`,
is a separate registered agent. Blocking Muse for everyone is one change, to the agent; disconnecting one person's
Muse removes one link and revokes that person's tokens.

## Plan

### The flow

1. Signed out, as today: the agent searches and fills the Session's cart over MCP.
2. The agent calls `checkout`. Signed out, the shop answers `401` with the scopes checkout needs.
3. The agent opens AIC's authorization endpoint with its `client_id` URL. AIC fetches the CIMD. The person signs in,
   or picks "Create account", registers and comes back into the same flow.
4. The first time, a journey step asks "Connect Muse to your account?" and creates the link, creating the
   `alpha_aiagent` too if this is the agent's first person. Next time it finds the link and skips the step.
5. The consent page lists the scopes. The agent gets an access token and a refresh token.
6. `checkout` signed in returns the cart, the saved card summary and address, the total and the points the order
   would earn, and two ways to finish:
   - `place_order` with `confirm: true` and the quoted total: the order is placed and paid with the saved card,
     earns points, and is marked as placed with an assistant;
   - a signed-in browser join: the agent's browser opens the cart signed in as the person, who clicks Place Order.
7. Later visits are signed in from the start. The account page lists "Connected assistants" with Disconnect.

### Phase 0: checks on AIC (read-only first)

| # | Check | If it fails |
|---|---|---|
| 0.1 | RFC 8414 metadata with `protected_resources` listing the shop's domain | A: an AIC custom domain on our host, behind PingGateway, which serves that one document. B: ask Ping's AIC team. Until then only our test agent, which can skip the check, signs in. |
| 0.2 | A CIMD profile for `https://muse.ai/*` and the test agent's host, limited to our scopes; `prompt=consent`; refresh tokens; assertion `aud` equal to the issuer with `:443` | Adjust the profile, or find what AIC rejects. |
| 0.3 | `resource=https://…/mcp` gives a token whose audience is the MCP URL | Publish only the domain's protected resource metadata, so the default token works at `/mcp` (4.5). |
| 0.4 | A journey step can read the OAuth request's `client_id` and write a custom IDM object and relationship | The BFF creates the link on the first signed-in request, with an IDM service account. |
| 0.5 | The BFF can introspect access tokens | Verify them as JWTs against AIC's keys, kept short-lived. |

#### Phase 0 results, read-only (2026-12-07)

Sources:
- the tenant's public endpoints;
- AIC documentation: [CIMD](https://docs.pingidentity.com/pingoneaic/am-oauth2/oauth2-cimd.html),
  [custom domains](https://docs.pingidentity.com/pingoneaic/realms/custom-domains.html),
  [journey scripting bindings](https://docs.pingidentity.com/pingoneaic/am-scripting/scripting-api-node.html),
  [next-generation scripts](https://docs.pingidentity.com/pingoneaic/am-scripting/next-generation-scripts.html),
  [object types](https://docs.pingidentity.com/pingoneaic/identities/configure-object-types.html),
  [custom relationships](https://docs.pingidentity.com/pingoneaic/idm-objects/relationships-custom.html).

| # | Result | Status |
|---|---|---|
| 0.1 | `/.well-known/oauth-authorization-server` at the tenant's root returns the `alpha` realm's metadata, but the issuer has a path, so RFC 8414 puts its metadata at `/.well-known/oauth-authorization-server/am/oauth2/realms/root/realms/alpha`, which is 404. So is every other variant tried. No metadata has `protected_resources`, and the docs never mention it. A custom domain is per realm, with discovery at the custom domain's root. The docs require a CNAME straight to the tenant and say nothing of a reverse proxy in front, so option A is unproven at best. | **Blocked.** Ask Ping's AIC team for `protected_resources` (and RFC 8414 at the path form). Option A (a custom domain fronted by PingGateway) is dropped: the DNS can't point at our ingress. Meanwhile, the BFF publishes our protected resource metadata (step 1 below) to see whether Muse tries to sign in anyway. |
| 0.2 | A CIMD profile has URL patterns (https, wildcard paths, no wildcard ports), a metadata override deny list and SSRF protection. Scopes can only be pinned by adding `scope` to the deny list, so the profile's scope wins; there is no allow-list. `grant_types` is the document's intersected with the realm's; default `authorization_code`. CIMD clients authenticate with `private_key_jwt` or mTLS. The docs don't say which `aud` is accepted, which journey is used, or how consent and lifetimes are set. `prompt=consent` is in the realm's `prompt_values_supported`. Live: an authorize or PAR request with our test agent's `client_id` gets `invalid_client`, so no profile matches it today. | Configurable. Needs a profile (an AIC change) to test `aud` with `:443`, consent and refresh. |
| 0.3 | The docs don't mention `resource` or token audience. | Test after 0.2. Fallback: publish only the domain's metadata. |
| 0.4 | The Scripted Decision node has an `oauthApplication` binding (next-generation scripts only) with `getRequestProperties()` (`client_id`, `scope`, `redirect_uri`) and `getClientProperties()`; the docs don't say whether it works for CIMD clients. The `openidm` binding can create, query and patch IDM objects. Custom managed object types are supported, with at most 10 custom relationships per object. Relationship properties (`_refProperties`) aren't mentioned. | Likely workable. Test: a journey script that reads a CIMD `client_id` and creates the agent's privilege for the signed-in person. |
| 0.5 | The realm lists `introspection_endpoint`. Introspecting needs a client allowed to introspect, such as one with `am-introspect-all-tokens`, which the realm offers. | Workable. Needs that client: an AIC change. |
| DPoP | Not advertised; tokens will be Bearer. | Fine. |

#### Phase 0 results, with Frodo (read-only, 2026-12-07)

AM 9.0.0-SNAPSHOT (2026-11-04 build); realm `alpha`. Exports are in the session scratchpad and are not committed.

- **Built-in AI agents are on.** The OAuth provider's `aiAgentsConfig` has `aiAgentsEnabled: true`. It maps `client_id`
  to `oauth2ClientId`, and `client_name` to `name`, on `managed/alpha_aiagent`, with privileges in
  `managed/alpha_aiagentprivilege`.
  - `alpha_aiagent`: `name`, `description`, `oauth2ClientId`, `customAttributes`, `owners` (→ `alpha_user`, many),
    `privileges`.
  - `alpha_aiagentprivilege`: `agent`, `agentOAuth2ClientId`, `resource` (→ `alpha_application`), `permissions`,
    `resourceData`, `subjects` (→ `alpha_user`), `subjectIDs`, `subjectGroups`.

  **This replaces the custom `shopAgent` type in the plan:**
  - one `alpha_aiagent` per agent (`oauth2ClientId` `https://muse.ai/poppy/agent.json`);
  - one `alpha_aiagentprivilege` per person who connects it, with `resource` the shop's `alpha_application`,
    `subjects` that person, `permissions` the scopes they approved, and `resourceData` their Poppy User ID,
    `linkedAt` and `lastUsed`;
  - `owners` stays for whoever answers for the agent at the shop (an admin), not its customers.

  So 10 people using Muse means 1 agent and 10 privileges. Still unknown: whether AM creates or finds an
  `alpha_aiagent` by itself for a CIMD client.
- **Tokens:**
  - `statelessTokensEnabled: true`, so access tokens are JWTs that the BFF can verify against AIC's keys (check 0.5
    needs no introspection client), with a revocation lag of at most `accessTokenLifetime` 3600 s;
  - `issueRefreshToken` and `issueRefreshTokenOnRefreshedToken` are true, so refresh tokens are renewed on each
    refresh; `refreshTokenLifetime` is 604800 s (7 days);
  - `codeVerifierEnforced` is false (Poppy agents send PKCE anyway).
- **Consent:** `clientsCanSkipConsent: true` (a client can be set to skip consent; Poppy wants consent shown, 4.2).
- **Audiences:** `allowedAudienceValues` is empty, and so is token exchange audience handling; nothing yet maps
  `resource` (check 0.3).
- **CIMD:** nothing named CIMD in the OAuth provider's service export. Profiles are kept elsewhere (Applications >
  OAuth 2.0 > CIMD Profiles); the live `invalid_client` shows none matches our test agent.
- Dynamic client registration is off (`allowDynamicRegistration: false`), which CIMD does not need.

#### Step 1: name the issuer and challenge at checkout (deployed)

- **BFF, with `POPPY_ISSUER` set:**
  - serves `/.well-known/oauth-protected-resource` (resource `https://{domain}`) and
    `/.well-known/oauth-protected-resource/mcp` (resource `{public}/mcp`), each naming the issuer;
  - `poppy.json` gains `auth.scopes`, `auth.scope_hints` and `web.unscoped: true`;
  - Session JWTs must be addressed to the issuer, now the Company's identifier (3.2);
  - `tools/call checkout` signed out gets `401` with
    `WWW-Authenticate: Bearer resource_metadata="…/mcp", scope="checkout:read orders:write poppy:browser-sign-in"`
    and never reaches agentservice;
  - a request with an access token still gets `401 invalid_token`.
  Code: `src/bff/poppy_signin.go`.
- **agentservice, with `CHECKOUT_SIGNIN=on`:** lists a `checkout` tool.
- **Configuration:**
  - both settings are in ConfigMap `identity-config`, empty and `off` by default;
  - route `17-poppy` takes the metadata paths, off `20-shop`'s sign-in cookie.
- **Tested locally**, against `anguilla`'s stock services with AIC's real issuer: `poppy_agent.mjs --cart` passed every
  check, including the challenge. Its note confirms what a strict agent would see: the issuer's RFC 8414 metadata is
  not found.
- **Deployed 2026-12-07 to `anguilla`:**
  - images: `bff`, `frontend` and `agentservice` `:signin-0.1.0` (GHCR), together, because the frontend's
    templates are stock again;
  - `identity-config` gains `POPPY_ISSUER` (equal to `OIDC_ISSUER`) and `CHECKOUT_SIGNIN=on`;
  - the gateway ConfigMap and the three Deployments were applied from the `identity`, `identity-pinggateway` and
    `agents-mcp` components.

  Live, `poppy_agent.mjs --cart` passed every check, including the sign-in challenge, and the BFF logged each step.
  To undo: set `POPPY_ISSUER` empty and `CHECKOUT_SIGNIN=off`, then restart `bff` and `agentservice`.
- **To try with Muse:** ask Muse to check out, and watch
  `kubectl -n anguilla logs deploy/bff -c server -f | grep poppy`.

  Expected: Muse refuses before sign-in (check 0.1). If it goes on to AIC, it gets `invalid_client` until a CIMD
  profile matches `https://muse.ai/*` (Phase 1).
- **What Muse did (2026-12-07, 18:58 UTC):** with the issuer named, Muse made no `/mcp` call at all, not even a
  refused one. It shopped in a browser instead: home, cart, the Sunglasses, add to cart, cart. Then it stopped at the
  card form and offered its own wallet (Link). Likely reason: it could not validate AIC as the issuer (check 0.1),
  so it treated the shop as having no usable Poppy, and fell back to the browser rather than refusing. Before the
  deploy, Muse used MCP.
- **Issuer cleared (19:12 UTC)** to confirm that: `POPPY_ISSUER=""` in `identity-config`, `bff` restarted.
  `poppy.json` again has no `auth`, and the metadata endpoints return 404. `CHECKOUT_SIGNIN` stays `on`; without an
  issuer, `checkout` is not challenged and returns its "use `checkout_link`" error.
- **Access log, `bff:signin-0.1.1` (19:15 UTC):** one `access:` line per outside request (static files and health
  checks left out), with a guess at the kind of visitor (`browser`, `script`, `mcp-client`, `poppy-agent`,
  `signed-agent` for Web Bot Auth headers), the MCP call, `visitor=` (the start of `shop_session-id`, matching the
  frontend log's `session`), the `Accept` type, the client IP, the referer without its query, and the user agent.
  Reads of `poppy.json` and of the protected resource metadata get their own `poppy:` line. `ACCESS_LOG=off` turns
  the access log off. Watch with `kubectl -n anguilla logs deploy/bff -c server -f | grep -E 'access:|poppy:'`.

### Phase 1: AIC configuration

This is an outside change, applied only after approval, and exported with Frodo into
`kustomize/components/identity-aic-agents/` so it can be recreated.

| Scope | Allows | `changes` | `personal_data` |
|---|---|---|---|
| `rewards:read` | points, tier, what an order earns | none | true |
| `checkout:read` | saved address; cards as brand and last 4 | none | true |
| `orders:read` | order history | none | true |
| `account:write` | save an address, change preferences; no deletes | reversible | true |
| `orders:write` | place an order with a saved card | irreversible | true |
| `poppy:browser-sign-in` | the agent's browser, signed in, with full access on the website | irreversible | true |

- A CIMD profile that allows `https://muse.ai/*` and the test agent, with only these scopes.
- The built-in AI agent objects (see the Frodo results): one `alpha_aiagent` per agent, one `alpha_aiagentprivilege`
  per person on the shop's `alpha_application`. An `alpha_application` for the shop is needed if none exists.
- Journeys:
  - the sign-in journey gains "Connect this assistant", shown only for an OAuth request from a CIMD client;
  - the registration journey returns into the same flow and passes the same step;
  - website sign-in through PingGateway is unchanged.

### Phase 2: BFF

- `/.well-known/oauth-protected-resource` for the domain, and for `/mcp` if 0.3 passes, naming the issuer.
  `poppy.json` gains `auth` with scope descriptions and `scope_hints`, and `web.unscoped: true`.
- `/mcp`: the access token is validated with AIC; its `sub` stays the same within a Session (5.4). A tool-to-scope
  map gives the challenge: `401` without a token, `403 insufficient_scope` without the scope. agentservice receives
  a signed `X-Agent-Member` header with `sub`, scopes and `client_id`; the token itself goes no further than the BFF.
- Browser join with a token: requires `poppy:browser-sign-in`. The browser gets a BFF session signed in as the
  token's account and marked as assisted, which ends with the Session or on sign-out (6).
- A joined browser that is signed out sees, in place of the checkout choice, "Ask your assistant to check out, so it
  can sign you in". This is a decoration in the BFF; the template stays stock.
- Account page: "Connected assistants" from the person's `alpha_aiagentprivilege` records. Disconnect revokes the agent's tokens
  for the person in AIC and removes the link.
- Logs: each signed-in request adds the `sub` prefix and the scopes used.

### Phase 3: agentservice (our service, not stock)

| Tool | Scope | |
|---|---|---|
| `checkout` | needs sign-in | Signed out: the challenge. Signed in: cart, card summary, address, total, points, both ways to finish. |
| `get_rewards` | `rewards:read` | |
| `get_saved_details` | `checkout:read` | Never the card number |
| `list_orders` | `orders:read` | With the assistant label |
| `save_address`, `set_preferences` | `account:write` | |
| `place_order` | `orders:write` | Needs `confirm: true` and the exact total `checkout` quoted. Calls the stock checkoutservice over gRPC as the frontend does, gets the card from customerservice, and records the order and points in customerservice. |

### Phase 4: test agent and tests

- `poppy_agent.mjs --signin`: Direct Sign-In with PKCE and a loopback redirect (4.1 allows one). The person signs in
  in their own browser, then it checks out both ways. The test agent's `agent.json` gains `redirect_uris` and
  `grant_types`, which means a new ConfigMap in `anguilla`.
- Unit tests:
  - BFF: challenges, the scope map, the signed-in join, the signed-out joined cart, the account list;
  - agentservice: per-tool scopes, and `place_order` refusing a missing confirmation or a changed total.
- e2e: `--signin` checks; the sign-in step needs a person or an AIC test user.
- Live with Muse:
  1. signed-out shopping, then checkout with sign-in, and with registration of a new email;
  2. ordering through the agent, and through the browser;
  3. a later visit, already signed in;
  4. Disconnect.

  Each step is checked in the BFF log and in AIC.

### Approvals needed along the way

- AIC changes: Phase 1, and the custom domain if 0.1 needs it.
- Pushes to GitHub, images to GHCR, and rollouts in `anguilla`: `bff`, `agentservice`, the test agent's ConfigMap,
  and any new ingress host.
- Stock-app changes: none expected. If one becomes necessary, it is asked about first.

### Risks

- 0.1 may block Muse entirely until AIC can publish the metadata.
- AIC accepting a client assertion with the issuer, including `:443`, as `aud` is not yet tested.
- `place_order` lets an agent spend the person's money without a click in the browser. Limits: the irreversible scope
  hint, AIC's consent page, and the confirmed-total guard.
