"""Step-up: a personal agent's high-risk action waits for the client's approval on their phone.

Signing in for an agent takes only a password. A high-risk action (a new email or phone, an order) asks again, on the
client's phone, at the moment it runs, with AIC's back-channel transactions:

1. The MCP server, as its own OAuth client (scope back_channel_authentication), starts a transaction for the client
   the token names, on the journey for that kind of action (Cymbal-StepUp-Contact, Cymbal-StepUp-Order).
2. It runs the transaction's journey itself, with no session and no browser: the journey finds the client and pushes
   the request to the phone they set up. While the push waits, the server answers each wait with the next poll.
3. It reads the transaction's outcome back from AIC. Only an approved transaction, for this client, lets the action run.

The journeys are transactional only: AIC runs them for a transaction, never as a sign-in, so nobody can start one from
a browser; and they make no session. Unset STEPUP_CLIENT_ID turns step-up off, for a fleet without it.
"""

import asyncio
import logging
import time

import httpx
from mcp.server.mcpserver.exceptions import ToolError

from .config import TOKEN_PATH, optional
from .tokens import Token
from . import trace

log = logging.getLogger(__name__)

# The agents look for this at the start of a tool's error.
STEP_UP_REFUSED = "STEP_UP_REFUSED"

# The journey for each kind of action: its push says what the client is approving.
JOURNEYS = {"update_contact": "Cymbal-StepUp-Contact", "place_order": "Cymbal-StepUp-Order"}

REALM = "/json/realms/root/realms/alpha"
SCOPE = "back_channel_authentication"
WAIT = 110              # seconds; each journey's push expires after 90
TTL = 150               # seconds the transaction lives in AIC


class Refused(ToolError):
    pass


class StepUp:
    def __init__(self, am_url: str, client_id: str, secret: str, http: httpx.AsyncClient, wait: float = WAIT):
        self.am, self.token_url = am_url, am_url + TOKEN_PATH
        self.auth, self.http, self.wait = (client_id, secret), http, wait
        self._token, self._expires = "", 0.0

    async def _bearer(self) -> dict:
        if time.monotonic() > self._expires:
            r = await self.http.post(self.token_url, data={"grant_type": "client_credentials", "scope": SCOPE},
                                     auth=self.auth, timeout=15)
            r.raise_for_status()
            body = r.json()
            self._token, self._expires = body["access_token"], time.monotonic() + int(body.get("expires_in", 60)) - 30
        return {"authorization": "Bearer " + self._token, "accept-api-version": "resource=1.0"}

    async def approve(self, token: Token, tool: str) -> None:
        """Returns once the client approved on their phone. Raises a ToolError the agents act on otherwise."""
        journey = JOURNEYS[tool]

        def refuse(outcome: str, why: str) -> Refused:
            trace.emit("stepup", tool=tool, outcome=outcome, client=token.sub, journey=journey)
            log.info("step-up %s: %s client=%s", tool, outcome, token.sub[:8])
            return Refused(f"{STEP_UP_REFUSED} {outcome}: {why} Nothing was changed.")

        unavailable = "Cymbal can't ask the client's phone for approval right now."
        # The client's ID in AIC (the token's sub). The journey finds the client by it and pushes to their phone.
        user = token.sub
        trace.emit("stepup", tool=tool, outcome="asked", client=token.sub, journey=journey)
        try:
            r = await self.http.post(self.am + REALM + "/authenticate/backchannel/initialize", headers=await self._bearer(),
                                     json={"type": "service", "value": journey, "subject": {"type": "user", "name": user},
                                           "data": {"username": user}, "redirectUrlType": "NONE",
                                           "timeoutSeconds": TTL, "allowRetry": False}, timeout=15)
            if r.status_code != 200:
                log.error("step-up: initialize HTTP %d %s", r.status_code, r.text[:200])
                raise refuse("unavailable", unavailable)
            tx = r.json()["transaction"]
            outcome = await self._run(tx)
            info = await self._info(tx)
        except httpx.HTTPError as e:
            log.error("step-up: %s", e)
            raise refuse("unavailable", unavailable) from e
        approved = info.get("state") == "COMPLETED" and info.get("result") == "APPROVED"
        subject = (info.get("subject") or {}).get("name") if isinstance(info.get("subject"), dict) else info.get("subject")
        if approved and subject not in (None, user):
            log.error("step-up: the transaction names someone else")
            approved = False
        if approved:
            trace.emit("stepup", tool=tool, outcome="approved", client=token.sub, journey=journey)
            log.info("step-up %s: approved client=%s", tool, token.sub[:8])
            return
        if outcome == "not_sent":
            raise refuse("not_sent", "Cymbal couldn't send an approval request to the client's phone. If they "
                                     "haven't set up phone approval, they can sign in to Cymbal's site and choose Set up "
                                     "phone approval, then ask again.")
        if outcome == "expired":
            raise refuse("expired", "The client didn't answer on their phone in time.")
        raise refuse("declined", "The client declined on their phone, or didn't answer in time.")

    async def _run(self, tx: str) -> str:
        """Runs the transaction's journey: answers each wait for the phone until it ends. Says how it ended."""
        url = (self.am + REALM + "/authenticate?authIndexType=transaction&authIndexValue=" + tx + "&noSession=true")
        headers = {"accept-api-version": "resource=2.1, protocol=1.0"}
        body, waited, deadline = {}, False, time.monotonic() + self.wait
        while True:
            r = await self.http.post(url, json=body, headers=headers, timeout=15)
            if r.status_code != 200:
                return "failed" if waited else "not_sent"    # it fails at once when it can't push: no phone, or no such client
            body = r.json()
            wait = [c for c in body.get("callbacks", []) if c.get("type") == "PollingWaitCallback"]
            if not wait:
                return "done" if "authId" not in body else "failed"
            if time.monotonic() > deadline:
                return "expired"
            waited = True
            ms = next((o["value"] for o in wait[0].get("output", []) if o.get("name") == "waitTime"), 3000)
            await asyncio.sleep(max(2.0, int(ms) / 1000))

    async def _info(self, tx: str) -> dict:
        r = await self.http.post(self.am + REALM + "/authenticate/backchannel/info", headers=await self._bearer(),
                                 json={"transaction": tx}, timeout=15)
        r.raise_for_status()
        return r.json()


class NoStepUp:
    """Step-up turned off: high-risk actions run without asking the phone."""

    async def approve(self, token: Token, tool: str) -> None:
        trace.emit("stepup", tool=tool, outcome="off", client=token.sub)


def from_env(am_url: str, http: httpx.AsyncClient) -> "StepUp | NoStepUp":
    client_id = optional("STEPUP_CLIENT_ID")
    if not client_id:
        log.warning("STEPUP_CLIENT_ID is not set: high-risk actions run without approval on the client's phone")
        return NoStepUp()
    return StepUp(am_url, client_id, optional("STEPUP_CLIENT_SECRET"), http)
