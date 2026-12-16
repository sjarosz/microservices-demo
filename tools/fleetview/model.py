"""The configuration behind each hop, for the view's "why" panel: read-only, and with no secret in it.

Sources, each optional; what one can't load keeps its last good copy (FLEETVIEW_CACHE):
  - Poppy: the site's /.well-known/poppy.json (FLEETVIEW_SITE): the scopes a personal agent is told about
  - the fleet's source: which scope each MCP tool asks for (need(...) in src/agentfleet)
  - AIC, with frodo's own connection (FLEETVIEW_AIC): the AI agents, their privileges, the CIMD profile
  - PingOne Privilege, by replaying a console request saved as cURL (FLEETVIEW_PRIVILEGE_CURL): identities, keys,
    access policies, Cedar rules, AI Guard. The console session lasts about an hour.

Only named fields are kept. Tokens, secrets and keys (an LLM key's upstream key included) never leave this module.
"""
import base64
import json
import os
import re
import shlex
import subprocess
import time
import urllib.parse
import urllib.request
from pathlib import Path

REPO = Path(__file__).resolve().parents[2]
SITE = os.environ.get("FLEETVIEW_SITE", "").rstrip("/")
AIC = os.environ.get("FLEETVIEW_AIC", "")
PRIVILEGE_CURL = os.environ.get("FLEETVIEW_PRIVILEGE_CURL", "")
PREFIX = os.environ.get("FLEETVIEW_PREFIX", "cymbal-")
CACHE = Path(os.environ.get("FLEETVIEW_CACHE", str(Path.home() / ".cache/fleetview/model.json")))


def _get(url, headers=None, timeout=20):
    req = urllib.request.Request(url, headers={"accept": "application/json", **(headers or {})})
    with urllib.request.urlopen(req, timeout=timeout) as r:
        return json.load(r)


def _value(v):
    """AM wraps config values as {inherited, value}."""
    return v.get("value") if isinstance(v, dict) and "value" in v else v


# ------------------------------------------------------------------ Poppy
def poppy():
    if not SITE:
        return None
    doc = _get(SITE + "/.well-known/poppy.json")
    auth = doc.get("auth") or {}
    return {"scopes": auth.get("scopes") or {}, "hints": auth.get("scope_hints") or {},
            "endpoints": [p.get("endpoint") for p in (doc.get("agent") or {}).get("protocols", [])]}


# ------------------------------------------------------------------ the fleet's source
def requirements():
    """tool -> {server, scope}: the scope each MCP tool asks for, as the code says."""
    src = REPO / "src/agentfleet/cymbal_agents"
    consts = dict(re.findall(r'^(SCOPE_\w+) = "([^"]+)"', (src / "config.py").read_text(), re.M))
    out = {}
    for f in sorted(src.glob("mcp_*.py")):
        server = f.stem.replace("_", "-")
        tool = None
        for line in f.read_text().splitlines():
            if m := re.match(r"\s+async def (\w+)\(", line):
                tool = m[1]
            if (m := re.search(r"need\((SCOPE_\w+)", line)) and tool:
                out[tool] = {"server": server, "scope": consts.get(m[1], m[1])}
            if (m := re.match(r"\s+@mcp\.tool", line)):
                tool = None
        for t in re.findall(r"@mcp\.tool\([^\n]*\)\n\s+async def (\w+)\(", f.read_text()):
            out.setdefault(t, {"server": server, "scope": None})
    return out


# ------------------------------------------------------------------ AIC
def aic():
    if not AIC:
        return None
    info = json.loads(subprocess.run(["frodo", "info", "--json", AIC], capture_output=True, text=True,
                                     timeout=60).stdout or "{}")
    token, am = info.get("bearerToken"), (info.get("host") or "").rstrip("/")
    if not token or not am:
        raise RuntimeError("frodo info gave no token")
    platform = am[:-3] if am.endswith("/am") else am
    realm = am + "/json/realms/root/realms/alpha"
    auth = {"authorization": "Bearer " + token}

    def am_get(path, ver="resource=1.0"):
        return _get(realm + path, {**auth, "accept-api-version": ver})

    agents = {}
    for a in am_get("/realm-config/agents/AIAgent?_queryFilter=true&_fields=_id")["result"]:
        if not a["_id"].startswith(PREFIX):
            continue
        c = am_get("/realm-config/agents/AIAgent/" + a["_id"])
        core, adv, ovr = (c.get(k) or {} for k in ("coreOAuth2ClientConfig", "advancedOAuth2ClientConfig",
                                                   "overrideOAuth2ClientConfig"))
        agents[a["_id"]] = {
            "name": (_value(core.get("clientName")) or [a["_id"]])[0],
            "scopes": _value(core.get("scopes")) or [],
            "grants": [g.rsplit(":", 1)[-1] for g in _value(adv.get("grantTypes")) or []],
            "audiences": _value(adv.get("allowedResourceServerAudienceValues")) or [],
            "restrictToSubjectScopes": ovr.get("restrictTokenExchangeScopesToSubjectTokenScopes"),
            "acceptAudience": ovr.get("acceptAudienceParametersInTokenExchangeRequests"),
            "tokenLifetime": _value(core.get("accessTokenLifetime")),
        }
    q = urllib.parse.urlencode({"_queryFilter": "true", "_fields": "description,permissions,agent/name,"
                                "resource/name,subjectGroups/name"})
    privileges = []
    for p in _get(platform + "/openidm/managed/alpha_aiagentprivilege?" + q,
                  {**auth, "accept-api-version": "resource=1.0"})["result"]:
        agent = (p.get("agent") or {}).get("name") or ""
        if not agent.startswith(PREFIX):
            continue
        privileges.append({
            "agent": agent, "resource": (p.get("resource") or {}).get("name"),
            "scopes": [v for perm in p.get("permissions") or [] if perm.get("type") == "scopes"
                       for v in perm.get("values") or []],
            "groups": [g.get("name") or g.get("_refResourceId") for g in p.get("subjectGroups") or []],
        })
    profile = {}
    try:
        prof = am_get("/realm-config/agents/CIMDProfile/" + PREFIX + "agents", "protocol=2.1,resource=1.0")
        for s in _value((prof.get("coreOAuth2ClientConfig") or {}).get("scopes")) or []:
            name, _, label = s.partition("|")
            profile[name] = label
    except Exception:
        pass
    return {"agents": agents, "privileges": privileges, "profile": profile}


# ------------------------------------------------------------------ PingOne Privilege
def _privilege_session():
    text = Path(PRIVILEGE_CURL).expanduser().read_text().replace("\\\n", " ")
    m = re.search(r"https://[^\s'\"]+/api/[^/\s'\"]+/v1", text)
    if not m:
        raise RuntimeError("no Privilege /api/<tenant>/v1 URL in the cURL file")
    args, h = shlex.split(text), {}
    for flag, val in zip(args, args[1:]):
        if flag in ("-H", "--header"):
            name, _, v = val.partition(":")
            if name.strip().lower() in ("authorization", "x-procyon-session-id", "cookie"):
                h[name.strip().lower()] = v.strip()
        elif flag in ("-b", "--cookie"):
            h["cookie"] = val
    return m[0], h


def _ref_name(ref):
    try:
        return base64.b64decode(ref.get("RefID", "")).decode().rsplit("@@@", 1)[-1]
    except Exception:
        return ""


def _elems(x):
    return (x or {}).get("Elems") or []


def _guard(g):
    if not g:
        return None
    cats = g.get("Categories") or {}
    return {"enabled": g.get("Enabled") and not g.get("Disabled"), "failClosed": g.get("FailClosed"),
            "detectors": sorted(k for k, v in (g.get("Detectors") or {}).items() if v),
            "categories": {k: {"alert": v.get("AlertThreshold"), "sanitize": v.get("SanitizeThreshold"),
                               "block": v.get("BlockThreshold")} for k, v in cats.items()}}


def privilege():
    if not PRIVILEGE_CURL:
        return None
    base, headers = _privilege_session()

    def kind(k):
        try:
            d = _get(f"{base}/{k}", headers, timeout=60)
        except urllib.error.HTTPError as e:   # 401: an expired session, or no permission: never "absent"
            raise RuntimeError(f"GET /{k}: HTTP {e.code} (save a fresh console cURL)") from None
        items = d if isinstance(d, list) else next((v for v in d.values() if isinstance(v, list)), [])
        return {o["ObjectMeta"]["Name"]: o for o in items if o.get("ObjectMeta", {}).get("Name", "").startswith(PREFIX)}

    apps, guard = {}, None
    for n, o in kind("applications").items():
        sp = o.get("Spec") or {}
        conf = sp.get("McpAppConfig") or sp.get("HttpAppConfig") or {}
        apps[n] = {"type": sp.get("AppType"), "description": sp.get("Description"), "auth": conf.get("AuthMode"),
                   "backend": _elems(conf.get("Backends"))[:1], "agentCard": conf.get("EnableAgentCard")}
        guard = guard or _guard(conf.get("AIGuardConfig"))
    identities = {}
    for n, o in kind("nonhumanidentities").items():
        sp = o.get("Spec") or {}
        fed = sp.get("Federation") or {}
        identities[n] = {"description": sp.get("Description"), "enabled": sp.get("Enabled"),
                         "issuer": fed.get("Issuer"), "audience": fed.get("Audience"),
                         "subject": "*" if fed.get("AllowAnySubject") else fed.get("Subject"),
                         "required": (fed.get("RequiredClaims") or {}).get("Map") or {},
                         "maxLifetime": fed.get("MaxTokenLifetimeSec"), "binding": sp.get("SubjectBinding"),
                         "userClaim": sp.get("UserClaim"), "scopes": _elems(sp.get("Scopes"))}
    keys = {}
    for n, o in kind("agentaccesskeys").items():
        sp = o.get("Spec") or {}
        k = {"identity": _ref_name(sp.get("CustodianRef") or {}), "scopes": _elems(sp.get("Scopes")),
             "revoked": sp.get("Revoked"), "notAfter": sp.get("NotAfter")}
        if sp.get("Provider"):
            k["llm"] = {"provider": sp.get("Provider"), "models": _elems(sp.get("AllowedModels")),
                        "rpm": sp.get("RPMLimit"), "tpm": sp.get("TPMLimit"), "budgetTokens": sp.get("BudgetTokens"),
                        "budgetDuration": sp.get("BudgetDuration"), "guard": bool(sp.get("AIGuardConfig"))}
        keys[n] = k
    policies = {}
    for n, o in kind("pacpolicys").items():
        sp = o.get("Spec") or {}
        for action, am in (sp.get("ActionMap") or {}).items():
            for rule in am.get("PolicyRule") or []:
                tools = _elems(((rule.get("Capabilities") or {}).get("Map") or {}).get("tools"))
                policies[n] = {"app": _ref_name(rule.get("ObjectRef") or {}), "action": action,
                               "issuedTo": [_ref_name(r) for r in (o.get("IssuedTo") or {}).get("ObjectRef") or []],
                               "tools": tools or None, "notAfter": o.get("NotAfter"),
                               "description": sp.get("Description")}
    rules = {n: {"state": o.get("State"), "cedar": (o.get("Spec") or {}).get("Cedar"),
                 "description": (o.get("Spec") or {}).get("Description")} for n, o in kind("aipolicys").items()}
    return {"apps": apps, "identities": identities, "keys": keys, "policies": policies, "rules": rules,
            "guard": guard}


# ------------------------------------------------------------------ all of it
SOURCES = {"poppy": poppy, "requirements": requirements, "aic": aic, "privilege": privilege}


def load(previous=None):
    """Loads every source; a source that fails keeps its last good copy and says why."""
    model = previous or {}
    if not model and CACHE.exists():
        try:
            model = json.loads(CACHE.read_text())
        except ValueError:
            model = {}
    model.setdefault("loaded", {})
    model["errors"] = {}
    for name, fn in SOURCES.items():
        try:
            got = fn()
        except Exception as e:
            model["errors"][name] = f"{type(e).__name__}: {e}"[:300]
            continue
        if got is not None:
            model[name] = got
            model["loaded"][name] = time.time()
    try:
        CACHE.parent.mkdir(parents=True, exist_ok=True)
        CACHE.write_text(json.dumps({k: v for k, v in model.items() if k != "errors"}))
        CACHE.chmod(0o600)
    except OSError:
        pass
    return model


if __name__ == "__main__":
    m = load()
    print(json.dumps({"loaded": m["loaded"], "errors": m["errors"],
                      "counts": {k: {kk: len(vv) for kk, vv in v.items() if isinstance(vv, (dict, list))}
                                 for k, v in m.items() if isinstance(v, dict) and k not in ("loaded", "errors")}},
                     indent=1))
