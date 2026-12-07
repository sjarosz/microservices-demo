# Branch: `webmcp`

Branched from `identity` (`0dff9009`) on 2026-12-07. Purpose: make the shop usable by browser and
computer-use agents: JSON-LD on product and home pages, and WebMCP tools registered by an injected script, behind a
check that the browser supports them. The NLWeb work is on branch `nlweb`, the Poppy work on `poppy`. The rest of
this file describes the `identity` branch this one starts from.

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

## Open questions

- Which real identity provider replaces the throwaway Keycloak?
- Should points be redeemable (needs checkoutservice changes)?
