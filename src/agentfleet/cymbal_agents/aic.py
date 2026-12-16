"""Token exchange in AIC (RFC 8693), for the concierge and the account MCP server."""

import hashlib
import logging
import time
from collections.abc import Awaitable, Callable

import httpx

log = logging.getLogger(__name__)

TOKEN_EXCHANGE = "urn:ietf:params:oauth:grant-type:token-exchange"
ACCESS_TOKEN_TYPE = "urn:ietf:params:oauth:token-type:access_token"


class ExchangeRefused(Exception):
    pass


class Exchanger:
    """Swaps a client's access token for a narrower one, for the next hop (RFC 8693).

    The concierge and the specialists are AI agents in AIC. AIC lets one exchange only what its privileges allow: an
    audience (a resource application), scopes, and the clients it may act for (group cymbal-clients). The new token
    keeps the client as its subject, has no scope the client didn't approve, and adds the agent to its act claim.
    The account MCP server is an ordinary OAuth client; AIC lets it exchange only tokens whose may_act names it, for
    the client's own IDM token.
    """

    def __init__(self, token_url: str, client_id: str, client_secret: str, http: httpx.AsyncClient):
        self.token_url = token_url
        self.auth = (client_id, client_secret)
        self.http = http
        self.cache: dict[str, tuple[str, float]] = {}
        self.last_cached = False

    async def _post(self, form: dict[str, str]) -> dict:
        r = await self.http.post(self.token_url, data=form, auth=self.auth, timeout=15)
        body = r.json() if r.headers.get("content-type", "").startswith("application/json") else {}
        if r.status_code != 200:
            raise ExchangeRefused(f"HTTP {r.status_code} {body.get('error', '')}: {body.get('error_description', '')}")
        return body

    async def exchange(self, subject_token: str, audience: str | None, scopes: list[str]) -> str:
        key = hashlib.sha256(f"{subject_token}\x00{audience or ''}\x00{' '.join(sorted(scopes))}".encode()).hexdigest()
        hit = self.cache.get(key)
        if hit and hit[1] > time.time() + 30:
            self.last_cached = True
            return hit[0]
        self.last_cached = False
        form = {
            "grant_type": TOKEN_EXCHANGE,
            "subject_token": subject_token, "subject_token_type": ACCESS_TOKEN_TYPE,
            "requested_token_type": ACCESS_TOKEN_TYPE, "scope": " ".join(sorted(scopes)),
        }
        if audience:
            form["audience"] = audience
        body = await self._post(form)
        token = body["access_token"]
        self.cache[key] = (token, time.time() + int(body.get("expires_in", 300)))
        if len(self.cache) > 1000:
            now = time.time()
            self.cache = {k: v for k, v in self.cache.items() if v[1] > now}
        return token


def llm_token(exchanger: "Exchanger | None", raw: str, scopes, audience: str, own: Callable[[], str],
              by: str) -> Callable[[], Awaitable[str]]:
    """The token for an agent's calls through the LLM gateway, asked for once per call: the client's token (raw,
    already verified) exchanged for the agent's LLM resource, with the client's scopes that resource takes; or, signed
    out, when the client approved none of them, or the exchange fails, the agent's own token (own)."""
    from . import trace

    async def token() -> str:
        if not raw or not exchanger or not scopes:
            return own()
        try:
            out = await exchanger.exchange(raw, audience, sorted(scopes))
        except ExchangeRefused as e:
            log.error("%s: token exchange for the LLM gateway refused: %s", by, e)
            trace.emit("exchange", by=by, audience=audience, scope=" ".join(sorted(scopes)), error=str(e))
            return own()
        if not getattr(exchanger, "last_cached", False):
            trace.emit("exchange", by=by, audience=audience, scope=" ".join(sorted(scopes)), cached=False,
                       purpose="llm", token=trace.claims(out))
        return out

    return token
