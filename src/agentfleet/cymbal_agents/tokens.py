"""Checks access tokens that AIC issued, by their signature, issuer, audience and expiry."""

import asyncio
import logging
from dataclasses import dataclass, field

import jwt

log = logging.getLogger(__name__)


@dataclass(frozen=True)
class Token:
    raw: str
    sub: str
    client_id: str
    scopes: frozenset[str]
    claims: dict = field(repr=False)

    @property
    def actor(self) -> str:
        """Who acts for the client, as the act claim names them, or ''."""
        act = self.claims.get("act") or {}
        return act.get("sub", "") if isinstance(act, dict) else ""


class InvalidToken(Exception):
    pass


def scopes_of(claims: dict) -> frozenset[str]:
    s = claims.get("scope", [])
    return frozenset(s.split() if isinstance(s, str) else s)


class Verifier:
    """Verifies AIC's signed (stateless) access tokens against the realm's published keys."""

    def __init__(self, issuer: str, audience: str):
        self.issuer = issuer
        self.audience = audience
        self.keys = jwt.PyJWKClient(issuer + "/connect/jwk_uri", cache_keys=True, lifespan=3600)

    def _check(self, raw: str) -> Token:
        try:
            key = self.keys.get_signing_key_from_jwt(raw).key
            claims = jwt.decode(raw, key, algorithms=["RS256", "ES256", "PS256"], audience=self.audience,
                                issuer=self.issuer, options={"require": ["exp", "sub", "iss", "aud"]}, leeway=30)
        except (jwt.PyJWTError, jwt.PyJWKClientError) as e:
            raise InvalidToken(str(e)) from e
        if claims.get("tokenName", "access_token") != "access_token":
            raise InvalidToken("not an access token")
        return Token(raw=raw, sub=claims["sub"], client_id=claims.get("client_id", ""), scopes=scopes_of(claims),
                     claims=claims)

    async def verify(self, raw: str) -> Token:
        # Fetching the keys blocks, so it runs off the event loop.
        return await asyncio.to_thread(self._check, raw)


class Workload:
    """This agent's own token, for calls it makes without a client's: a Kubernetes service-account token for the
    Privilege gateway, which verifies it. It names the agent, never a client, so whoever receives one treats the call
    as signed out. The kubelet renews the file, so it is read on every call.
    """

    def __init__(self, path: str = "", issuer: str = ""):
        self.path, self.issuer = path, issuer

    def token(self) -> str:
        if not self.path:
            return ""
        try:
            with open(self.path) as f:
                return f.read().strip()
        except OSError as e:
            log.warning("no workload token: %s", e)
            return ""

    def agent(self, raw: str) -> str:
        """If this is a workload token, the service account it names (as claimed; it grants nothing), else ''."""
        if not raw or not self.issuer:
            return ""
        try:
            claims = jwt.decode(raw, options={"verify_signature": False})
        except jwt.PyJWTError:
            return ""
        return str(claims.get("sub", "")) if claims.get("iss") == self.issuer else ""


def bearer(headers: dict[str, str]) -> str:
    """The bearer token in these headers (names in lower case), or ''."""
    value = headers.get("authorization", "")
    scheme, _, token = value.partition(" ")
    return token.strip() if scheme.lower() == "bearer" else ""
