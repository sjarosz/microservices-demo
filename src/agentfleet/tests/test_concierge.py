"""The concierge over A2A, with a scripted model, fake specialists and a fake token exchange."""

import asyncio

import httpx
import pytest
from a2a.helpers.proto_helpers import new_task_from_user_message
from a2a.server.agent_execution import AgentExecutor
from a2a.server.tasks import TaskUpdater
from a2a.types.a2a_pb2 import Part

from cymbal_agents import concierge
from cymbal_agents.a2a_common import Peer, app, card
from cymbal_agents.claude import Turn
from cymbal_agents.config import ACCOUNT_AGENT_AUDIENCE, CONCIERGE_LLM_AUDIENCE, TRADING_AGENT_AUDIENCE
from cymbal_agents.tokens import InvalidToken, Token, bearer

from .server import free_port, running


class FakeSpecialist(AgentExecutor):
    """Answers every request the same way, and remembers the token each one came with."""

    def __init__(self, state="completed", scope=""):
        self.state, self.scope, self.tokens = state, scope, []

    async def execute(self, context, queue):
        task = new_task_from_user_message(context.message)
        await queue.enqueue_event(task)
        u = TaskUpdater(queue, task.id, task.context_id)
        self.tokens.append(bearer(context.call_context.state["headers"]))
        msg = u.new_agent_message([Part(text="answer")], metadata={"scope": self.scope} if self.scope else None)
        await (u.requires_auth(msg) if self.state == "auth-required" else u.complete(msg))

    async def cancel(self, context, queue):
        pass


class ScriptedAgent:
    """Stands in for Claude: asks the specialists it's told to, then says what they said."""

    def __init__(self, asks):
        self.asks, self.seen, self.llm_tokens = asks, [], []

    async def run(self, messages, tools, call, token=None):
        self.seen.append(messages[-1]["content"])
        self.llm_tokens.append(await token() if token else None)
        answers = [await call(name, {"request": "please"}) for name in self.asks]
        return Turn(" / ".join(text for text, _ in answers), "end_turn")


class FakeExchanger:
    def __init__(self):
        self.calls = []

    async def exchange(self, subject, audience, scopes):
        self.calls.append((subject, audience, scopes))
        return f"exchanged-for-{audience}"


class FakeVerifier:
    async def verify(self, raw):
        if raw != "muse-token":
            raise InvalidToken("unknown")
        return Token(raw=raw, sub="alice-123456", client_id="https://muse.example/agent.json",
                     scopes=frozenset({"profile:read", "orders:write"}), claims={})


@pytest.fixture
def fleet():
    def start(asks, account_state="completed", account_scope=""):
        specialists = {"account": FakeSpecialist(account_state, account_scope), "markets": FakeSpecialist(),
                       "trading": FakeSpecialist()}
        return specialists, asks
    return start


def run_concierge(specialists, asks, token):
    async def scenario(urls):
        async with httpx.AsyncClient() as http:
            exchanger = FakeExchanger()
            peers = {k: Peer(urls[k]) for k in specialists}
            agent = ScriptedAgent(asks)
            port = free_port()
            ex = concierge.Concierge(agent, FakeVerifier(), exchanger, peers)
            c_url = f"http://127.0.0.1:{port}"
            with running(app(ex, card("c", "c", c_url, [])), port):
                reply = await Peer(c_url, http).send("Hello", "cnv-1", "msg-1", token, {"author": "agent"})
            return reply, exchanger, agent

    urls, stack = {}, []
    for key, executor in specialists.items():
        port = free_port()
        cm = running(app(executor, card(key, key, f"http://127.0.0.1:{port}", [])), port)
        urls[key] = cm.__enter__()
        stack.append(cm)
    try:
        return asyncio.run(scenario(urls))
    finally:
        for cm in stack:
            cm.__exit__(None, None, None)


def test_each_specialist_gets_a_token_for_its_server_with_only_its_scopes(fleet):
    specialists, asks = fleet(["ask_account_specialist", "ask_markets_specialist", "ask_trading_specialist"])
    reply, exchanger, agent = run_concierge(specialists, asks, "muse-token")
    assert reply.state == "completed" and reply.text == "answer / answer / answer"
    assert ("muse-token", ACCOUNT_AGENT_AUDIENCE, ["profile:read"]) in exchanger.calls  # not contact:write: not approved
    assert ("muse-token", TRADING_AGENT_AUDIENCE, ["orders:write"]) in exchanger.calls
    assert len(exchanger.calls) == 3  # the markets specialist needs no sign-in; one is for the concierge's Claude calls
    assert specialists["account"].tokens == ["exchanged-for-" + ACCOUNT_AGENT_AUDIENCE]
    assert specialists["markets"].tokens == [""]
    assert agent.seen[0].startswith("[The personal agent]\nHello")


def test_the_concierges_claude_calls_carry_the_clients_token_exchanged_for_its_llm_resource(fleet):
    specialists, asks = fleet([])
    _, exchanger, agent = run_concierge(specialists, asks, "muse-token")
    assert exchanger.calls == [("muse-token", CONCIERGE_LLM_AUDIENCE, ["orders:write", "profile:read"])]
    assert agent.llm_tokens == ["exchanged-for-" + CONCIERGE_LLM_AUDIENCE]


def test_without_a_token_nothing_is_exchanged_and_specialists_get_none(fleet):
    specialists, asks = fleet(["ask_account_specialist"])
    reply, exchanger, agent = run_concierge(specialists, asks, "")
    assert exchanger.calls == [] and specialists["account"].tokens == [""]
    assert agent.llm_tokens == [""]  # its own token, which this test's concierge doesn't have


def test_a_specialist_that_needs_approval_makes_the_turn_auth_required(fleet):
    specialists, asks = fleet(["ask_account_specialist"], "auth-required", "contact:write")
    reply, _, _ = run_concierge(specialists, asks, "muse-token")
    assert reply.state == "auth-required" and reply.scope == "contact:write"
    assert "contact:write" in reply.text


def test_the_scope_a_tool_needs_is_read_whole():
    from cymbal_agents.experts import SCOPE
    from cymbal_agents.mcpauth import need
    try:
        need("profile:read")
    except Exception as e:
        text = str(e)
    assert SCOPE.search(text).group(1) == "profile:read"
