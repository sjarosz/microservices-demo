# Poppy: the shop as a Company under the Personal Agent Protocol

[Poppy](https://personalagentprotocol.org) (the Personal Agent Protocol, version 1.0) is how a personal agent,
such as Meta's Muse, finds what a site offers agents, proves which agent it is and which pseudonymous User it acts
for, and keeps one Session across the site's APIs and a browser it controls. This branch makes Online Boutique a
Poppy Company with as little change as possible: the BFF does the protocol, agentservice gains one header.

## What the shop offers

Signed-out Sessions only. The shop has no OAuth issuer for agents, so it publishes no protected resource metadata,
and an agent can never act on a member's account. That matches the rule this work started from: an agent can search
and fill a cart; a person pays, in a browser.

| | |
|---|---|
| Discovery | `GET /.well-known/poppy.json`: `organization.domain` is the shop's host, `apis` lists the MCP server at `/mcp`, `web.browser_session_endpoint` is `/poppy/browser-session`. No `auth`. |
| Company identifier | `https://{host}` (no issuer). Every Session JWT's `aud` must be exactly that. |
| `/.well-known/oauth-protected-resource` | 404, for the domain and for `/mcp`: no issuer, no account access. |
| MCP server | `/mcp`, as before. With a `Poppy-Session` header the request belongs to a Session and uses the Session's cart; without one it is an ordinary MCP client whose cart is its MCP session's. |
| Browser join | Section 6 of the spec. Once the agent's browser joins, the shop's own cart page shows the Session's cart, and checkout there is the normal one. The order is marked "with an assistant". |
| Access tokens | Refused with `401 invalid_token` on any Poppy request: the shop issues none to agents. |

## How a request is handled

```
agent ── POST /mcp, Poppy-Session + Poppy-Version ──► gateway (16-mcp: valid MCP, 120/min) ──► BFF
   BFF: check Poppy-Version (1.x), verify the Session JWT (below), find or start the Session
        (client_id, sid, sub) → its cart id; strip every Poppy-* header
   BFF ── X-Poppy-Cart + X-Internal-Token ──► agentservice: uses that cart instead of the MCP session's
```

Verification (`src/bff/poppyjwt.go`, spec 4.1, 5.2, 5.3), with go-jose:

1. Fetch the agent's client metadata at `iss` (HTTPS, no redirects, public addresses only) and its `jwks_uri`
   (HTTPS, on the client_id's domain). Kept 10 minutes; an unknown `kid` refetches at most every 30 seconds.
2. Verify the delegation in `poppy_dlg` (ES256 or PS384) with the key its `kid` names; check `typ`, `iss`, `exp`,
   and that it lasts at most 24 hours. Verified delegations are kept until they expire.
3. Verify the Session JWT (ES256) with the delegation's `cnf.jwk`; its `kid` must be that key's thumbprint.
4. Check `typ`, `aud`, `htm`, `htu` (scheme, host and path, as RFC 9449 §4.3), `iat` within a minute, `sid`, `sub`,
   `jti`, and no `ath` without a token.

Errors are JSON bodies: `invalid_session` and `version_unsupported` (400), `invalid_token` (401).

Sessions are records in the BFF's Redis, `bff:poppy:session:<sha256(client_id, sid, sub)>`, holding the cart id.
They last 8 hours without use. A joined browser's cookies never outlive its Session.

Browser join (`src/bff/poppy.go`):

1. `GET /poppy/browser-session`: a page with a one-time code (`bc_…`, two minutes) and a `__Host-poppy_join` cookie
   (Secure, HttpOnly, SameSite=Strict, 60 s) that ties the code to this browser. `no-store`,
   `frame-ancestors 'none'`, `Cross-Origin-Opener-Policy: same-origin`. No other cookie changes.
2. `POST /poppy/browser-session/authorize` (`{"code": …}`, with the Session header): marks the code as authorized
   for the Session, once. 204, or `400 invalid_request`.
3. `POST /poppy/browser-session` (the form): needs the join cookie that came with the code and an authorized code.
   A code is used by the first submission, whatever the result. Success sets the shop session cookie (marked as an
   assistant's) and `shop_session-id` = the Session's cart, clears the join cookie and redirects to `/cart`. A
   browser already signed in as a member keeps its login; only the cart cookie changes.

Gateway route `17-poppy.json` takes `/.well-known/poppy.json` and both `/poppy/browser-session` paths, gives them a
per-address rate (120 a minute), as `/mcp` has one, and adds no identity. They stay off the shop route because its
OIDC filter gives every response the gateway's `__Host-gateway` session cookie, and the join page and a refused form
must set no cookie (the validator's `web.form-without-cookie` caught this on the live shop). The BFF passes these
paths through gateway mode untouched and tells a signed-in browser by its own session cookie.

## What changed

- `src/bff/poppy.go`, `poppyjwt.go`, `poppy_test.go`; `main.go` wires the routes when agentservice is configured
  (`POPPY=off` turns them off); `gateway.go` lets the agent-only paths through without gateway identity.
- `src/agentservice/mcp.go`: uses `X-Poppy-Cart` when it comes with the internal token; `mcp_test.go`.
- `kustomize/components/identity-pinggateway/17-poppy.json`.
- `src/bff/e2e/e2e.py`: Poppy checks that need no agent identity. `src/bff/e2e/poppy_agent.mjs`: a test personal
  agent that does the whole journey.

## Testing

Unit tests: `go test ./...` in `src/bff` and `src/agentservice`. The BFF's tests run a fake personal agent over
local TLS and cover every verification rule, the MCP hand-through and browser join.

Poppy's own validator (the company kit, `kit/company/validate` in
`github.com/personal-agent-protocol/personal-agent-protocol`) acts as a test personal agent. It needs an agent
identity the shop can fetch over HTTPS:

```sh
node <kit>/validate/index.ts keygen --base-url https://<somewhere you can serve files>/poppy-test
# serve .poppy/agent.json and .poppy/jwks.json there, unchanged
node <kit>/validate/index.ts check https://<shop host> --milestone interfaces
node src/bff/e2e/poppy_agent.mjs https://<shop host> .poppy --cart
```

To join your own browser: open `https://<shop host>/poppy/browser-session`, run
`node src/bff/e2e/poppy_agent.mjs https://<shop host> .poppy --code <the code on the page>` within two minutes, then
press the page's button. The agent fills its Session's cart and authorizes the code; the browser opens that cart.

Run locally on 2026-12-07 (BFF and agentservice behind a TLS proxy at `https://shop.localhost:8443`, with
`POPPY_ALLOW_PRIVATE_ADDRESSES=1` and `POPPY_EXTRA_CA_FILE` for the local CA): validator foundation and interfaces
24 passed, 0 failed. The rest are skipped as not applicable (sign-in, conversations, tasks, OpenAPI); the validator
leaves signed-out MCP Sessions to be checked by hand, which `poppy_agent.mjs` does. The local
`organization.domain` has to contain a dot, so `localhost` itself fails the validator's schema.

`POPPY_ALLOW_PRIVATE_ADDRESSES` and `POPPY_EXTRA_CA_FILE` are for local testing only.

### Live, in `anguilla`

Since 2026-12-07 (branch `poppy-signin`), the shop names AIC as its issuer and asks an agent to sign the person in at
checkout: [poppy-signin.md](poppy-signin.md). Session JWTs are now addressed to the issuer.

Deployed 2026-12-07 to `https://boutique-anguilla.encore.pingidentity.com`: `bff:poppy-0.1.1` and
`agentservice:poppy-0.1.0` (GHCR), with the `identity`, `identity-pinggateway` and `agents-mcp` components. Only the
gateway ConfigMap and the `bff` and `agentservice` Deployments were applied, so the live `identity-config` and the
other images stay as they were. The NLWeb pods (`nlweb`, `llmmeter`, `qdrant`) still run, unused.

The test agent's public identity is served at `https://poppy-agent-anguilla.encore.pingidentity.com`
(`src/bff/e2e/poppy-test-agent.yaml`). Results against the live shop:

- Validator, foundation and interfaces: 24 passed, 0 failed. The first run, before `17-poppy.json` took the
  browser-session paths, failed `web.form-without-cookie`: the shop route's OIDC filter added `__Host-gateway`.
- `poppy_agent.mjs --cart`: 16 of 16, including the joined browser's cart page showing what the agent added.
- `e2e.py`: anonymous browsing, guest checkout, the agent journey and the Poppy checks pass. The member part was not
  run (it signs up a member in the identity provider).

## Not done

- Sign-in for agents (an issuer that accepts client metadata documents and `private_key_jwt`, scopes,
  `poppy:browser-sign-in`). Planned on branch `poppy-signin`: findings, decisions and plan in
  [poppy-signin.md](poppy-signin.md).
- A Company Agent (conversations), the tasks endpoint, extensions (Operations, UCP), and Web Bot Auth signatures.
- Ending Sessions explicitly (`session_ended`) and refusing a replayed `jti`; both are optional (MAY).
- A join by a browser already signed in as a member is covered by a unit test behind gateway mode, not yet live.
