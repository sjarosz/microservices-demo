"""A call the Privilege gateway holds for approval: the id is put back, and the retry carries the approval."""

import asyncio
import json

import httpx2

from cymbal_agents import approvals
from cymbal_agents.approvals import ApprovalTransport, explain, held

HOLD = {"jsonrpc": "2.0", "error": {"code": -32600, "message": "action requires human approval", "data": {
    "status": "pending_approval", "instruction_id": "ap-1", "reason": "Cymbal approves every order",
    "retry_header": "X-Procyon-Approval-Id", "expires_at": "2026-12-15T18:00:00Z"}}}


def call(i: int, code: str) -> bytes:
    return json.dumps({"jsonrpc": "2.0", "id": i, "method": "tools/call",
                       "params": {"name": "place_order", "arguments": {"confirmation_code": code}}}).encode()


def run(transport, body):
    async def go():
        return await transport.handle_async_request(httpx2.Request("POST", "https://gw/app/mcp", content=body))
    return asyncio.run(go())


def test_a_held_call_gets_its_id_and_the_retry_carries_the_approval():
    approvals._pending.clear()
    seen = []

    def answer(request):
        seen.append(request.headers.get("X-Procyon-Approval-Id"))
        if len(seen) == 1:
            return httpx2.Response(200, json=HOLD)
        return httpx2.Response(200, json={"jsonrpc": "2.0", "id": 8, "result": {"content": []}})

    t = ApprovalTransport(httpx2.MockTransport(answer))
    first = json.loads(run(t, call(7, "abc")).content)
    assert first["id"] == 7 and held(first["error"]["data"])["instruction_id"] == "ap-1"
    run(t, call(8, "abc"))
    assert seen == [None, "ap-1"]
    run(t, call(9, "abc"))                      # used: the next call asks afresh
    assert seen[-1] is None


def test_other_calls_pass_unchanged():
    approvals._pending.clear()
    t = ApprovalTransport(httpx2.MockTransport(lambda r: httpx2.Response(
        200, json={"jsonrpc": "2.0", "id": 3, "result": {"ok": True}})))
    assert json.loads(run(t, call(3, "x")).content) == {"jsonrpc": "2.0", "id": 3, "result": {"ok": True}}


def test_the_specialist_reads_what_happened():
    text = explain(HOLD["error"]["data"])
    assert text.startswith("APPROVAL_REQUIRED") and "ap-1" in text and "Nothing was done" in text
