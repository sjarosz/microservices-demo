"""Token exchange in AIC (RFC 8693), for the concierge and the account MCP server."""

import hashlib
import logging
import time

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
