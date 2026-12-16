# The agent fleet

Branch `cymbal-poppy`. A client's personal agent, such as Muse, talks with Cymbal's concierge. The concierge is an
AI agent that asks three specialists, each an AI agent, which use two MCP servers. Every agent runs on Claude
(`claude-opus-5-5`) through the Anthropic API. Every hop that touches the client's data uses a token from AIC, made
for that hop only. The fleet changes no core service: it calls them over gRPC, as the frontend does.

The code is in `src/agentfleet`, one image with six roles. The Kubernetes manifests are in
`kustomize/components/agent-fleet`.

## Who does what

```
Muse ──Poppy──> BFF /poppy/conversations ──A2A──> concierge
                                                    ├──A2A──> account specialist ──MCP──> account MCP server ──> IDM
                                                    ├──A2A──> markets specialist ──MCP──> invest MCP server ──> core services
                                                    └──A2A──> trading specialist ──MCP──> invest MCP server ──> core services
```

| Role | What it does | Tools |
|---|---|---|
| `concierge` | Talks with the personal agent, remembers the conversation, asks the specialists | the three specialists |
| `account` | The client's profile and contact details | `get_profile`, `update_contact` |
| `markets` | Cymbal's funds and market insights; needs no sign-in | `list_funds`, `search_funds`, `get_fund`, `market_insights`, `related_funds` |
| `trading` | The client's proposal, and orders they confirm | `get_proposal`, `add_to_proposal`, `clear_proposal`, `prepare_order`, `place_order` |
| `mcp-account` | Reads and changes the client's own record in IDM | |
| `mcp-invest` | Funds, insights, proposals and orders, through the core services | |

| Scope | What it allows |
|---|---|
| `profile:read` | Read the client's name, email, phone and postal address |
| `contact:write` | Change the client's email or phone |
| `orders:write` | Build the client's proposal and place orders they confirm |

An order takes two steps. `prepare_order` returns a summary and a confirmation code. The trading specialist places
the order with `place_order` only after the client has confirmed that summary in the conversation.

## How a token travels

1. Muse signs the client in through the BFF, as before. AIC issues the token, for Cymbal's site (`aud` = `<site>`),
   with the scopes the client approved.
2. The BFF hands each message, with that token, to the concierge.
3. The concierge checks that the token is for the site. Then, as the AI agent `cymbal-concierge`, it exchanges the
   token in AIC (RFC 8693) for one for the specialist it is about to ask. That token's audience is
   `cymbal-account-agent-rs` or `cymbal-trading-agent-rs`, and its scopes are only those that specialist needs.
   The markets specialist gets no token.
4. The specialist checks that the token is for itself. Then, as its own AI agent, it exchanges the token again, for
   one for its MCP server (`cymbal-mcp-account-rs` or `cymbal-mcp-invest-rs`).
5. The MCP server checks the token's audience and scopes, and acts for the token's subject, the client. The account
   MCP server, an ordinary OAuth client, exchanges the token once more for the client's own IDM token, and reads or
   patches only that client's record.

Each exchanged token carries `act`, so every hop knows which agent asked. The MCP servers log the client and the
agent, never what was read or changed.

**AIC decides what an agent may do.** The concierge and the specialists are AI agents in AIC, not ordinary clients.
An agent can exchange a token only where it has a privilege, and only for the clients in the group the privilege
names. The privilege lists the resource and the scopes allowed there. Each agent's exchanges also keep their scopes
within the client's own token, so an agent never gets more than the client approved.

**When the client has to approve more,** the MCP tool fails with `SIGN_IN_REQUIRED scope=<scope>`. The specialist
reports that to the concierge as auth-required. The concierge ends its turn, naming the scopes, and the BFF turns
that into a Poppy authorization event and a `WWW-Authenticate` challenge. Muse signs the client in again for the new
scope, and the conversation goes on.

## Set up in AIC

In the alpha realm:

1. **Resource applications.** For each of `cymbal-account-agent-rs`, `cymbal-trading-agent-rs`,
   `cymbal-mcp-account-rs` and `cymbal-mcp-invest-rs`, add an OAuth2 client and a "service" application whose
   OIDC client is that client.
   - `cymbal-mcp-account-rs` also needs a secret, the token-exchange grant and the scope `fr:idm:*`, so it can
     exchange for the client's IDM token.
2. **AI agents.** Add `cymbal-concierge`, `cymbal-account-agent`, `cymbal-markets-agent` and `cymbal-trading-agent`.
   Each one needs:
   - only the token-exchange grant;
   - audience parameters accepted, and its allowed audiences: the concierge names the two specialists' resources,
     and each specialist names its MCP server;
   - exchanged scopes kept within the subject token's scopes;
   - the access token script from step 4.
3. **Who and what.**
   - Add a group, `cymbal-clients`, with the clients who may use the fleet.
   - Add one privilege per hop, each naming the agent, the resource application, the group and the scopes:

     | Agent | Resource | Scopes |
     |---|---|---|
     | concierge | `cymbal-account-agent-rs` | `profile:read contact:write` |
     | concierge | `cymbal-trading-agent-rs` | `orders:write` |
     | account specialist | `cymbal-mcp-account-rs` | `profile:read contact:write` |
     | trading specialist | `cymbal-mcp-invest-rs` | `orders:write` |

4. **The access token script.** Extend the script from [poppy.md](poppy.md):
   - Tokens of clients whose ID starts with `cymbal-` keep the audience AIC gives them.
   - When `cymbal-account-agent` exchanges for `cymbal-mcp-account-rs`, set
     `may_act` to `{"client_id": "cymbal-mcp-account-rs"}`, so the MCP server may exchange the token once more.
   - Every other token, from personal agents, gets `aud` = `<site>`.
5. **The CIMD profile** for personal agents also offers `orders:write`.
6. **For the agents' calls to Claude through the Privilege gateway** (optional, see below): one more resource
   application per signed-in agent, `cymbal-concierge-llm-rs` (`profile:read contact:write orders:write`),
   `cymbal-account-agent-llm-rs` (`profile:read contact:write`) and `cymbal-trading-agent-llm-rs` (`orders:write`). Add
   each to its agent's allowed audiences, with a privilege for `cymbal-clients` and those scopes.

## Run it

The six roles share the image `cymbal-investments/agentfleet`; the first argument picks the role. Each listens on
`PORT` (8080).

| Setting | Who needs it |
|---|---|
| `ANTHROPIC_API_KEY` | the concierge and the specialists, when they call Anthropic directly |
| `LLM_GATEWAY_URL` | the concierge and the specialists, to call Claude through the Privilege gateway instead (optional) |
| `AIC_ISSUER`, `AIC_AM_URL` | everyone who checks or exchanges tokens |
| `AIC_PLATFORM_URL` | `mcp-account`, for IDM |
| `SITE_URL` | the concierge: the audience of the personal agent's token |
| `CONCIERGE_CLIENT_ID`, `CONCIERGE_CLIENT_SECRET` | the concierge |
| `AGENT_CLIENT_ID`, `AGENT_CLIENT_SECRET` | the account and trading specialists |
| `ACCOUNT_MCP_CLIENT_ID`, `ACCOUNT_MCP_CLIENT_SECRET` | `mcp-account` |
| `ACCOUNT_AGENT_URL`, `MARKETS_AGENT_URL`, `TRADING_AGENT_URL` | the concierge: the specialists |
| `MCP_URL` | each specialist: its MCP server |
| `A2A_URL` | the concierge and each specialist: its own address, for its agent card |
| the core services' addresses, as for the frontend | `mcp-invest` |

In Kubernetes, add the component to a deployment that already has the BFF:

```yaml
components:
  - ../components/bff
  - ../components/agent-fleet
```

It reads the secrets from `agent-fleet-secrets` and `anthropic-api-key`, and sets `CONCIERGE_URL` for the BFF.
Create both secrets before you deploy. They are not in the repository.

Tests: `python -m pytest src/agentfleet/tests`.

## Known limits

- **The concierge keeps conversations in memory.** A restart loses the conversations in progress. The BFF still has
  them, but the concierge starts again without their history.
- **One replica per role.** The concierge's memory isn't shared, so it can't scale out yet.
- **Changing contact details needs `contact:write`.** A client who approved only `profile:read` is asked again.
- **The fleet calls the Anthropic API.** What the client says, and what the tools return, goes to Claude.

## Through the Privilege gateway

With the `agent-fleet-gateway` component, every hop above goes through a PingOne Privilege gateway. The gateway
decides which agent may reach which agent or tool, and holds orders for approval. AIC still decides what an agent may
do for the client. [privilege-gateway.md](privilege-gateway.md) describes each Privilege object and how it ties back
to AIC. `tools/fleetview` shows a conversation live, with each token issued along the way.

The agents' own calls to Claude can go through the same gateway (`LLM_GATEWAY_URL`), at `<gateway>/llm/anthropic`.
The gateway holds the Anthropic key, allows only `claude-opus-5-5`, sets rate and token limits, and records each
call's tokens and cost against the identity that made it. The agents send no Anthropic key, only a token:
- signed in, the client's token exchanged in AIC for the agent's LLM resource (`cymbal-<agent>-llm-rs`), with the
  client's scopes that resource takes, so the call is made for that client;
- signed out, and always for the markets specialist, the agent's own service-account token.

The token is fetched for each call to Claude, since exchanged tokens last five minutes. Without `LLM_GATEWAY_URL`,
the agents call Anthropic directly with `ANTHROPIC_API_KEY`.
