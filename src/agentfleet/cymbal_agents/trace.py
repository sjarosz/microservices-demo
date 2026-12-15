"""The fleet's trace, for the live view (tools/fleetview): one line per hop, with what was asked and the claims of the
token that went with it.

Off unless FLEET_TRACE is set: the trace holds what the client said and asked for, which the fleet's ordinary log
never does. Tokens are never written, only their claims (decoded without checking: the receiver checks them).
"""

import base64
import contextvars
import json
import logging
import time

from .config import optional

ON = optional("FLEET_TRACE").lower() in ("1", "true", "yes", "on")
PREFIX = "FLEETTRACE "
KEEP = ("iss", "sub", "aud", "client_id", "azp", "scope", "act", "may_act", "exp", "iat", "subname", "auditTrackingId",
        "tokenName", "kubernetes.io")
TEXT_MAX = 600

log = logging.getLogger("trace")
conversation: contextvars.ContextVar[str] = contextvars.ContextVar("conversation", default="")


def claims(raw: str) -> dict:
    """The claims worth showing of a JWT, or {} for anything else."""
    if not raw or raw.count(".") != 2:
        return {}
    try:
        part = raw.split(".")[1]
        data = json.loads(base64.urlsafe_b64decode(part + "=" * (-len(part) % 4)))
    except (ValueError, json.JSONDecodeError):
        return {}
    out = {k: data[k] for k in KEEP if k in data}
    if "kubernetes.io" in out:   # a service-account token: only the account
        sa = (out.pop("kubernetes.io") or {}).get("serviceaccount") or {}
        out["serviceaccount"] = sa.get("name", "")
    return out


def short(text: str) -> str:
    text = " ".join(str(text or "").split())
    return text if len(text) <= TEXT_MAX else text[:TEXT_MAX] + "…"


def emit(hop: str, **fields) -> None:
    if not ON:
        return
    fields = {k: v for k, v in fields.items() if v not in (None, "", {}, [])}
    fields.setdefault("ctx", conversation.get())
    for k in ("text", "reply", "request"):
        if k in fields:
            fields[k] = short(fields[k])
    print(PREFIX + json.dumps({"t": round(time.time(), 3), "hop": hop, **fields}, default=str), flush=True)
