"""Settings, all from the environment. See docs/agent-fleet.md for what each one is."""

import os


def env(name: str, default: str | None = None) -> str:
    value = os.environ.get(name, default)
    if value is None or value == "":
        raise SystemExit(f"{name} is not set")
    return value


def optional(name: str) -> str:
    return os.environ.get(name, "")


# The audiences of the tokens each hop accepts: the client IDs of its resource application in AIC, which the AI
# agents' privileges name. A specialist's token is for that specialist; an MCP server's token is for that server.
ACCOUNT_AGENT_AUDIENCE = "cymbal-account-agent-rs"
TRADING_AGENT_AUDIENCE = "cymbal-trading-agent-rs"
ACCOUNT_AUDIENCE = "cymbal-mcp-account-rs"
INVEST_AUDIENCE = "cymbal-mcp-invest-rs"

# The token endpoint, under AIC_AM_URL.
TOKEN_PATH = "/oauth2/realms/root/realms/alpha/access_token"

# What each MCP server's tools may need, as the scopes the client approved for their personal agent.
SCOPE_PROFILE_READ = "profile:read"
SCOPE_CONTACT_WRITE = "contact:write"
SCOPE_ORDERS_WRITE = "orders:write"

# The model every agent in the fleet runs on.
MODEL = "claude-opus-5-5"

# The Privilege gateway's base URL, for the agents' calls to Claude; empty: they call Anthropic directly. Through it,
# a signed-in agent sends the client's token, exchanged in AIC for the agent's LLM resource with the client's scopes
# (the gateway attributes the call to the client), and a signed-out one its own workload token.
LLM_GATEWAY_URL = optional("LLM_GATEWAY_URL")
CONCIERGE_LLM_AUDIENCE = "cymbal-concierge-llm-rs"
ACCOUNT_AGENT_LLM_AUDIENCE = "cymbal-account-agent-llm-rs"
TRADING_AGENT_LLM_AUDIENCE = "cymbal-trading-agent-llm-rs"

# Each agent's own Kubernetes token for the Privilege gateway, sent when it has no client's token, and the cluster
# that issues those tokens. Both empty when the fleet doesn't sit behind the gateway.
WORKLOAD_TOKEN_FILE = optional("WORKLOAD_TOKEN_FILE")
WORKLOAD_ISSUER = optional("WORKLOAD_ISSUER")
