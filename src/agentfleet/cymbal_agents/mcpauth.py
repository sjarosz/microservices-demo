"""Who is calling an MCP server: the client a token was exchanged for, or no one.

A request may come without a token: tools that need no account work signed out. A token that is sent must be valid
and issued for this server. Each tool then asks for the scope it needs with need().
"""

import contextvars
import json
import logging

from mcp.server.mcpserver.exceptions import ToolError

from .tokens import InvalidToken, Token, Verifier, bearer

log = logging.getLogger(__name__)

caller: contextvars.ContextVar[Token | None] = contextvars.ContextVar("caller", default=None)

# The expert agents look for this at the start of a tool's error, and ask the client to sign in or approve more.
SIGN_IN_REQUIRED = "SIGN_IN_REQUIRED"


def need(scope: str) -> Token:
    """The caller's token, if it carries this scope. Otherwise the tool fails in a way the agents act on."""
    token = caller.get()
    if token is None or scope not in token.scopes:
        raise ToolError(f"{SIGN_IN_REQUIRED} scope={scope}: the client has to sign in and approve this first.")
    return token


class BearerMiddleware:
    """ASGI middleware: checks the bearer token, if any, and makes it the caller for the rest of the request."""

    def __init__(self, app, verifier: Verifier, name: str):
        self.app, self.verifier, self.name = app, verifier, name

    async def __call__(self, scope, receive, send):
        if scope["type"] != "http":
            return await self.app(scope, receive, send)
        headers = {k.decode().lower(): v.decode() for k, v in scope.get("headers", [])}
        raw = bearer(headers)
        token = None
        if raw:
            try:
                token = await self.verifier.verify(raw)
            except InvalidToken as e:
                log.info("%s: token refused: %s", self.name, e)
                body = json.dumps({"error": "invalid_token"}).encode()
                await send({"type": "http.response.start", "status": 401, "headers": [
                    (b"content-type", b"application/json"), (b"www-authenticate", b'Bearer error="invalid_token"')]})
                await send({"type": "http.response.body", "body": body})
                return
        reset = caller.set(token)
        try:
            await self.app(scope, receive, send)
        finally:
            caller.reset(reset)


def who(token: Token | None) -> str:
    """For the log: a short form of the client's ID and who acted for them. Never their details."""
    if token is None:
        return "signed out"
    return f"client={token.sub[:8]} via={token.actor or token.client_id}"
