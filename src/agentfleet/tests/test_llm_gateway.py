"""The agent loop through the Privilege LLM gateway: the token it is given, never the Anthropic key."""

import asyncio

import httpx2

from cymbal_agents import claude


def reply(text="hi"):
    return {"id": "msg_1", "type": "message", "role": "assistant", "model": "claude-opus-5-5",
            "content": [{"type": "text", "text": text}], "stop_reason": "end_turn",
            "usage": {"input_tokens": 3, "output_tokens": 1}}


def test_through_the_gateway_each_call_sends_the_token_and_no_api_key(monkeypatch):
    monkeypatch.setenv("ANTHROPIC_API_KEY", "sk-ant-not-for-the-gateway")
    seen = []

    def handle(req):
        seen.append((str(req.url), req.headers.get("authorization"), req.headers.get("x-api-key")))
        return httpx2.Response(200, json=reply())

    agent = claude.Agent("concierge", "system", "low", gateway="https://gw.example/")
    agent.client = agent.client.copy(http_client=httpx2.AsyncClient(transport=httpx2.MockTransport(handle)))
    tokens = iter(["first", "second"])

    async def token():
        return next(tokens)

    async def call(name, args):
        return "", False

    turn = asyncio.run(agent.run([{"role": "user", "content": "hello"}], [], call, token))
    assert turn.text == "hi"
    assert seen == [("https://gw.example/llm/anthropic/v1/messages", "Bearer first", None)]


def test_without_a_gateway_the_agent_calls_claude_with_its_key(monkeypatch):
    monkeypatch.setenv("ANTHROPIC_API_KEY", "sk-ant-direct")
    agent = claude.Agent("markets", "system", "low", gateway="")
    assert not agent.gateway and str(agent.client.base_url).startswith("https://api.anthropic.com")
