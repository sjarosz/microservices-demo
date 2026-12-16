"""Each MCP scope check is traced for the live view: the tool, the scope it needs, what the token had."""

import json

import pytest

from cymbal_agents import mcpauth, trace
from cymbal_agents.tokens import Token


def checks(capsys):
    return [json.loads(l.split(trace.PREFIX, 1)[1]) for l in capsys.readouterr().out.splitlines()
            if l.startswith(trace.PREFIX)]


def test_a_missing_scope_is_traced_with_what_the_token_had(monkeypatch, capsys):
    monkeypatch.setattr(trace, "ON", True)
    t = Token(raw="secret-token", sub="alice-123", client_id="cymbal-trading-agent",
              scopes=frozenset({"profile:read"}), claims={})
    c, s = mcpauth.caller.set(t), mcpauth.server.set("mcp-invest")
    try:
        with pytest.raises(Exception):
            mcpauth.need("orders:write", "place_order")
    finally:
        mcpauth.caller.reset(c)
        mcpauth.server.reset(s)
    out = capsys.readouterr().out
    assert "secret-token" not in out
    [e] = [json.loads(l.split(trace.PREFIX, 1)[1]) for l in out.splitlines() if l.startswith(trace.PREFIX)]
    assert (e["hop"], e["at"], e["tool"], e["scope"], e["ok"], e["has"]) == \
        ("scope", "mcp-invest", "place_order", "orders:write", False, "profile:read")


def test_signed_out_is_traced_as_such(monkeypatch, capsys):
    monkeypatch.setattr(trace, "ON", True)
    with pytest.raises(Exception):
        mcpauth.need("profile:read", "get_profile")
    [e] = checks(capsys)
    assert e["ok"] is False and e["signed_in"] is False
