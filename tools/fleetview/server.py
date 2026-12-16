#!/usr/bin/env python3
"""Fleet view: a client's intent travelling from their personal agent through Cymbal's agent fleet, live, with every
token issued on the way. Standard library only; it reads logs, never tokens, and changes nothing.

Sources, each followed live after loading the last FLEETVIEW_HISTORY_MIN minutes:
  - the fleet's trace (FLEETTRACE lines, src/agentfleet/cymbal_agents/trace.py; the fleet runs with FLEET_TRACE=1):
    each message, A2A call, token exchange (with the issued token's claims), tool call, IDM and core call
  - the BFF's log: Poppy discovery, conversations, sign-in requests and connections
  - the PingOne Privilege gateway's log: which identity it accepted for each call, the tools it allowed or filtered,
    AI Guard alerts, calls held for approval. Only named fields are kept: that log prints bearer tokens.
  - AIC's am-access log (frodo log tail, with frodo's own connection profile): the personal agent's authorize, token
    and refresh calls, and AIC's copy of every exchange

  FLEETVIEW_AIC=<frodo connection or AM URL> FLEETVIEW_CONTEXT=<kube context> FLEETVIEW_NAMESPACE=<ns> \
    python3 tools/fleetview/server.py        then open http://localhost:8790

The "why" panel shows the configuration behind each hop (model.py): Poppy's scopes (FLEETVIEW_SITE, the site's
URL), AIC's AI agents and privileges (FLEETVIEW_AIC), and Privilege's identities, keys, access policies and Cedar
rules (FLEETVIEW_PRIVILEGE_CURL: a console request saved with "Copy as cURL"; the session lasts about an hour, and
the last good copy is kept in FLEETVIEW_CACHE). Refresh it from the page.

Other settings: FLEETVIEW_PREFIX (deployments' name prefix, default cymbal-), FLEETVIEW_GATEWAY (the gateway's
deployment, default agentless-mcpgw; empty: no gateway lane), FLEETVIEW_PORT (8790).
"""
import json
import os
import queue
import re
import subprocess
import threading
import time
import urllib.parse
from datetime import datetime, timedelta, timezone
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
from pathlib import Path

import model as config_model

HERE = Path(__file__).resolve().parent
PORT = int(os.environ.get("FLEETVIEW_PORT", "8790"))
CONTEXT = os.environ.get("FLEETVIEW_CONTEXT", "")
NAMESPACE = os.environ.get("FLEETVIEW_NAMESPACE", "")
PREFIX = os.environ.get("FLEETVIEW_PREFIX", "cymbal-")
GATEWAY = os.environ.get("FLEETVIEW_GATEWAY", "agentless-mcpgw")
AIC = os.environ.get("FLEETVIEW_AIC", "")
HISTORY = int(os.environ.get("FLEETVIEW_HISTORY_MIN", "60"))
FLEET = ["bff", "agent-concierge", "agent-account", "agent-markets", "agent-trading", "mcp-account", "mcp-invest"]
ANSI = re.compile(r"\x1b\[[0-9;]*m")
TS = re.compile(r"^(\d{4}-\d\d-\d\dT[\d:.]+Z) (.*)$")
BEARER = re.compile(r"(Bearer |eyJ)[A-Za-z0-9._~+/=-]{12,}")

EVENTS, SEEN, SUBS, LOCK = [], set(), [], threading.Lock()
MODEL, MODEL_LOCK = {}, threading.Lock()


def reload_model():
    global MODEL
    with MODEL_LOCK:
        MODEL = config_model.load(dict(MODEL) or None)
        errors = MODEL.get("errors") or {}
    print("[fleetview] configuration loaded" + (f"; kept the last copy of {', '.join(errors)}" if errors else ""),
          flush=True)
    return MODEL


def publish(ev):
    if not ev:
        return
    key = ev.get("id") or json.dumps(ev, sort_keys=True)
    with LOCK:
        if key in SEEN:
            return
        SEEN.add(key)
        EVENTS.append(ev)
        EVENTS.sort(key=lambda e: e["t"])
        del EVENTS[:-6000]
        for q in list(SUBS):
            q.put(ev)


def kubectl(*args):
    cmd = ["kubectl"] + (["--context", CONTEXT] if CONTEXT else []) + (["-n", NAMESPACE] if NAMESPACE else [])
    return cmd + list(args)


def stamp(text):
    """RFC 3339 to epoch seconds; kubectl's nanoseconds are cut to what Python reads."""
    text = re.sub(r"(\.\d{6})\d+", r"\1", text)
    try:
        return datetime.fromisoformat(text.replace("Z", "+00:00")).timestamp()
    except ValueError:
        return time.time()


def follow(cmd, handle, label):
    """Run cmd, hand each line to handle, and start again when it ends (pod restart, token expiry)."""
    since = f"--since={HISTORY}m"
    while True:
        argv = [since if a == "--since" else a for a in cmd]
        try:
            proc = subprocess.Popen(argv, stdout=subprocess.PIPE, stderr=subprocess.DEVNULL, text=True, bufsize=1)
        except OSError:
            time.sleep(15)
            continue
        print(f"[fleetview] following {label}", flush=True)
        for line in proc.stdout:
            try:
                handle(ANSI.sub("", line.rstrip("\n")))
            except Exception as e:      # one odd line never stops the view
                print(f"[fleetview] {label}: {e}", flush=True)
        proc.wait()
        since = "--since=1m"            # after a restart, only what we may have missed
        time.sleep(3)


# ------------------------------------------------------------------ the fleet's trace and the BFF's log
BFF_LINES = [
    (re.compile(r'poppy\.json read by "([^"]*)"'), lambda m: {"kind": "discovery", "agent": m[1]}),
    (re.compile(r"agent: (\S+) started a conversation"), lambda m: {"kind": "started", "agent": m[1]}),
    (re.compile(r"agent: (\S+): concierge replied(?:, asks for (.*))?"), lambda m: {"kind": "replied", "agent": m[1],
                                                                                     "needs": m[2]}),
    (re.compile(r"agent: (\S+) asks for \[(.*)\]"), lambda m: {"kind": "asks", "agent": m[1], "scope": m[2]}),
    (re.compile(r"agent: (\S+) connected by client=(\S+) with \[(.*)\]"),
     lambda m: {"kind": "connected", "agent": m[1], "client": m[2], "scope": m[3]}),
    (re.compile(r"profile change saved: (\S+) client=(\S+)"), lambda m: {"kind": "web-change", "journey": m[1],
                                                                          "client": m[2]}),
]


def fleet_line(source):
    def handle(line):
        m = TS.match(line)
        if not m:
            return
        t, text = stamp(m[1]), m[2]
        if "FLEETTRACE " in text:
            ev = json.loads(text.split("FLEETTRACE ", 1)[1])
            ev.update(src="fleet", source=source, id=f"f:{source}:{ev['t']}:{ev['hop']}:{hash(text) & 0xffffff}")
            return publish(ev)
        if source == "bff":
            for rx, make in BFF_LINES:
                mm = rx.search(text)
                if mm:
                    return publish({"src": "bff", "hop": "bff", "t": t, "id": f"b:{t}:{hash(text) & 0xffffff}",
                                    **make(mm)})
    return handle


# ------------------------------------------------------------------ the Privilege gateway
G_ACCEPT = re.compile(r"workload token accepted for key (\S+) issuer=(\S+) subject=(\S+?)\"?(?: |$)")
G_DENY = re.compile(r"policy denied (\S+) access to (\S+) \(agent=(\w+)\)")
G_FILTER = re.compile(r"Removing unauthorized tool from MCP response: (\S+?)\"?$")
G_GUARD = re.compile(r"aiguard: ([a-z ]+?) (mcp|a2a) (request|response) client=(\S+) category=(\S+)")
G_HELD = re.compile(r"approval (\S+) opened for (\S+)")
G_RELEASED = re.compile(r"mcp_policy_approval_released")
G_RULE = re.compile(r"action denied by policy|action requires human approval")
G_POLICY = re.compile(r"policy check for app (\S+?): subject=(\S+) \(kind=(\w+)\) agent=(\w+) mcpCapability=map\[([^\]]*)\]")
_last_accept = {}   # identity -> its last call record, until the accept line names the subject
_accepted = {}      # identity -> the subject of an accept line, until its call record arrives


def gateway_line(line):
    m = TS.match(line)
    if not m:
        return
    t, text = stamp(m[1]), BEARER.sub(r"\1<redacted>", m[2])
    if "cymbal" not in text:
        return
    base = {"src": "gateway", "hop": "gateway", "t": t}
    if text.startswith("{"):
        try:
            rec = json.loads(text)
        except ValueError:
            return
        if rec.get("KeyType") and rec.get("Provider"):
            # the LLM gateway's usage record for one call to the model, by the key it was made with
            return publish({**base, "kind": "llm", "identity": rec.get("AgentKey") or rec.get("User"),
                            "endUser": rec.get("EndUser"), "model": rec.get("Model"), "status": rec.get("HTTPStatus"),
                            "prompt": rec.get("PromptTokens"), "completion": rec.get("CompletionTokens"),
                            "cacheRead": rec.get("CacheReadTokens"), "cost": rec.get("CostUSD"),
                            "latency": rec.get("LatencyMs"), "error": rec.get("Error") or rec.get("ErrorMessage"),
                            "id": "gl:" + str(rec.get("RequestID") or t)})
        if rec.get("AgentKey") and rec.get("Category") and not rec.get("Device"):
            # AI Guard on an LLM call
            return publish({**base, "kind": "aiguard", "verdict": rec.get("Action") or rec.get("Verdict") or "alert",
                            "flow": "LLM", "direction": rec.get("Direction") or "request",
                            "identity": rec["AgentKey"], "category": rec["Category"],
                            "id": f"gal:{t}:{rec['AgentKey']}:{rec['Category']}"})
        if rec.get("msg") != "Received HTTP request" or not rec.get("Device"):
            return
        h = rec.get("Headers") or {}
        one = lambda k: (h.get(k) or [""])[0]
        cap = one("X-Procyon-Mcp-Cap")
        ev = {**base, "kind": "call", "identity": rec["Device"], "app": rec.get("Host", "").split(".")[0],
              "path": rec.get("Path"), "method": rec.get("Method"),
                        "rpc": one("Mcp-Method"), "tool": one("Mcp-Name"), "request": one("X-Request-Id"),
                        "conversation": one("X-Cymbal-Conversation"),
              "allowed": (json.loads(cap).get("tools") if cap else None),
              "id": "g:" + (one("X-Request-Id") or str(t))}
        acc = _accepted.pop(rec["Device"], None)
        if acc and abs(t - acc["t"]) < 3:
            ev["subject"] = acc["subject"]
        else:
            _last_accept[rec["Device"]] = ev
        return publish(ev)
    if (mm := G_ACCEPT.search(text)):
        # who the accepted identity acts for (a client, or the agent itself): next to the call's audit record
        ev = _last_accept.pop(mm[1], None)
        if ev and abs(t - ev["t"]) < 3 and not ev.get("subject"):
            ev["subject"] = mm[3]
            publish({**base, "kind": "subject", "ref": ev["id"], "subject": mm[3], "id": "gs:" + ev["id"]})
        else:
            _accepted[mm[1]] = {"subject": mm[3], "t": t}
        return
    if (mm := G_POLICY.search(text)):
        return publish({**base, "kind": "policy", "app": mm[1], "identity": mm[2], "agent": mm[4] == "true",
                        "capability": mm[5], "id": f"gp:{t}:{mm[2]}:{mm[5]}"})
    if (mm := G_DENY.search(text)):
        return publish({**base, "kind": "denied", "identity": mm[1], "app": mm[2], "id": f"gd:{t}:{mm[1]}"})
    if (mm := G_FILTER.search(text)):
        return publish({**base, "kind": "filtered", "tool": mm[1], "id": f"gf:{t}:{mm[1]}"})
    if (mm := G_GUARD.search(text)):
        return publish({**base, "kind": "aiguard", "verdict": mm[1], "flow": mm[2], "direction": mm[3],
                        "identity": mm[4], "category": mm[5], "id": f"ga:{t}:{mm[4]}:{mm[3]}"})
    if (mm := G_HELD.search(text)):
        return publish({**base, "kind": "held", "approval": mm[1], "identity": mm[2], "id": f"gh:{mm[1]}"})
    if G_RELEASED.search(text):
        return publish({**base, "kind": "released", "id": f"gr:{t}"})
    if G_RULE.search(text) and "cymbal" in text:
        return publish({**base, "kind": "rule", "text": text[:200], "id": f"gx:{t}"})


# ------------------------------------------------------------------ AIC (am-access)
OAUTH = "/oauth2/realms/root/realms/alpha/"
PENDING = {}


def records(text):
    depth, start = 0, None
    for i, ch in enumerate(text):
        if ch == "{":
            if depth == 0:
                start = i
            depth += 1
        elif ch == "}" and depth:
            depth -= 1
            if depth == 0:
                try:
                    yield json.loads(text[start:i + 1])
                except ValueError:
                    pass


def ours(client):
    return bool(client) and (client.startswith(PREFIX) or client.startswith("https://"))


def aic_record(rec):
    p = rec.get("payload", rec)
    if not isinstance(p, dict):
        return
    http = (p.get("http") or {}).get("request") or {}
    path = urllib.parse.urlparse(http.get("path", "")).path
    if OAUTH not in path:
        return
    endpoint = path.split(OAUTH, 1)[1]
    if endpoint not in ("authorize", "access_token", "par", "revoke"):
        return
    tx = p.get("transactionId")
    if p.get("eventName") == "AM-ACCESS-ATTEMPT":
        detail = (p.get("request") or {}).get("detail") or {}
        query = http.get("queryParameters") or {}
        one = lambda k: detail.get(k) or (query.get(k) or [None])[0]
        PENDING[tx] = {k: one(k) for k in ("client_id", "grant_type", "scope", "audience", "resource")}
        PENDING[tx]["at"] = time.time()
        for k in [k for k, v in PENDING.items() if time.time() - v["at"] > 300]:
            PENDING.pop(k, None)
        return
    if p.get("eventName") != "AM-ACCESS-OUTCOME":
        return
    a = PENDING.pop(tx, None) or {}
    req = (p.get("request") or {}).get("detail") or {}
    res = p.get("response") or {}
    client = a.get("client_id") or req.get("oAuth2Client")
    if not ours(client):
        return
    publish({"src": "aic", "hop": "aic", "t": stamp(p.get("timestamp", "")), "id": "a:" + str(p.get("_id")),
             "endpoint": endpoint, "client": client, "grant": (a.get("grant_type") or "").rsplit(":", 1)[-1],
             "scope": a.get("scope"), "audience": a.get("audience"), "status": res.get("statusCode"),
             "reason": (res.get("detail") or {}).get("reason")})


def aic_lines(line):
    if line.lstrip().startswith("{"):
        for rec in records(line):
            aic_record(rec)


def aic_history():
    end = datetime.now(timezone.utc)
    fmt = "%Y-%m-%dT%H:%M:%SZ"
    out = subprocess.run(["frodo", "log", "fetch", "-c", "am-access", "-b",
                          (end - timedelta(minutes=HISTORY)).strftime(fmt), "-e", end.strftime(fmt), AIC],
                         capture_output=True, text=True).stdout
    for rec in records(ANSI.sub("", out)):
        aic_record(rec)


def follow_aic():
    aic_history()
    while True:
        proc = subprocess.Popen(["frodo", "log", "tail", "-c", "am-access", AIC], stdout=subprocess.PIPE,
                                stderr=subprocess.DEVNULL, text=True, bufsize=1)
        print("[fleetview] following AIC am-access", flush=True)
        for line in proc.stdout:
            aic_lines(ANSI.sub("", line))
        proc.wait()
        time.sleep(5)


# ------------------------------------------------------------------ HTTP
class H(BaseHTTPRequestHandler):
    def send(self, code, body, ctype="application/json"):
        data = body if isinstance(body, bytes) else json.dumps(body).encode()
        self.send_response(code)
        self.send_header("Content-Type", ctype)
        self.send_header("Cache-Control", "no-store")
        self.end_headers()
        self.wfile.write(data)

    def do_GET(self):
        path = urllib.parse.urlparse(self.path).path
        files = {"/": ("index.html", "text/html"), "/style.css": ("style.css", "text/css"),
                 "/view.css": ("view.css", "text/css"), "/view.js": ("view.js", "text/javascript"),
                 "/why.js": ("why.js", "text/javascript")}
        if path in files:
            name, ctype = files[path]
            return self.send(200, (HERE / name).read_bytes(), ctype)
        if path == "/api/config":
            return self.send(200, {"prefix": PREFIX, "gateway": bool(GATEWAY), "aic": bool(AIC)})
        if path == "/api/events":
            return self.stream()
        if path == "/api/model":
            return self.send(200, MODEL)
        return self.send(404, {"error": "not found"})

    def do_POST(self):
        if urllib.parse.urlparse(self.path).path == "/api/model/refresh":
            if self.headers.get("Origin", f"http://localhost:{PORT}") not in (f"http://localhost:{PORT}",
                                                                             f"http://127.0.0.1:{PORT}"):
                return self.send(403, {"error": "forbidden"})
            return self.send(200, reload_model())
        return self.send(404, {"error": "not found"})

    def stream(self):
        self.send_response(200)
        self.send_header("Content-Type", "text/event-stream")
        self.send_header("Cache-Control", "no-store")
        self.end_headers()
        q = queue.Queue()
        with LOCK:
            backlog = list(EVENTS)
            SUBS.append(q)
        try:
            self.wfile.write(f"event: backlog\ndata: {json.dumps(backlog)}\n\n".encode())
            self.wfile.flush()
            while True:
                try:
                    self.wfile.write(f"data: {json.dumps(q.get(timeout=15))}\n\n".encode())
                except queue.Empty:
                    self.wfile.write(b": keep-alive\n\n")
                self.wfile.flush()
        except (BrokenPipeError, ConnectionResetError):
            pass
        finally:
            with LOCK:
                if q in SUBS:
                    SUBS.remove(q)

    def log_message(self, fmt, *args):
        pass


if __name__ == "__main__":
    for d in FLEET:
        threading.Thread(target=follow, args=(kubectl("logs", "-f", "--timestamps", "--since", f"deploy/{PREFIX}{d}"),
                                              fleet_line(d), d), daemon=True).start()
    if GATEWAY:
        threading.Thread(target=follow, args=(kubectl("logs", "-f", "--timestamps", "--since", f"deploy/{GATEWAY}",
                                                      "-c", "log-tailer"), gateway_line, "gateway"), daemon=True).start()
    if AIC:
        threading.Thread(target=follow_aic, daemon=True).start()
    threading.Thread(target=reload_model, daemon=True).start()
    print(f"Fleet view on http://localhost:{PORT}", flush=True)
    ThreadingHTTPServer(("127.0.0.1", PORT), H).serve_forever()
