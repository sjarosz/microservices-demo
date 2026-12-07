# Plan: agents and people on one web channel (branch `CUA`)

Status: phases 0 to 3 done 2026-11-24 (results below). Phase 4 is next.

## Goals

1. AI agents and people use the same web channel: one host, one ingress, one gateway, one BFF.
2. As little change to existing services as possible; new behaviour goes into new abstractions.

## Decisions taken

| Question | Answer |
|---|---|
| Which agents | Remote agents over MCP, browser / computer-use agents, and an on-site chat for people |
| How far an agent may go | It can search and fill a cart. Placing the order needs a person, in a browser |
| NLWeb layer | The reference `nlweb-ai/NLWeb` server |
| Agent identity | Anonymous for now. No delegated sign-in in this version |

How the second and fourth answers fit together: an agent never checks out. It hands the shopper a link; the shopper
opens it, sees the cart the agent prepared, and pays as a guest or a member exactly as today. Approval is the person
finishing checkout themselves.

## What the research says

- **NLWeb** (Microsoft, MIT, Python) is a natural-language query layer over Schema.org items. Two endpoints with the
  same arguments, `/ask` and `/mcp`; results are items (`url`, `name`, `score`, `description`, `schema_object`).
  Every instance is an MCP server. It is stateless and read-only: nothing in it covers carts, checkout, or passing a
  signed-in user to a tool. Its own sign-in supports Google, Facebook, Microsoft and GitHub only, not generic OIDC.
  The repo calls its code proof-of-concept; there are no releases and no documented container image. A query can
  take dozens of LLM calls. A2A is "soon".
- **WebMCP** (W3C community group draft, Google and Microsoft) lets a page declare tools to an in-browser agent.
  Chrome has it in origin trial. The API name is moving (`navigator.modelContext` to `document.modelContext`), so
  the page code must feature-detect both.
- **Agentic commerce protocols** (OpenAI/Stripe ACP, Google UCP and AP2, Visa Trusted Agent Protocol) cover agent
  checkout and payment authorization. Sources disagree on their maturity. Out of scope here, since agents do not pay.
- **Web Bot Auth** (IETF draft) lets agent software sign its requests. Deferred with agent identity.
- **PingGateway** 2026.9, already the BFF's sidecar, ships MCP filters: `McpValidationFilter` (JSON-RPC and origin
  checks), `McpAuditFilter`, and `McpProtectionFilter` (OAuth protected resource, for the later identity phase).

Conclusion: NLWeb gives the language and discovery half. Cart tools, the hand-off to a person, and the page-level
tools are ours to add, and they belong in new services, not in NLWeb and not in the stock demo.

## Target design

```
 person's browser ─┐                                   ┌─ frontend ── stock services (unchanged)
 browser agent  ───┼─ ingress ─ PingGateway ─ bff ─────┤
 remote agent (MCP)┘   (one host)  sidecar             ├─ agentservice (new) ─┬─ nlweb (new) ─ qdrant (new)
                                                        │                      └─ cartservice, productcatalog (gRPC, as is)
                                                        └─ customerservice
```

New pieces:

- **`nlweb`**: the reference server, built into our own image, with **`qdrant`** as its vector store. A
  **catalog loader** job turns the product catalog into Schema.org `Product` items and loads them.
- **`agentservice`** (Go): the shop's MCP server and the place for everything agent-specific.
  - `ask` / `search_products`: passed to NLWeb.
  - `view_cart`, `add_to_cart`, `remove_from_cart`: call `cartservice` over its existing gRPC API.
  - `checkout_link`: returns a one-time link for a person.
  - Serves `/ask` for the on-site chat and the JSON-LD for product pages.
- **Gateway routes** for `/mcp` and `/ask` on the shop's host: validation, audit, per-client rate limit, then on to
  the BFF like any other request.
- **BFF additions**: it stays the one place that knows the session. It forwards `/mcp` and `/ask` to
  `agentservice` with the same signed context it gives the frontend, gives each agent an anonymous session, and
  serves the hand-off page.

The hand-off, which is what lets both kinds of visitor share one cart model: the frontend already keys a cart by
the `shop_session-id` cookie. An agent's session has such an id. `checkout_link` returns
`https://<shop>/agent/cart/<one-time code>`; when a person opens it, the BFF shows "an assistant prepared this
cart", and on confirmation copies the items into the person's own cart through `cartservice`. Checkout, sign-in,
saved cards and rewards then work unchanged. The order is marked as started by an assistant in the member's history.

Browser agents need no hand-off: they act inside the person's own session, with the person's cookies. The page
tools stop at "open the cart"; the Place Order button stays a human click.

## What changes in existing services

| Service | Change |
|---|---|
| The ten stock services | None |
| `frontend` | None planned. The BFF adds one script tag and the JSON-LD block to pages on their way out. Fallback if rewriting pages proves brittle: two small template additions, as on the identity branch |
| `customerservice` | One optional field on an order: started by an assistant |
| `bff` | New routes (`/mcp`, `/ask`, `/agent/...`), page injection, agent sessions |
| PingGateway sidecar | Two new routes |

## Phases

Each phase ends deployable in `anguilla` and covered by the end-to-end test.

0. **Spikes and decisions.** Settle the open items below. Read NLWeb's `/mcp` handler for its transport and tool
   list (the docs do not say). Build an NLWeb image. Check that PingGateway's MCP filters work without OAuth.
   Confirm the current WebMCP API name and get a Chrome origin-trial token for the shop's host.
1. **NLWeb, read-only.** `qdrant`, `nlweb`, catalog loader, as kustomize component `agents-nlweb`. `/ask` and
   `/mcp` reachable on the shop's host through the gateway and BFF. Test: an MCP client lists tools and gets
   sunglasses back for "something for a sunny day".
2. **Agent tools and hand-off.** `agentservice` with cart tools and `checkout_link`; the BFF's hand-off page;
   assistant-started orders in the account page. Test: an agent fills a cart, a person opens the link and pays.
3. **On-site chat.** A search-and-ask box injected by the BFF, calling `/ask`, streaming results as product cards.
4. **Browser agents.** JSON-LD (`Product`, `Offer`, `ItemList`) on product and home pages; WebMCP tools
   (`search_products`, `add_to_cart`, `view_cart`, `open_cart`) registered by the injected script.
5. **Operate and explain.** Agent traffic labelled in logs with a simple "who is on the channel" count; rate and
   cost limits; discovery files (`llms.txt` and whichever well-known descriptors are current); docs and diagram.

## Phase 0 results (2026-11-24)

**NLWeb** (commit `b423f15`, 2026-06-10)
- Builds into an image from `python:3.12-slim` plus `AskAgent/python/requirements.txt`: 529 MB. It starts and
  answers `/health` without any key. There is no Dockerfile upstream; ours is five lines.
- `/mcp` is plain JSON-RPC over POST, with server-sent events for streamed calls. It reports protocol version
  `2024-11-05` and three tools: `ask` (`query`, `site`, `generate_mode`), `list_sites`, `who`.
- It also serves `/ask`, `/who`, `/sites`, and an `/a2a` endpoint that the README still calls "soon".
- Embedding providers in the code: OpenAI, Azure OpenAI, Gemini, Snowflake, Elasticsearch, Ollama. No Anthropic.
- Qdrant works as a local file store (`qdrant_local`) or a server (`qdrant_url`). Loader: `data_loading/db_load.py`.

**PingGateway MCP filters**
- `McpValidationFilter` and `McpAuditFilter` need no OAuth; `McpProtectionFilter` is separate.
- The validation filter supports MCP `2025-06-18` and `2025-11-25`, requires an `Accept` header with both
  `application/json` and `text/event-stream`, and needs `streamingEnabled` on the gateway.
- Consequence: NLWeb's older `/mcp` should not be exposed through it directly. This confirms the design: the
  shop's public MCP server is `agentservice`, at a current protocol version, and it calls NLWeb's `/ask` inside
  the cluster.

**WebMCP** (spec draft dated 2026-11-24)
- The entry point is `document.modelContext`; current sources no longer mention `navigator.modelContext`.
- `registerTool(tool, {signal})`; unregister by aborting the signal. Tool fields: `name`, `description`,
  `inputSchema`, `execute`, `annotations` (`readOnlyHint`, `consequentialHint`, `untrustedContentHint`).
- No API for asking the user to confirm. `consequentialHint: true` lets the agent prompt. So "open the cart" is the
  last tool, as planned, and Place Order stays a click.
- Forms can be tools declaratively: `toolname`, `tooldescription`, `toolparamdescription` attributes.
- Origin trial from Chrome 149 and Edge 150; local flag `chrome://flags/#enable-webmcp-testing`. The only agents
  documented as calling tools today are Chrome's test extensions. A polyfill exists for testing
  (`@w3c/webmcp-polyfill`).
- Return shape of `execute` is unsettled between the spec's examples and Chrome's; return plain JSON-serializable
  values and test in Chrome.

**Page injection by the BFF**
- Shop pages leave the frontend as uncompressed HTML with exactly one `</head>` and no existing JSON-LD, so adding
  one script tag and one JSON-LD block in the BFF is straightforward. The frontend stays untouched.

**Changes to the plan**
- Phase 1 exposes `/ask` on the shop's host and keeps NLWeb's own `/mcp` internal. The public `/mcp` arrives with
  `agentservice` in phase 2.
- The gateway needs `streamingEnabled` for the MCP route; check it does not disturb the existing routes.

## Phase 1 results (2026-11-24)

Deployed in `anguilla` as kustomize component `agents-nlweb`; `GET /ask` works on the shop's host.

- `src/nlweb`: image of the reference server at commit `b423f15`, with build-time config edits (`configure.py`) and
  the catalog loader (`load_catalog.py`). The catalog comes from the stock service's `products.json`.
- `src/llmmeter`: the only holder of the LLM key. It forwards to the provider, adds up cost from reported token
  usage, and answers 429 once `LLM_MONTHLY_BUDGET_USD` (200 by default) is spent in a calendar month. Spend is kept
  in `identity-redis`. `GET /meter/status` inside the cluster shows the month so far. NLWeb reaches it through
  `OPENAI_BASE_URL`, which the OpenAI client honours without any NLWeb change.
- `src/bff/ask.go`: forwards `/ask` to NLWeb, pinned to the shop's site and to the protocol's parameters.
- Gateway route `15-ask.json`: 20 calls a minute per client address.
- Measured: a query takes 3 to 8 seconds and 15 to 66 LLM calls, about $0.006 to $0.018. $200 is roughly
  11,000 to 33,000 queries a month.
- Through the gateway the answer arrives whole, not as a stream. Streaming needs `streamingEnabled` on the gateway;
  that is part of phase 3 (the chat box) and phase 2 (MCP).

## Phase 2 results (2026-11-24)

Deployed in `anguilla` as kustomize component `agents-mcp`; `/mcp` works on the shop's host.

- `src/agentservice`: the shop's MCP server (Streamable HTTP, one JSON answer per POST, protocol `2025-06-18` and
  `2025-11-25`). Tools: `search_products`, `get_product`, `view_cart`, `add_to_cart`, `remove_from_cart`,
  `checkout_link`. No tool pays or places an order.
- An agent's cart belongs to its MCP session (`Mcp-Session-Id`, two hours idle) and lives in the stock
  `cartservice` under an id of its own. Limits: 10 different products, 10 of each.
- Search goes to NLWeb and takes prices from the catalog; when NLWeb cannot answer, the catalog's keyword search
  is used and the result says so.
- `checkout_link` gives `https://<shop>/agent/cart/<code>`: one use, 30 minutes. The BFF shows the person what was
  prepared; on "Add to my cart" the items move into the person's own cart and the agent's cart is emptied.
- Gateway route `16-mcp.json`: `McpValidationFilter` (well-formed MCP, accepted origin), 120 calls a minute per
  client address. `streamingEnabled` is now on at the gateway (`admin.json`); the existing routes were unaffected.
- The gateway requires the `MCP-Protocol-Version` header after `initialize`, as the specification says. A client
  that leaves it out gets a 400.
- An order placed from a taken-over cart is marked "with an assistant" in the member's order history
  (`customerservice` order field `assisted`).
- The end-to-end test gained an agent-to-person journey (12 checks). Not covered: the "with an assistant" mark
  for a signed-in member, since the test's person pays as a guest.

## Phase 3 results (2026-11-24)

Deployed in `anguilla` with bff `cua-0.5.1`; every page of the shop has an "Ask the shop" panel.

- `src/bff/assistant.go`: serves the panel's script and stylesheet at `/bff/assets/` (embedded in the BFF, address
  versioned by content) and adds two tags before `</head>` of each HTML page the frontend renders. On whenever
  `NLWEB_ADDR` is set; `ASSISTANT_PANEL=off` turns it off. The frontend is untouched.
- `src/bff/assets/assistant.js`: asks `/ask` with `streaming=true` and draws product cards as results arrive, best
  score first. A card has the picture, name, price, NLWeb's reason for the match and an "Add to cart" button that is
  the frontend's own `POST /cart` form. The last three questions travel as `prev` so a follow-up can refer back.
  The conversation is kept in the tab's `sessionStorage`, so it survives moving between pages.
- Answer text is placed as text, never as markup, and only links and pictures on the shop's own origin are used.
- A 429 from the gateway's limit (20 a minute) or the spent LLM budget shows as a plain sentence.
- Verified in Chrome and by four new end-to-end checks.

Known limits:
- Prices on cards come from the vector store's copy of the catalog, in US dollars, whatever currency the shopper
  chose. The cart shows the real price.
- Follow-ups depend on NLWeb's rewriting of the question and vary: "and something to wear with them" after a
  sunglasses question gave watch, loafers and tank top in one run and sunglasses again in another.
- The stock frontend's bootstrap script logs a jQuery error on every page; it predates this work.

## Deferred

- Agent identity: delegated OAuth through `McpProtectionFilter` so an agent can act for a signed-in member
  (rewards, saved address), and Web Bot Auth to recognise agent software.
- Agent checkout and payment: ACP, UCP, AP2.
- A2A, once NLWeb supports it.

## Risks

- NLWeb is proof-of-concept code with no releases: pin a commit, build our own image, expect to patch.
- LLM cost and latency per query: cap calls per client at the gateway, use NLWeb's `list` mode by default.
- WebMCP is an origin trial with a moving API: feature-detect, and the shop must work without it.
- Rewriting pages in the BFF: keep it to one insertion before `</head>`; fall back to template edits.
- Product text reaches an LLM: treat catalog content as data, never as instructions; tools cannot pay.
- Anonymous agents can fill carts at will: short-lived agent sessions, a cap on cart size, one-time hand-off codes.

## Open items for the owner

1. Which LLM provider and key for NLWeb, and which embedding provider. NLWeb supports OpenAI, Anthropic, Gemini,
   DeepSeek, Hugging Face and Ollama for LLMs; Anthropic has no embedding model, so a second provider (or a local
   model through Ollama) is needed for embeddings if Anthropic is the LLM.
2. A monthly spend ceiling for the demo's LLM calls.
3. Whether the NLWeb image may be public on GHCR like the others.
