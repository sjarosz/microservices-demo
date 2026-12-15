"""Calls the Privilege gateway holds until a person approves them.

A Cedar rule in Privilege can hold a tool call (Cymbal holds every place_order). The gateway then answers with a
JSON-RPC error, code -32600, whose data says pending_approval, and it leaves out the request's id, so an MCP client
can't match the answer to its call. This transport puts the id back, and remembers the approval for that exact call:
once someone approves it in the Privilege console, the same call, with the same arguments, goes through once, and it
carries the approval's id in the header the gateway names.
"""

import json
import logging

import httpx2

log = logging.getLogger(__name__)

PENDING = "pending_approval"
APPROVAL_REQUIRED = "APPROVAL_REQUIRED"
_pending: dict[str, tuple[str, str]] = {}  # the call (tool and arguments) -> (header name, approval id)


def _call_key(body: bytes) -> tuple[object, str]:
    """The JSON-RPC id of a request, and for a tools/call the call itself, as a key ('' for anything else)."""
    try:
        msg = json.loads(body)
    except ValueError:
        return None, ""
    if not isinstance(msg, dict):
        return None, ""
    if msg.get("method") != "tools/call":
        return msg.get("id"), ""
    params = msg.get("params") or {}
    return msg.get("id"), json.dumps([params.get("name"), params.get("arguments") or {}], sort_keys=True)


def held(data) -> dict | None:
    """The gateway's hold, if this error data is one."""
    return data if isinstance(data, dict) and data.get("status") == PENDING else None


class ApprovalTransport(httpx2.AsyncBaseTransport):
    def __init__(self, inner: httpx2.AsyncBaseTransport | None = None):
        self.inner = inner or httpx2.AsyncHTTPTransport()

    async def handle_async_request(self, request: httpx2.Request) -> httpx2.Response:
        body = await request.aread()
        rid, key = _call_key(body)
        if key and key in _pending:
            header, approval = _pending[key]
            request.headers[header] = approval
        response = await self.inner.handle_async_request(request)
        if "application/json" not in response.headers.get("content-type", ""):
            return response
        raw = await response.aread()
        try:
            msg = json.loads(raw)
        except ValueError:
            msg = None
        if not (isinstance(msg, dict) and "error" in msg and msg.get("id") is None and rid is not None):
            if key and isinstance(msg, dict) and "result" in msg:
                _pending.pop(key, None)  # it went through: the approval is used
            return httpx2.Response(response.status_code, headers=response.headers, content=raw, request=request)
        msg["id"] = rid
        hold = held((msg.get("error") or {}).get("data"))
        if hold and key:
            _pending[key] = (hold.get("retry_header") or "X-Procyon-Approval-Id", str(hold.get("instruction_id", "")))
            log.info("held for approval: %s", hold.get("instruction_id", ""))
        headers = {k: v for k, v in response.headers.items() if k.lower() != "content-length"}
        return httpx2.Response(response.status_code, headers=headers, content=json.dumps(msg).encode(),
                               request=request)

    async def aclose(self) -> None:
        await self.inner.aclose()


def explain(data: dict) -> str:
    """What the specialist reads when a call is held."""
    reason = data.get("reason") or "Cymbal approves this first"
    return (f"{APPROVAL_REQUIRED}: {reason}. Nothing was done yet. Cymbal's staff approve it in their console "
            f"(approval {data.get('instruction_id', '')}, open until {data.get('expires_at', 'within the hour')}). "
            "Once approved, the same request, unchanged, goes through.")
