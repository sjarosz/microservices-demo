# Plan: PingOne Protect detects AI agents at Cymbal

Status: plan, 2026-12-17. Nothing built yet.

## Why

Agents come to Cymbal two ways:

- **Through Poppy.** The agent is declared: it's named by its client ID, signs its requests, and holds a token the
  client consented to. Protect has nothing to add here.
- **Through the browser.** The agent drives the website the way a person would: Muse before Poppy was on, ChatGPT's
  cloud browser, the Claude browser extension. Cymbal can't tell it from the client, and it may type the client's
  password or click "Allow" on a consent page itself.

PingOne Protect's Bot Detection predictor now names AI agents, from signals the web Signals SDK collects in the
browser. With it, Cymbal can:

1. **Steer browsing agents to Poppy:** "you're an agent, use the front door."
2. **Make sure a person signs in and consents:** an agent can't sign itself in or approve its own access.
3. **Show it:** the before/after video gets a third act, where Muse browsing is detected and pointed at Poppy.

## What Protect offers (docs as of December 2026)

- **The web Signals SDK** is loaded from `https://apps.pingone.com/signals/web-sdk/<version>/signals-sdk.js`, or
  installed from npm as `@ping-identity/pingone-signals-web-sdk`. Agent detection needs version 5.6.10 or later; the
  latest is 5.6.11.
- **Turning detection on:** call `_pingOneSignals.init({ isIAFDetectionEnabled: true, agentIdentification: true,
  behavioralDataCollection: true, … })`, then send `_pingOneSignals.getData()` with the risk evaluation.
- **Bot Detection rules for agents:**

  | Rule | Detects | Applies to Cymbal |
  |---|---|---|
  | 660 | AI agent detected (AI-assisted or scripted browser control) | Yes |
  | 661 | ChatGPT cloud browser | Yes |
  | 663 | Manus browser extension | Yes |
  | 664 | Claude browser extension | Yes |
  | 665 | Skyvern | Yes |
  | 666 | Anchor | Yes |
  | 674 | Muse, Meta's personal AI agent (SDK 5.6.0 or later) | Yes: our demo agent |
  | 668, 669, 671 | Claude Code, Codex, Copilot | No: workforce flows only, and they need the PingID Device Trust agent |

- **What Protect does with it:** a detected bot gives a HIGH result with bot mitigation recommended. The docs say
  Protect "can also identify specific AI agent types" in the response, but don't give the field names.
- **Rules can be excluded** from the predictor. There's no documented separate "agent" class, so policy
  "agent → steer, bot → block" has to be built from the response, in the journey or the BFF.
- **Licensing:** Bot Detection needs a PingOne Protect licence. A PingOne Risk licence doesn't cover it.
- **The SDK is required.** Server-only signals, such as the user agent, don't drive the agent rules. Poppy calls
  (server to server) can't be scored this way, and don't need to be.

## Where it goes

```
Browser (client, or an agent driving it)
  │ Signals SDK, put on every page by the BFF (the existing data-slot decoration; core HTML unchanged)
  │
  ├─ sign-in modal ─> AIC journey: PingOne Protect Initialize ... Evaluation ─> outcome
  │                    Cymbal-SignIn, Cymbal-AgentSignInPassword, the step-ups
  │                    "AI agent" branch: no password sign-in by an agent; offer Poppy instead
  │
  ├─ /connect (consent) ─> BFF: a risk evaluation before it accepts "Allow"
  │                        agent detected: refuse; a person must approve
  │
  └─ browsing ─> POST /bff/signals (once a session, and again after sign-in)
                 BFF: a risk evaluation; the result is kept with the session
                 agent detected: pages point the agent at /.well-known/poppy.json, and the BFF logs it
```

Poppy itself (`/poppy/conversations`) is unchanged: the agent there is already known.

## Phases

### 0. Prove it (read-only, plus one test page)

Each item answers an open question before anything is built:

1. **Licence and configuration:** check that the PingOne environment behind AIC's `pingOneWorkerService` has
   Protect licensed and Bot Detection in its risk policy. Read-only.
2. **Response shape:** create one risk evaluation from a scratch page with the SDK, flags on, and record where the
   agent rule and agent type appear in the response. This sets the BFF's parsing and the journey's outcome mapping.
3. **Does it see our agents?**
   - Muse browsing (rule 674), which you drive.
   - The Claude browser extension (rule 664), driven by Claude in Chrome.
   - A plain browser with no agent: no detection expected.
4. **AIC's Protect nodes:** check whether the PingOne Protect Initialize node can pass `isIAFDetectionEnabled`. If not,
   the modal starts the SDK with the flags itself, and the Evaluation node only collects its data.

### 1. Collect signals on every page (BFF only)

- Add the Signals SDK, a pinned version, to the BFF's assets, and start it from the same slot that loads the modal.
  - Flags: `isIAFDetectionEnabled`, `agentIdentification`, `behavioralDataCollection`.
  - Environment: from config, `PROTECT_ENV_ID`.
- Allow `https://apps.pingone.com` in the CSP, for scripts, connections and styles.
- The modal handles `PingOneProtectInitializeCallback` and `PingOneProtectEvaluationCallback`:
  - The Ping journey client 2.5.0 already in `web/` knows these types; the `@forgerock/protect` module wires them
    to the SDK.
  - Until then, journeys with those nodes would show "unsupported step".

### 2. Score the sign-ins (AIC journeys)

- Add PingOne Protect Initialize and Evaluation nodes to `Cymbal-SignIn` and `Cymbal-AgentSignInPassword`, and to the
  two step-ups, early in each journey. Outcomes:
  - **AI agent detected:** a message, "This looks like an AI agent. Agents connect through Poppy:
    <site>/.well-known/poppy.json", then failure. The agent stops, and the client signs in themselves.
  - **High (another bot):** failure.
  - **Medium:** the phone push already used for step-up.
  - **Low:** continue.
- Report the outcome back to Protect when the journey ends (the completion status feedback), so its models learn.
- These are journey changes, made the same way as before: export a backup, show the diff, then import.

### 3. A person approves (BFF consent gate)

- `/connect` sends the SDK data with the decision. Before honouring "Allow", the BFF creates a risk evaluation:
  - the user;
  - the client's IP, from `X-Forwarded-For` at the ingress;
  - the signals;
  - the flow type, authorization.
- **An agent is detected:** the BFF refuses with "Ask the person to approve this themselves", and logs it.
- **Protect can't be reached:** the BFF fails open, behind a setting, logs it, and fleetview shows it.
- The BFF needs a PingOne worker app with Protect's risk-evaluation rights.
  - New: `cymbal-bff-protect`, in the PingOne environment behind AIC, with credentials in `secrets.json` and a k8s
    Secret.
  - Alternatively, reuse what AIC's worker service uses, if you'd rather not add one.

### 4. Steer browsing agents to Poppy

- **When:** after the page loads (once a session, and again after sign-in), the SDK data is posted to
  `/bff/signals`. The BFF evaluates it and stores the verdict with the session in Redis.
- **What a detected agent sees:**
  - a visible notice in the modal slot: "Agents: please use Poppy";
  - a `Link: </.well-known/poppy.json>; rel="poppy"` header on pages;
  - in the HTML, a `<link>` with the same, which agents read.

  The site keeps working: a person browsing isn't blocked by a false positive.
- **Logs and fleetview** show "AI agent browsing: <type>", as a hop in the trace.
- **Rate limits:** at most one evaluation per session per 10 minutes, to stay inside Protect's quotas and cost.

### 5. Tests and docs

- **A fake Protect in `bff_test.go`:**
  - risk evaluations, with a request that sets agent / bot / low;
  - consent refused for an agent;
  - fail open;
  - the session verdict and the poppy link header.
- **`docs/poppy.md`:** a "Browsing agents" section. A `docs/protect.md` with the policy, the rules, and what each
  outcome does.
- **Demo script:** before, an agent browses; it's detected and pointed to Poppy; after, the agent connects through
  Poppy.

## Decisions for you

1. **What a detected agent gets at sign-in:** refused and pointed to Poppy, as planned, or allowed with a phone push?
2. **Consent gate when Protect is down:** fail open, as planned, or closed?
3. **A new PingOne worker app for the BFF** (`cymbal-bff-protect`), or reuse an existing one?
4. **The SDK on every page:** this goes through the BFF's existing decoration, so the core HTML doesn't change, but
   core pages would run the script. Is that OK under the "ask before changing the core app" rule?
5. **A new risk policy** (`cymbal-agents`) in the PingOne environment, or use its default?

## Risks

- **Detection quality:** agents change faster than rules. Rule 660 is generic, and misses are possible, so never
  rely on it alone for consent. The Poppy path stays the secure one.
- **False positives on people:** browser extensions and automation-like accessibility tools. Hence steer, don't
  block, when browsing.
- **Privacy:** behavioural data collection (keyboard and mouse) needs to be covered by the site's privacy notice.
- **Licence:** the plan depends on Protect being licensed in the PingOne environment linked to the tenant.
- **Response fields** aren't documented yet. Phase 0 settles them; until then, parsing is a guess.

## Sources

- [PingOne Protect SDK for Web](https://developer.pingidentity.com/pingone-api/native-sdks/pingone-risk-sdks/risk_evaluation_sdk_web.html)
- [Protect SDK changelog](https://developer.pingidentity.com/pingone-api/native-sdks/pingone-risk-sdks/protect_sdk_changelog.html)
- [Predictor rules](https://docs.pingidentity.com/pingone/threat_protection_using_pingone_protect/p1_protect_predictor_rules.html)
- [Predictors](https://docs.pingidentity.com/pingone/threat_protection_using_pingone_protect/p1_protect_risk_predictors.html)
