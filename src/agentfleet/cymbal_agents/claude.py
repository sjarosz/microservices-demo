"""The loop every agent in the fleet runs: Claude answers, calls tools, reads their results, until it's done."""

import asyncio
import json
import logging
from collections.abc import Awaitable, Callable
from dataclasses import dataclass

import anthropic

from .config import LLM_GATEWAY_URL, MODEL
from . import trace

log = logging.getLogger(__name__)

ToolCall = Callable[[str, dict], Awaitable[tuple[str, bool]]]  # (name, input) -> (text, is_error)
LLMToken = Callable[[], Awaitable[str]]  # the bearer token for one call to the LLM gateway


@dataclass
class Turn:
    text: str
    stop: str


def gateway_client(url: str) -> anthropic.AsyncAnthropic:
    """A client for the Privilege LLM gateway, which holds the Anthropic key: each call sends a token of the agent's
    instead (see Agent.run), never the key."""
    return anthropic.AsyncAnthropic(base_url=url.rstrip("/") + "/llm/anthropic", auth_token="unset")


class Agent:
    """With an LLM gateway (LLM_GATEWAY_URL), every call to Claude goes through it, with the token that run() is
    given: the agent's own, or the client's token exchanged in AIC for the agent's LLM resource. Without one, the
    agent calls Claude directly with ANTHROPIC_API_KEY."""

    def __init__(self, name: str, system: str, effort: str, client: anthropic.AsyncAnthropic | None = None,
                 max_steps: int = 12, gateway: str = LLM_GATEWAY_URL):
        self.name, self.system, self.effort, self.max_steps = name, system, effort, max_steps
        self.gateway = bool(gateway) if client is None else False
        self.client = client or (gateway_client(gateway) if gateway else anthropic.AsyncAnthropic())

    async def _client(self, token: LLMToken | None) -> anthropic.AsyncAnthropic:
        if not self.gateway:
            return self.client
        raw = await token() if token else ""
        trace.emit("llm", frm=self.name, to="llm", model=MODEL, token=trace.claims(raw), own=not raw or None)
        # The copy shares the connection pool; the token replaces the client's credential.
        return self.client.copy(auth_token=raw or "none")

    async def run(self, messages: list, tools: list[dict], call: ToolCall, token: LLMToken | None = None) -> Turn:
        """Runs one turn. messages gets the assistant's replies and the tool results appended, so a conversation can
        go on from it. token gives the bearer token for each call through the LLM gateway (asked for each call, as
        exchanged tokens are short-lived)."""
        for _ in range(self.max_steps):
            try:
                client = await self._client(token)
                r = await client.beta.messages.create(
                    model=MODEL, max_tokens=16000, system=self.system, messages=messages, tools=tools,
                    thinking={"type": "adaptive"}, output_config={"effort": self.effort},
                    cache_control={"type": "ephemeral"},
                    betas=["server-side-fallback-2026-07-01"], fallbacks="default")
            except anthropic.RateLimitError:
                log.warning("%s: rate limited", self.name)
                return Turn("Cymbal is busy right now. Try again in a minute.", "error")
            except anthropic.APIStatusError as e:
                log.error("%s: Claude API HTTP %s request=%s", self.name, e.status_code, e.request_id)
                return Turn("Cymbal can't answer right now. Try again in a minute.", "error")
            except anthropic.APIConnectionError as e:
                log.error("%s: Claude API unreachable: %s", self.name, e)
                return Turn("Cymbal can't answer right now. Try again in a minute.", "error")

            if self.gateway:
                u = r.usage
                trace.emit("llm-reply", frm="llm", to=self.name, stop=r.stop_reason, input=u.input_tokens,
                           output=u.output_tokens, cache_read=u.cache_read_input_tokens or 0)
            messages.append({"role": "assistant", "content": r.content})
            text = "".join(b.text for b in r.content if b.type == "text").strip()
            if r.stop_reason == "refusal":
                return Turn("Cymbal can't help with that here.", "refusal")
            if r.stop_reason == "pause_turn":
                continue
            calls = [b for b in r.content if b.type == "tool_use"]
            if r.stop_reason != "tool_use" or not calls:
                return Turn(text, r.stop_reason or "end_turn")

            async def one(b):
                try:
                    out, err = await call(b.name, b.input if isinstance(b.input, dict) else {})
                except Exception as e:  # a tool that breaks is reported to Claude, not raised
                    log.exception("%s: tool %s failed", self.name, b.name)
                    out, err = f"The tool failed: {type(e).__name__}.", True
                return {"type": "tool_result", "tool_use_id": b.id, "content": out, "is_error": err}

            results = await asyncio.gather(*(one(b) for b in calls))
            messages.append({"role": "user", "content": list(results)})
        log.warning("%s: stopped after %d steps", self.name, self.max_steps)
        return Turn("This is taking longer than it should. Ask again, perhaps more simply.", "max_steps")


def tool(name: str, description: str, properties: dict, required: list[str]) -> dict:
    return {"name": name, "description": description, "strict": True,
            "input_schema": {"type": "object", "properties": properties, "required": required,
                             "additionalProperties": False}}


def as_text(value) -> str:
    return value if isinstance(value, str) else json.dumps(value)
