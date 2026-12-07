# Branch: `poppy`

> Branch `poppy-signin` starts from `poppy` to add agent sign-in at checkout with AIC. So far it holds
> only the findings and plan: [docs/poppy-signin.md](docs/poppy-signin.md).

Branched from `identity` (`0dff9009`) on 2026-12-07, with phase 2 of the `CUA` work (`/mcp` and the hand-off)
cherry-picked and NLWeb left out. Purpose: make the shop a Company under Poppy, the Personal Agent Protocol
(https://personalagentprotocol.org), so personal agents such as Muse find `/mcp` and hand off to a browser.
Built so far: `/mcp` (agent tools with a hand-off to the person), search by catalog keyword, and Poppy with
signed-out Sessions and browser join ([docs/poppy.md](docs/poppy.md)). The NLWeb work and
the original plan are on branch `nlweb`. The rest of this file describes the `identity` branch this one starts from.

## What this branch is for

A meaningful identity experience for Online Boutique, kept out of the core demo by a Backend for Frontend:
anonymous until checkout, then guest purchase, sign-in or sign-up over OpenID Connect, saved payment details,
personalization and membership rewards. See [docs/identity.md](docs/identity.md).

## Where it comes from

| | |
|---|---|
| Repository | `sjarosz/microservices-demo` (fork of `GoogleCloudPlatform/microservices-demo`) |
| Base branch | `master` |
| Base commit | `c7cb6d5b` (2026-10-27), which contains release `v0.10.7` |
| Created | 2026-11-23 |

## Working on it

- Deployable manifests: `release/kubernetes-manifests.yaml` (prebuilt `v0.10.7` images) or `kustomize/`.
- Service sources: `src/<service>`; build and run locally with `skaffold run` (see `docs/development-guide.md`).
- Keep changes to the stock services small and note each one below, so the branch stays easy to rebase on upstream.

## Changes so far

- 2026-11-23: branch created, this file added.
- 2026-11-23: identity behind a BFF. New `src/bff` and `src/customerservice`; frontend reads a signed context
  header (`identity.go`, an account page, template and CSS additions; `main.go` and `handlers.go` gain a few lines);
  kustomize components `identity` and `identity-dev-idp`; `docs/identity.md`. No other stock service changed.
- 2026-11-24: optional component `identity-pinggateway`: a PingGateway sidecar in the BFF pod is the OIDC client;
  the BFF gains a gateway mode (`src/bff/gateway.go`) and deletes cookies with a past `Expires` as well.
- 2026-12-07: what identity shows on the header, cart and order pages moved from frontend templates into the BFF,
  which decorates the frontend's HTML as it passes (`src/bff/decorate.go`, stylesheet and saved-card script in
  `src/bff/assets`). `header.html`, `cart.html` and `order.html` are stock again and `identity.css` left the
  frontend. The frontend keeps only what needs its data: the context header, the order report, the account page and
  the home page's product rows. Rule from here on: changes to the stock app are agreed with the owner first; new
  code goes in the BFF.
- 2026-12-07 (`poppy`, from `CUA` phase 2): `src/agentservice` and component `agents-mcp` put agent tools at `/mcp`; the BFF gains a
  hand-off page; orders carry an `assisted` flag (customerservice; the BFF labels them on the account page).
- 2026-12-07 (`poppy`): the BFF is a Poppy Company with signed-out Sessions: `/.well-known/poppy.json`, Session
  verification on `/mcp`, browser join at `/poppy/browser-session` (`src/bff/poppy.go`, `poppyjwt.go`).
  agentservice uses a verified Session's cart (`X-Poppy-Cart`); gateway route `17-poppy.json`; `docs/poppy.md`.
- 2026-12-07 (`poppy`): deployed to `anguilla`; route `17-poppy.json` also takes discovery and the browser-session
  page and form, off the shop route, whose OIDC filter set a gateway cookie on them.

## Open questions

- Which real identity provider replaces the throwaway Keycloak?
- Should points be redeemable (needs checkoutservice changes)?
