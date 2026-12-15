"""An agent's own workload token, for the Privilege gateway: sent when there's no client's token, and read as signed
out wherever it arrives."""

import asyncio

import jwt

from cymbal_agents.mcpauth import BearerMiddleware, caller
from cymbal_agents.tokens import InvalidToken, Workload

CLUSTER = "https://container.googleapis.com/v1/projects/p/locations/z/clusters/c"


def token(iss: str, sub: str) -> str:
    return jwt.encode({"iss": iss, "sub": sub, "aud": "https://gateway"}, "k" * 32, algorithm="HS256")


def test_the_token_is_read_fresh_every_time(tmp_path):
    f = tmp_path / "token"
    f.write_text("one\n")
    w = Workload(str(f), CLUSTER)
    assert w.token() == "one"
    f.write_text("two")
    assert w.token() == "two"
    assert Workload().token() == "" and Workload(str(tmp_path / "missing")).token() == ""


def test_only_the_clusters_tokens_are_workload_tokens():
    w = Workload("", CLUSTER)
    assert w.agent(token(CLUSTER, "system:serviceaccount:ns:agent")) == "system:serviceaccount:ns:agent"
    assert w.agent(token("https://aic.example/am/oauth2", "client-1")) == ""
    assert w.agent("not a jwt") == "" and w.agent("") == ""
    assert Workload().agent(token(CLUSTER, "x")) == ""   # no cluster configured: nothing is a workload token


class Refuses:
    async def verify(self, raw):
        raise InvalidToken("not for this server")


def call(middleware, raw):
    seen, sent = [], []

    async def app(scope, receive, send):
        seen.append(caller.get())

    async def send(m):
        sent.append(m)

    scope = {"type": "http", "headers": [(b"authorization", b"Bearer " + raw.encode())]}
    asyncio.run(BearerMiddleware(app, Refuses(), "mcp-test", middleware)(scope, None, send))
    return seen, sent


def test_an_agents_own_token_is_signed_out_at_an_mcp_server():
    seen, sent = call(Workload("", CLUSTER), token(CLUSTER, "system:serviceaccount:ns:agent"))
    assert seen == [None] and not sent


def test_any_other_bad_token_is_still_refused():
    seen, sent = call(Workload("", CLUSTER), token("https://elsewhere", "x"))
    assert seen == [] and sent[0]["status"] == 401


def test_the_trace_keeps_claims_never_the_token(monkeypatch, capsys):
    from cymbal_agents import trace
    raw = jwt.encode({"iss": "https://aic", "sub": "client-1", "aud": "cymbal-mcp-account-rs", "client_id": "agent",
                      "scope": "profile:read", "act": {"sub": "cymbal-account-agent"}, "secret": "x"}, "k" * 32,
                     algorithm="HS256")
    assert trace.claims(raw) == {"iss": "https://aic", "sub": "client-1", "aud": "cymbal-mcp-account-rs",
                                 "client_id": "agent", "scope": "profile:read", "act": {"sub": "cymbal-account-agent"}}
    assert trace.claims("opaque") == {}
    monkeypatch.setattr(trace, "ON", False)
    trace.emit("tool", token=trace.claims(raw))
    assert capsys.readouterr().out == ""
    monkeypatch.setattr(trace, "ON", True)
    trace.emit("tool", token=trace.claims(raw), text="x" * 2000)
    out = capsys.readouterr().out
    assert out.startswith(trace.PREFIX) and raw not in out and len(out) < 1200
