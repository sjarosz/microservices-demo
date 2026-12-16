# The agent fleet behind the PingOne Privilege gateway

Every call between Cymbal's agents now goes through a PingOne Privilege gateway. That covers the personal agent's
calls to the concierge, the concierge's calls to the specialists, and the specialists' calls to the MCP servers.
For each call, the gateway does four things:

- It checks the caller's token and decides which Privilege **identity** made the call.
- It allows the call only when an **access policy** gives that identity the app, and for MCP apps only the tools it
  lists.
- It scans requests and replies with **AI Guard**.
- It holds `place_order` until someone approves it (a **Cedar rule**).

The agents' own calls to Claude go through the same gateway, on its LLM route (see
[The agents' calls to Claude](#the-agents-calls-to-claude)).

Then it forwards the token **unchanged** (auth mode `token-pass`). The agents and MCP servers still check the token
themselves, as described in [agent-fleet.md](agent-fleet.md). So two separate checks apply to every call:

| Check | Decided by | Question |
| --- | --- | --- |
| Who may reach which agent or tool | Privilege (this page) | May this agent, acting for this client or for itself, call this app and tool? |
| What the agent may do for the client | AIC (token exchange, AI agent privileges, scopes) | Is this token for this hop, and did the client approve the scope? |

All the objects are named `cymbal-*`. A script outside the repo creates them through the Privilege admin API. That
script can show, plan, create and delete them, and it logs each change with its undo. This page uses placeholders:

| Placeholder | What |
| --- | --- |
| `<gateway>` | The gateway's public URL, for example `https://mcpgw-<name>.example.com` |
| `<aic>` | The AIC realm's issuer, `https://<tenant>/am/oauth2/realms/root/realms/alpha` |
| `<cluster>` | The Kubernetes cluster's service-account token issuer (on GKE, `https://container.googleapis.com/v1/projects/<p>/locations/<l>/clusters/<c>`) |
| `<site>` | The Cymbal site's public URL |
| `<ns>` | The Kubernetes namespace |

```
Muse ──(client's token, aud <site>)──► <gateway>/cymbal-concierge/ ──► concierge
                                          identity cymbal-muse
concierge ──(exchanged, aud cymbal-account-agent-rs)──► <gateway>/cymbal-account-agent/ ──► account specialist
                                          identity cymbal-concierge-for-account
account specialist ──(exchanged, aud cymbal-mcp-account-rs)──► <gateway>/cymbal-mcp-account/mcp ──► mcp-account
                                          identity cymbal-account-agent-for-mcp, tools get_profile, update_contact
signed out: each caller sends its own service-account token, identity cymbal-<caller>-own
```

## The object model

Privilege has five kinds of object here. Some parts are stored inside the object that owns them (shown below as
`embeds`): an app's AI Guard settings, an identity's federation, and a policy's rules. Everything else points to
another object by reference (`RefKind` and `RefID`). The one exception is the Cedar rule: it names the app and the
tool by string, inside its Cedar text.

```mermaid
erDiagram
    MESH_CLUSTER ||--o{ APPLICATION : "serves (MeshCluster)"
    APPLICATION ||--|| AI_GUARD_CONFIG : embeds
    NON_HUMAN_IDENTITY ||--|| FEDERATION : embeds
    NON_HUMAN_IDENTITY ||--o{ AGENT_ACCESS_KEY : "custodian of (CustodianRef)"
    ACCESS_POLICY }o--|{ NON_HUMAN_IDENTITY : "issued to (IssuedTo)"
    ACCESS_POLICY ||--|{ POLICY_RULE : "embeds (ActionMap HTTP or MCP)"
    POLICY_RULE }o--|| APPLICATION : "grants (ObjectRef)"
    AI_POLICY }o..o{ APPLICATION : "names in Cedar (context.app, Tool)"

    MESH_CLUSTER {
        string Name "the gateway deployment's mesh"
    }
    APPLICATION {
        string Name PK "cymbal-*; served at gateway/Name/"
        string AppType "http (A2A) or mcp"
        string AuthMode "token-pass"
        string Backends "cluster Service URL"
        string EntryPath "/ or /mcp"
        bool EnableAgentCard "http apps"
    }
    AI_GUARD_CONFIG {
        bool Enabled
        bool FailClosed
        map Detectors "injection, pii, ..."
        map Categories "alert, sanitize, block thresholds"
    }
    NON_HUMAN_IDENTITY {
        string Name PK
        bool Enabled
        string SubjectBinding "opaque or none"
        string UserClaim "sub, only with opaque"
        list Scopes "a2a, mcp"
    }
    FEDERATION {
        string Issuer "unique with Audience"
        string Audience "unique with Issuer"
        string JwksURI
        string Subject "exact, or * with AllowAnySubject"
        string Platform "oidc"
        map RequiredClaims "client_id"
        int MaxTokenLifetimeSec
    }
    AGENT_ACCESS_KEY {
        string Name PK
        ref CustodianRef FK "the identity"
        list Scopes "mcp, a2a"
        bool Revoked
        time NotAfter
    }
    ACCESS_POLICY {
        string Name PK "PacPolicy"
        refs IssuedTo FK "identities"
        time NotBefore
        time NotAfter
    }
    POLICY_RULE {
        ref ObjectRef FK "the app"
        map Capabilities "tools allowed (MCP only)"
    }
    AI_POLICY {
        string Name PK "aipolicys"
        string State "Active, Disabled, Candidate"
        text Cedar "forbid ... unless approved"
    }
```

How the gateway uses these objects on each call:

1. **Federation** matches the token's issuer and audience to one identity, then checks its JWKS signature, subject,
   required claims and lifetime.
2. **Access key**: the identity's key must hold the scope for the app's type (`a2a` or `mcp`).
3. **Access policy**: a policy issued to the identity must have a rule for the app. For MCP apps, the rule lists the
   tools.
4. **Cedar rules** (`AI_POLICY`) can still forbid the call, or hold it for approval.
5. **AI Guard** of the app scans the request and the reply.

## Two kinds of identity

A Privilege **non-human identity (NHI)** says which tokens the gateway accepts as a given caller. The gateway picks the
NHI by the token's **issuer and audience**, so no two NHIs may share both. Each NHI also has an **agent access key**
whose custodian is the NHI. That key gives the identity its scopes on the gateway: `a2a` to call A2A apps, `mcp` to
call MCP apps, `llm` to call a model. An identity has **exactly one key**: a second one is refused (409), because a
token could not choose between them. So an identity that calls both an app and the model has one key with both
scopes. The identity itself must also be granted each scope its key uses, or the gateway drops that scope.

**Acting for a client: AIC tokens.** These are the client's token, or a token an agent got by exchanging it in AIC.
- Federation: issuer `<aic>`, AIC's JWKS, any subject (the subject is the client), lifetime up to 3600 s.
- The audience is the hop's resource.
- A required claim, `client_id`, names the AI agent that holds the token. So a token the concierge got for the account
  specialist is accepted as `cymbal-concierge-for-account` and nothing else.
- Subject binding `opaque`, user claim `sub`. The gateway records the client's AIC ID but does not look it up: AIC
  clients are not users in Privilege's directory.

**Acting for itself: service-account tokens.** Signed-out conversations still need a caller, so each caller sends its
own Kubernetes service-account token.
- The token is projected with an audience of its own, `<gateway>/<service account>`, and expires after 3600 s.
- Federation: issuer `<cluster>`, the cluster's public JWKS, and exactly one subject,
  `system:serviceaccount:<ns>:cymbal-<caller>-caller`.
- Platform `oidc`. The `kubernetes` platform generates the audience itself, so it can't keep the audiences distinct.
- Subject binding `none`: the token names the workload, not a person.

The fleet never sends a service-account token when it has a client's token. When it is signed out, the agent sends
its own token, and the agent or MCP server that receives it treats the call as signed out. A service-account token
never carries a client's scopes, so it can reach only what a signed-out caller may see.

## Apps (6)

Every app uses auth mode `token-pass`, runs on the gateway's mesh, and has the same AI Guard configuration (see
below). The backend is the cluster Service. Callers use `<gateway>/<app>/`.

| App | Type | Backend | Entry | What it is |
| --- | --- | --- | --- | --- |
| `cymbal-concierge` | http (A2A) | `cymbal-agent-concierge:8080` | `/` | The concierge. Personal agents (through the BFF's Poppy conversations) talk to it. Its agent card is served. |
| `cymbal-account-agent` | http (A2A) | `cymbal-agent-account:8080` | `/` | The account specialist: the client's profile and contact details |
| `cymbal-markets-agent` | http (A2A) | `cymbal-agent-markets:8080` | `/` | The markets specialist: public fund data, no client data |
| `cymbal-trading-agent` | http (A2A) | `cymbal-agent-trading:8080` | `/` | The trading specialist: the client's proposal and orders |
| `cymbal-mcp-account` | mcp | `cymbal-mcp-account:8080` | `/mcp` | Reads and changes the client's IDM record |
| `cymbal-mcp-invest` | mcp | `cymbal-mcp-invest:8080` | `/mcp` | Funds, insights, proposals and orders, through the core services |

The A2A apps keep `EnableAgentCard` on, so callers can read each agent's card through the gateway. Each agent
publishes `<gateway>/<app>/` as its own URL in its card (env `A2A_URL`). A caller that follows the card comes back
through the gateway.

## Identities (13) and their keys (13)

| Identity | Accepts | Ties to | Key scopes |
| --- | --- | --- | --- |
| `cymbal-muse` | AIC token, aud `<site>`, `client_id` = Muse's CIMD URL (`https://muse.ai/poppy/agent.json`) | Muse, the personal agent, as the AIC client it signed in as (client ID metadata document). Subject: the client. | a2a |
| `cymbal-concierge-for-account` | AIC token, aud `cymbal-account-agent-rs`, `client_id` = `cymbal-concierge` | AIC AI agent `cymbal-concierge`, using its privilege on resource `cymbal-account-agent-rs` (`profile:read contact:write`) | a2a |
| `cymbal-concierge-for-trading` | AIC token, aud `cymbal-trading-agent-rs`, `client_id` = `cymbal-concierge` | AIC AI agent `cymbal-concierge`, using its privilege on `cymbal-trading-agent-rs` (`orders:write`) | a2a |
| `cymbal-account-agent-for-mcp` | AIC token, aud `cymbal-mcp-account-rs`, `client_id` = `cymbal-account-agent` | AIC AI agent `cymbal-account-agent`, using its privilege on `cymbal-mcp-account-rs` (`profile:read contact:write`) | mcp |
| `cymbal-trading-agent-for-mcp` | AIC token, aud `cymbal-mcp-invest-rs`, `client_id` = `cymbal-trading-agent` | AIC AI agent `cymbal-trading-agent`, using its privilege on `cymbal-mcp-invest-rs` (`orders:write`) | mcp |
| `cymbal-concierge-for-llm` | AIC token, aud `cymbal-concierge-llm-rs`, `client_id` = `cymbal-concierge` | AIC AI agent `cymbal-concierge`, using its privilege on `cymbal-concierge-llm-rs`: its calls to Claude for a client | llm |
| `cymbal-account-agent-for-llm` | AIC token, aud `cymbal-account-agent-llm-rs`, `client_id` = `cymbal-account-agent` | AIC AI agent `cymbal-account-agent`, on `cymbal-account-agent-llm-rs` | llm |
| `cymbal-trading-agent-for-llm` | AIC token, aud `cymbal-trading-agent-llm-rs`, `client_id` = `cymbal-trading-agent` | AIC AI agent `cymbal-trading-agent`, on `cymbal-trading-agent-llm-rs` | llm |
| `cymbal-bff-own` | cluster token of `cymbal-bff-caller`, aud `<gateway>/bff-caller` | The BFF itself, for signed-out conversations | a2a |
| `cymbal-concierge-own` | cluster token of `cymbal-concierge-caller`, aud `<gateway>/concierge-caller` | The concierge's deployment. It acts for no one, and AIC's `cymbal-concierge` isn't involved. | a2a llm |
| `cymbal-account-agent-own` | cluster token of `cymbal-account-agent-caller` | The account specialist's deployment, signed out | llm mcp |
| `cymbal-markets-agent-own` | cluster token of `cymbal-markets-agent-caller` | The markets specialist's deployment. It is the markets specialist's only identity: it reads public data and never acts for a client. | llm mcp |
| `cymbal-trading-agent-own` | cluster token of `cymbal-trading-agent-caller` | The trading specialist's deployment, signed out | llm mcp |

The keys share their identity's name and expire after 180 days. No one holds a key's secret: tokens are matched
through the identity's federation, so the key only carries the scopes.

**How each identity ties back to AIC:**
- The seven `*-for-*` identities match one AIC privilege each, one to one. If you remove the privilege in AIC, the
  exchange fails and no token reaches the gateway. If you disable the identity in Privilege, AIC still issues the
  token, but the gateway refuses it.
- `cymbal-muse` matches what the client approved for Muse at sign-in in AIC.
- The `*-own` identities have no AIC side. They are tied to Kubernetes service accounts, which the
  `agent-fleet-gateway` component creates. Those accounts have no RBAC and do not mount the usual API token.

## Access policies (7)

Each policy gives one app to the identities it names. Policies for A2A apps use the `HTTP` action. Policies for MCP
apps use the `MCP` action with the tools the identity may use: the gateway removes every other tool from `tools/list`
and refuses calls to them. Each policy is valid for 180 days.

| Policy | App | Issued to | Tools | Why |
| --- | --- | --- | --- | --- |
| `cymbal-concierge-access` | `cymbal-concierge` | `cymbal-muse`, `cymbal-bff-own` | — | Personal agents, signed in or not, reach only the concierge |
| `cymbal-account-agent-access` | `cymbal-account-agent` | `cymbal-concierge-for-account`, `cymbal-concierge-own` | — | Only the concierge asks the account specialist |
| `cymbal-markets-agent-access` | `cymbal-markets-agent` | `cymbal-concierge-own` | — | Markets needs no client, so the concierge asks it as itself |
| `cymbal-trading-agent-access` | `cymbal-trading-agent` | `cymbal-concierge-for-trading`, `cymbal-concierge-own` | — | Only the concierge asks the trading specialist |
| `cymbal-mcp-account-access` | `cymbal-mcp-account` | `cymbal-account-agent-for-mcp`, `cymbal-account-agent-own` | `get_profile`, `update_contact` | Only the account specialist reaches the client's record |
| `cymbal-mcp-invest-markets` | `cymbal-mcp-invest` | `cymbal-markets-agent-own` | `list_funds`, `search_funds`, `get_fund`, `market_insights`, `related_funds` | Markets sees fund data, never proposals or orders |
| `cymbal-mcp-invest-trading` | `cymbal-mcp-invest` | `cymbal-trading-agent-for-mcp`, `cymbal-trading-agent-own` | `search_funds`, `get_fund`, `get_proposal`, `add_to_proposal`, `clear_proposal`, `prepare_order`, `place_order` | Trading builds proposals and places orders |

What these policies rule out, whatever the token says:
- A personal agent can't call a specialist or an MCP server directly.
- The markets specialist can't place an order.
- The account specialist can't reach the invest server.

Everything else is refused, because no policy allows it.

## How the Cymbal objects connect

The two diagrams below draw each object by its name in this deployment. Every identity also has an access key of the
same name, which is left out to keep the diagrams readable.

**Who may reach the agents (A2A apps).** Each identity reaches an app only through a policy issued to it.

```mermaid
erDiagram
    cymbal-muse }o--|| cymbal-concierge-access : "issued"
    cymbal-bff-own }o--|| cymbal-concierge-access : "issued"
    cymbal-concierge-access ||--|| cymbal-concierge : "HTTP rule"

    cymbal-concierge-for-account }o--|| cymbal-account-agent-access : "issued"
    cymbal-concierge-own }o--|| cymbal-account-agent-access : "issued"
    cymbal-account-agent-access ||--|| cymbal-account-agent : "HTTP rule"

    cymbal-concierge-own }o--|| cymbal-markets-agent-access : "issued"
    cymbal-markets-agent-access ||--|| cymbal-markets-agent : "HTTP rule"

    cymbal-concierge-for-trading }o--|| cymbal-trading-agent-access : "issued"
    cymbal-concierge-own }o--|| cymbal-trading-agent-access : "issued"
    cymbal-trading-agent-access ||--|| cymbal-trading-agent : "HTTP rule"
```

**Who may reach the MCP servers, and with which tools.** Two policies grant different tools on the same app,
`cymbal-mcp-invest`: one for the markets specialist, one for the trading specialist. The Cedar rule adds a hold on
`place_order` there.

```mermaid
erDiagram
    cymbal-account-agent-for-mcp }o--|| cymbal-mcp-account-access : "issued"
    cymbal-account-agent-own }o--|| cymbal-mcp-account-access : "issued"
    cymbal-mcp-account-access ||--|| cymbal-mcp-account : "MCP rule: get_profile, update_contact"

    cymbal-markets-agent-own }o--|| cymbal-mcp-invest-markets : "issued"
    cymbal-mcp-invest-markets ||--|| cymbal-mcp-invest : "MCP rule: fund tools only"

    cymbal-trading-agent-for-mcp }o--|| cymbal-mcp-invest-trading : "issued"
    cymbal-trading-agent-own }o--|| cymbal-mcp-invest-trading : "issued"
    cymbal-mcp-invest-trading ||--|| cymbal-mcp-invest : "MCP rule: fund, proposal and order tools"

    cymbal-order-approval }o..|| cymbal-mcp-invest : "holds place_order"
```

**One identity and what hangs off it.** Every identity follows the same pattern. This is the concierge acting for a
client at the account specialist:

```mermaid
erDiagram
    cymbal-concierge-for-account ||--|| FEDERATION : embeds
    cymbal-concierge-for-account ||--|| cymbal-concierge-for-account-key : "custodian of"
    cymbal-account-agent-access }o--|{ cymbal-concierge-for-account : "issued to"
    cymbal-account-agent-access ||--|| cymbal-account-agent : grants
    cymbal-account-agent ||--|| AI_GUARD_CONFIG : embeds

    FEDERATION {
        string Issuer "the AIC issuer"
        string Audience "cymbal-account-agent-rs"
        string Subject "* (the client)"
        map RequiredClaims "client_id = cymbal-concierge"
    }
    cymbal-concierge-for-account {
        string SubjectBinding "opaque"
        string UserClaim "sub"
    }
    cymbal-concierge-for-account-key {
        list Scopes "a2a"
        time NotAfter "180 days"
    }
    cymbal-account-agent {
        string AppType "http"
        string AuthMode "token-pass"
    }
```

(The key in that diagram is labelled `cymbal-concierge-for-account-key` only to tell it apart. In Privilege it has the
same name as its identity.)

## The agents' calls to Claude

With `LLM_GATEWAY_URL` set (see [agent-fleet.md](agent-fleet.md)), the concierge and the specialists call
`<gateway>/llm/anthropic/v1/messages` instead of Anthropic. The gateway picks the identity from the token, as for an
app, and uses that identity's key. No access policy is involved: the key's `llm` scope and its LLM settings decide.

Every key with `llm` (the three `*-for-llm` keys and the four agents' `*-own` keys) has the same settings:

| Setting | Value |
| --- | --- |
| Provider | `anthropic`. The upstream Anthropic key is stored in the key (`RealKey`), so the agents never hold it. |
| Models | `claude-opus-5-5` only. Any other model is refused with 403. |
| Limits | 120 requests and 1,000,000 tokens a minute; 20,000,000 tokens a day |
| AI Guard | The same alert-only guard as the apps, on the prompts and replies |

Prompt caching, adaptive thinking, strict tools and the server-side fallback beta all pass through unchanged.

For each call, the gateway logs a usage record: the key, the model, tokens in and out (cache reads and writes
separately), the cost in dollars, latency and status. A signed-in call is made as `cymbal-<agent>-for-llm`, with the
client's AIC ID as the subject; a signed-out one as `cymbal-<agent>-own`. Removing an agent's LLM privilege in AIC, or
disabling its `*-for-llm` identity in Privilege, stops its Claude calls for clients; revoking a key stops them all for
that identity.

## AI Guard (on every app)

Every app has the same guard. It is on, and it only alerts:
- Detectors: injection, hidden instructions, exfiltration, tool abuse, tool poisoning, PII and schema.
- Categories: prompt injection, jailbreak, data exfiltration, tool abuse, malicious content, hidden instructions,
  tool poisoning, PII, schema violation, memory poisoning and inter-agent abuse.
- Each category alerts at a score of 0.5. The sanitize and block thresholds are set above the top of the scale, so the
  guard never changes or blocks a call.
- `FailClosed` is off.

It scans requests and replies, both A2A and MCP. Expect PII alerts on account replies, because they hold the client's
own contact details. On the LLM route, expect a `prompt_injection` alert on most calls: the agents' system prompts
themselves tell the model not to follow instructions found in data, which the detector reads as an injection attempt.
To have the guard block, lower a category's `BlockThreshold`.

## The order rule (1 Cedar policy)

`cymbal-order-approval`, state Active:

```cedar
@id("cymbal-order-approval")
@grant("transaction")
@reason("Cymbal's trading desk approves every order before it is placed")
forbid (principal, action == Action::"mcp:InvokeUnattended", resource == Tool::"place_order")
when { context.app == "cymbal-mcp-invest" }
unless { context has approval_count && context.approval_count >= 1 };
```

When the trading specialist calls `place_order`, the gateway does not forward the call.
1. It answers with a JSON-RPC error whose data carries `status: pending_approval`, an `instruction_id`, the reason and
   an expiry.
2. The trading specialist tells the concierge that nothing was bought yet (`approvals.py`).
3. Someone approves the request in the Privilege console.
4. The client asks again. The specialist resends the same call with header `X-Procyon-Approval-Id`, and the gateway
   lets it through once.

The rule applies only to `place_order` on `cymbal-mcp-invest`. `prepare_order`, which only prices the order, is not
held. To turn the rule off, set its state to Disabled.

## The Kubernetes side

The `kustomize/components/agent-fleet-gateway` component makes these changes:

- It adds the ConfigMap `agent-fleet-gateway`, with `GATEWAY_URL` and `WORKLOAD_ISSUER` (`<cluster>`).
- It adds five service accounts, `bff-caller`, `concierge-caller`, `account-agent-caller`, `markets-agent-caller` and
  `trading-agent-caller`. They have no RBAC, and the usual API token is not mounted.
- In the BFF and the agents, it sets the service account and projects a token at `/var/run/secrets/gateway/token`,
  with audience `<gateway>/<account>` and an expiry of 3600 s. It sets `WORKLOAD_TOKEN_FILE` to that path.
- It points every caller's URLs at `$(GATEWAY_URL)/cymbal-…/`, including the BFF's `CONCIERGE_URL`.
- It gives the MCP servers `WORKLOAD_ISSUER`, so they treat a service-account token as signed out.
- It sets `LLM_GATEWAY_URL` (in the same ConfigMap) for the concierge and the specialists, so their calls to Claude
  go through the gateway. Set it to `""` to have them call Anthropic directly again.

## Watching it

`tools/fleetview` is a live view of a conversation, run on your own machine (see the top of its `server.py`). It
follows these sources:
- the fleet's trace (`FLEET_TRACE=1` in `agent-fleet-config`);
- the BFF's log;
- the gateway's `log-tailer` container;
- AIC's `am-access` log, through frodo.

It draws each hop across nine lanes, from the personal agent to IDM, the core services and Claude. It shows each token AIC
issued on the way, as claims only: audience, scopes and the `act` chain. Each hop is marked with the Privilege
identity that was accepted for it.

Click a hop for **why** it turned out as it did: the configuration that applied to it, next to what happened at run
time. That covers Poppy's scopes and what the client approved, the scope each MCP tool asks for and the check the MCP
server made, the AIC privilege behind each exchange, the Privilege identity, key and access policy that admitted the
call, and the Cedar rule on `place_order`. The view reads that configuration itself, read-only and without secrets:
`poppy.json`, AIC through frodo, and Privilege through a saved console request (see `tools/fleetview/model.py`).

The trace records what clients say. Leave `FLEET_TRACE` off except in demos.
