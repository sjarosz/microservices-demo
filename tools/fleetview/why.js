// Why each hop turned out as it did: the configuration that applied to it (Poppy, the fleet's code, AIC, Privilege)
// next to what happened at run time. The model comes from /api/model (model.py); it holds no token or secret.
window.FleetWhy = (function () {
  const esc = s => String(s ?? '').replace(/[&<>"']/g, c => ({ '&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;', "'": '&#39;' }[c]));
  const words = s => (Array.isArray(s) ? s : String(s || '').split(/[\s,]+/)).filter(Boolean);
  const code = a => words(a).map(x => `<code>${esc(x)}</code>`).join(' ') || '<span class="hint">none</span>';
  const mark = (ok, text) => `<span class="${ok ? 'yes' : 'no'}">${ok ? '✓' : '✗'} ${text}</span>`;
  const kv = rows => `<dl>${rows.filter(Boolean).map(([k, v]) => `<dt>${esc(k)}</dt><dd>${v}</dd>`).join('')}</dl>`;
  const sec = (title, source, body, tone = '') =>
    `<section class="why ${tone}"><h4>${esc(title)}<small>${esc(source)}</small></h4>${body}</section>`;
  const host = u => { try { return new URL(u).host; } catch (e) { return u || ''; } };
  const scopeOf = c => Array.isArray(c?.scope) ? c.scope.join(' ') : (c?.scope || '');

  let M = {}, prefix = 'cymbal-';
  const P = () => M.privilege || {};
  const A = () => M.aic || {};

  // ------------------------------------------------------------------ building blocks
  // Poppy's scopes, with what AIC shows the client and what the client approved (or was asked for).
  function poppy(highlight, approved, title = 'Poppy: the scopes Cymbal publishes') {
    const sc = (M.poppy || {}).scopes || {};
    if (!Object.keys(sc).length) return '';
    const hints = (M.poppy || {}).hints || {}, prof = A().profile || {}, hi = new Set(words(highlight));
    const tools = scope => Object.entries(M.requirements || {}).filter(([, r]) => r.scope === scope).map(([t]) => t);
    const rows = Object.entries(sc).map(([s, d]) => {
      const h = hints[s] || {};
      const state = approved ? (approved.has(s) ? mark(true, 'approved') : mark(false, 'not approved')) : '';
      return `<tr class="${hi.has(s) ? 'hl' : ''}"><td><code>${esc(s)}</code>${state ? '<br>' + state : ''}</td>
        <td>${esc(d)}${prof[s] ? `<br><span class="hint">AIC consent: “${esc(prof[s])}”</span>` : ''}
        <br><span class="hint">changes: ${esc(h.changes || '?')}${h.personal_data ? ' · personal data' : ''} · tools: ${esc(tools(s).join(', ') || '—')}</span></td></tr>`;
    }).join('');
    return sec(title, '/.well-known/poppy.json · CIMD profile', `<table class="scopes">${rows}</table>`);
  }

  // A Privilege identity and its key: which tokens it accepts, and what the key lets it reach.
  function identity(name, extra = '') {
    if (!name) return '';
    const i = (P().identities || {})[name], k = (P().keys || {})[name];
    if (!i) return sec(`Privilege identity ${name}`, 'PingOne Privilege', '<p class="hint">not in the loaded configuration</p>', 'warn');
    const req = Object.entries(i.required || {}).map(([c, v]) => `${c} = ${v}`).join(', ');
    const rows = [
      ['accepts', `tokens from <code>${esc(host(i.issuer))}</code>`],
      ['audience', `<code>${esc(i.audience)}</code>`],
      req && ['required', `<code>${esc(req)}</code>`],
      ['subject', i.subject === '*' ? `any (the client) · binding <code>${esc(i.binding)}</code>, user claim <code>${esc(i.userClaim || '—')}</code>` : `<code>${esc(i.subject)}</code>`],
      ['enabled', mark(i.enabled !== false, i.enabled !== false ? 'yes' : 'disabled')],
      k && ['key scopes', code(k.scopes) + (k.revoked ? ' ' + mark(false, 'revoked') : '')],
      k?.llm && ['LLM', `${esc(k.llm.provider)} · models ${code(k.llm.models)} · ${k.llm.rpm} req/min · ${Number(k.llm.tpm).toLocaleString()} tokens/min · budget ${Number(k.llm.budgetTokens).toLocaleString()} tokens ${esc(k.llm.budgetDuration)}${k.llm.guard ? ' · AI Guard' : ''}`],
    ];
    return sec(`Privilege identity ${name}`, 'non-human identity + agent access key', (i.description ? `<p>${esc(i.description)}</p>` : '') + kv(rows) + extra);
  }

  // The access policies on an app, and whether one gives it to this identity (and this tool).
  function access(ident, app, tool) {
    const pols = Object.entries(P().policies || {}).filter(([, p]) => p.app === app);
    if (!pols.length) return '';
    const mine = pols.filter(([, p]) => p.issuedTo.includes(ident));
    const lines = pols.map(([n, p]) => {
      const to = p.issuedTo.includes(ident), has = !tool || !p.tools || p.tools.includes(tool);
      return `<li class="${to ? 'hl' : 'dim'}"><code>${esc(n)}</code> → ${code(p.issuedTo)}${p.tools ? `<br><span class="hint">tools:</span> ${p.tools.map(t => `<code class="${t === tool ? 'hl' : ''}">${esc(t)}</code>`).join(' ')}` : ''}
        ${to ? '<br>' + mark(has, tool ? (has ? `allows ${tool}` : `${tool} not listed: removed from tools/list and refused`) : 'gives this app to the identity') : ''}</li>`;
    }).join('');
    const ok = mine.some(([, p]) => !tool || !p.tools || p.tools.includes(tool));
    return sec(`Access to ${app}`, 'Privilege access policies', `<p>${mark(ok, ok ? `a policy gives ${app}${tool ? ' · ' + tool : ''} to ${ident}` : `no policy gives this to ${ident || 'the caller'}: refused`)}</p><ul class="pol">${lines}</ul>`, ok ? '' : 'deny');
  }

  // The Cedar rules that name this tool.
  function cedar(tool, held) {
    const rules = Object.entries(P().rules || {}).filter(([, r]) => (r.cedar || '').includes(`Tool::"${tool}"`));
    if (!rules.length) return '';
    return rules.map(([n, r]) => sec(`Cedar rule ${n}`, `Privilege AI policy · ${r.state}`,
      `${r.description ? `<p>${esc(r.description)}</p>` : ''}<pre class="cedar">${esc(r.cedar)}</pre>
       <p>${r.state === 'Active' ? (held ? mark(false, `held: approval ${esc(held)} waits in the Privilege console`) : 'Active: an unattended call waits for an approval unless one was already given.') : `State ${esc(r.state)}: not enforced.`}</p>`,
      held ? 'auth' : '')).join('');
  }

  // An AI agent's exchange in AIC: the audiences it may ask for, its privilege, and the scopes that result.
  function agentId(by) {
    return by === 'concierge' ? prefix + 'concierge' : ['account', 'markets', 'trading'].includes(by) ? `${prefix}${by}-agent` : '';
  }
  function exchange(by, audience, wanted, had, granted, error) {
    const id = agentId(by);
    const a = (A().agents || {})[id];
    const priv = (A().privileges || []).find(p => p.agent === id && p.resource === audience);
    if (!id) return sec(`Exchange by ${by}`, 'AIC', `<p>${esc(by)} is an OAuth client, not an AI agent: AIC lets it exchange only tokens whose <code>may_act</code> names it (set by the access token script).</p>`);
    const w = new Set(words(wanted)), h = new Set(words(had)), allowed = new Set(priv ? priv.scopes : []);
    const rows = [
      a && ['may ask for', words(a.audiences).map(x => `<code class="${x === audience ? 'hl' : ''}">${esc(x)}</code>`).join(' ')],
      a && ['audience', mark(words(a.audiences).includes(audience), audience)],
      ['privilege', priv ? `${code(priv.scopes)} for group ${code(priv.groups)}` : mark(false, 'no privilege for this resource')],
      a && ['scopes kept', a.restrictToSubjectScopes ? 'within the subject token\'s (what the client approved)' : 'not limited to the subject token'],
      wanted && ['wanted', code(wanted)],
      had && ['client approved', code(had)],
      ['asked for', granted ? code(granted) : '<span class="hint">nothing: no exchange</span>'],
    ];
    let why = '';
    if (wanted && had) {
      const miss = [...w].filter(s => !h.has(s));
      if (miss.length) why = `<p>${mark(false, `not approved by the client: ${miss.join(' ')}`)}. A tool that needs it asks the client through Poppy.</p>`;
    }
    if (priv && granted) {
      const over = words(granted).filter(s => !allowed.has(s));
      if (over.length) why += `<p>${mark(false, `outside the privilege: ${over.join(' ')}`)}</p>`;
    }
    if (error) why += `<p>${mark(false, esc(error))}</p>`;
    return sec(`AIC: ${id} exchanges for ${audience}`, 'AI agent + AI agent privilege (RFC 8693)', kv(rows) + why, error ? 'deny' : '');
  }

  // The scope a tool needs (the fleet's code) and the check the MCP server made at run time.
  function scopeCheck(tool, check) {
    const r = (M.requirements || {})[tool];
    if (!r && !check) return '';
    const need = check?.scope || r?.scope;
    if (!need) return sec(`${tool}: no scope needed`, `${r?.server || ''} · the fleet's code`, '<p>Works signed out: public fund data.</p>');
    const desc = ((M.poppy || {}).scopes || {})[need];
    let body = `<p><code>${esc(tool)}</code> asks for <code>${esc(need)}</code>${desc ? ` — <span class="hint">${esc(desc)}</span>` : ''}</p>`;
    if (check) {
      body += kv([['token had', check.signed_in ? code(check.has) : '<span class="hint">no client token (signed out)</span>'],
                  ['result', check.ok ? mark(true, 'allowed') : mark(false, check.signed_in ? `missing ${need}: SIGN_IN_REQUIRED, the client is asked to approve it` : 'signed out: SIGN_IN_REQUIRED, the client is asked to sign in')]]);
    }
    return sec(`Scope check in ${r?.server || check?.at || 'the MCP server'}`, 'need() in the fleet\'s code, at run time', body, check && !check.ok ? 'auth' : '');
  }

  function guard(category) {
    const g = P().guard;
    if (!g) return '';
    const c = (g.categories || {})[category] || {};
    return sec('AI Guard', 'the same guard on every Cymbal app and LLM key', kv([
      ['enabled', mark(!!g.enabled, g.enabled ? 'yes' : 'no') + (g.failClosed ? ' · fails closed' : ' · fails open')],
      category && ['category', `<code>${esc(category)}</code>: alert at ${c.alert ?? '?'} · sanitize at ${c.sanitize ?? '?'} · block at ${c.block ?? '?'}`],
      ['detectors', code(g.detectors)],
    ]) + (category && c.block > 1 ? '<p class="hint">Block and sanitize are above the top of the scale: the guard only alerts.</p>' : ''));
  }

  // ------------------------------------------------------------------ per hop
  function near(events, e, test, secs = 10) {
    return events.filter(x => x !== e && test(x) && Math.abs(x.t - e.t) < secs && (!e.ctx || !x.ctx || x.ctx === e.ctx))
      .sort((a, b) => Math.abs(a.t - e.t) - Math.abs(b.t - e.t))[0];
  }

  function why(e, ctx) {
    if (!e) return '';
    M = ctx.model || {}; prefix = ctx.prefix || prefix;
    const tok = e.token || {}, out = [];
    if (e.src === 'bff') {
      if (e.kind === 'asks') out.push(poppy(e.scope, null, 'Poppy: Cymbal asks the personal agent for'),
        `<p class="note">The BFF sends a Poppy authorization event. Muse sends the client to AIC, which shows the consent text and (for <code>orders:write</code>) a push approval.</p>`);
      else if (e.kind === 'connected') out.push(poppy(e.scope, new Set(words(e.scope)), 'Poppy: the client approved'));
      else if (e.kind === 'discovery' || e.kind === 'started') out.push(poppy('', null));
    }
    if (e.src === 'fleet') switch (e.hop) {
      case 'message':
        out.push(poppy('', e.signed_in ? new Set(words(scopeOf(tok))) : null, e.signed_in ? 'Poppy: what this client approved for their agent' : 'Poppy: signed out, nothing approved yet'));
        out.push(identity(e.expect), access(e.expect, prefix + 'concierge'));
        break;
      case 'exchange':
        out.push(exchange(e.by, e.audience, e.wanted, e.had || (e.received ? scopeOf(e.received) : ''), e.scope, e.error));
        if (e.purpose === 'llm') out.push(`<p class="note">For ${esc(e.by)}'s own calls to Claude, made for this client.</p>`);
        break;
      case 'a2a': {
        const ex = near(ctx.events, e, x => x.hop === 'exchange' && x.by === 'concierge' && !x.purpose, 5);
        if (!e.signed_in) out.push(`<p class="note">Signed out: the concierge sends its own token, so ${esc(e.to)} can use only what needs no sign-in.</p>`);
        else if (e.own) out.push(`<p class="note">The client approved none of ${code(e.wanted) || 'the scopes'} this specialist works with, so the concierge sends its own token: the specialist answers as if signed out and asks for what it needs.</p>`);
        if (ex) out.push(exchange('concierge', ex.audience, ex.wanted, ex.had, ex.scope, ex.error));
        out.push(identity(e.expect), access(e.expect, `${prefix}${e.to}-agent`));
        break;
      }
      case 'a2a-reply':
        if (e.state === 'auth-required') out.push(poppy(e.scope, null, 'Needs the client\'s approval'),
          '<p class="note">The concierge ends its turn as auth-required; the BFF turns it into a Poppy authorization event.</p>');
        break;
      case 'tool': {
        const check = near(ctx.events, e, x => x.hop === 'scope' && x.tool === e.tool, 10);
        const held = e.approval || near(ctx.events, e, x => x.src === 'gateway' && x.kind === 'held', 15)?.approval;
        out.push(scopeCheck(e.tool, check), identity(e.expect), access(e.expect, prefix + e.to, e.tool), cedar(e.tool, e.state === 'held' ? held : ''));
        break;
      }
      case 'scope':
        out.push(scopeCheck(e.tool, e));
        break;
      case 'llm': {
        const g = e.gw;
        out.push(identity(e.expect, g ? kv([['this call', `${esc(g.model)} · ${g.prompt} in (${g.cacheRead || 0} cached) · ${g.completion} out · $${Number(g.cost || 0).toFixed(4)} · ${g.latency} ms · HTTP ${g.status}`], g.endUser && ['for', `<code>${esc(g.endUser)}</code>`]]) : ''));
        if (e.hop === 'llm' && tok.aud && !tok.serviceaccount) {
          const ex = near(ctx.events, e, x => x.hop === 'exchange' && x.purpose === 'llm', 60);
          if (ex) out.push(exchange(ex.by, ex.audience, ex.wanted, ex.had, ex.scope, ex.error));
        }
        break;
      }
    }
    if (e.src === 'gateway') {
      if (e.kind === 'aiguard') out.push(guard(e.category));
      if (e.kind === 'denied') out.push(identity(e.identity), access(e.identity, e.app));
      if (e.kind === 'held' || e.kind === 'released' || e.kind === 'rule') out.push(cedar('place_order', e.kind === 'held' ? e.approval : ''));
      if (e.kind === 'filtered') out.push(`<p class="note"><code>${esc(e.tool)}</code> is not in the caller's access policy, so the gateway removed it from <code>tools/list</code>.</p>`);
      if (e.kind === 'llm') out.push(identity(e.identity));
      if (e.kind === 'call' || e.kind === 'policy') out.push(identity(e.identity), access(e.identity, e.app, e.tool));
    }
    const body = out.filter(Boolean).join('');
    return body ? `<h3 class="whyhead">Why <small>the configuration behind this hop</small></h3>${body}` : '';
  }

  // A short line for the row: the rule that decided the hop.
  function chip(e, ctx) {
    M = ctx.model || {}; prefix = ctx.prefix || prefix;
    if (e.hop === 'tool') {
      const r = (M.requirements || {})[e.tool];
      const pol = Object.entries(P().policies || {}).find(([, p]) => p.app === prefix + e.to && p.issuedTo.includes(e.expect));
      const ru = Object.entries(P().rules || {}).find(([, x]) => x.state === 'Active' && (x.cedar || '').includes(`Tool::"${e.tool}"`));
      return [r?.scope ? `needs ${r.scope}` : 'no scope', pol && `policy ${pol[0]}`, ru && `cedar ${ru[0]}`].filter(Boolean).join(' · ');
    }
    if (e.hop === 'a2a') {
      const pol = Object.entries(P().policies || {}).find(([, p]) => p.app === `${prefix}${e.to}-agent` && p.issuedTo.includes(e.expect));
      return pol ? `policy ${pol[0]}` : '';
    }
    if (e.hop === 'exchange') {
      const p = (A().privileges || []).find(x => x.agent === agentId(e.by) && x.resource === e.audience);
      return p ? `AIC privilege ${e.by} → ${e.audience}` : '';
    }
    if (e.hop === 'scope') return e.ok ? '' : `Poppy asks for ${e.scope}`;
    if (e.hop === 'llm') {
      const k = (P().keys || {})[e.expect];
      return k?.llm ? `key ${e.expect} · ${k.llm.models.join(', ')}` : '';
    }
    return '';
  }

  // The scopes end to end: Poppy → the tools that need each → the AI agents' privileges that carry it.
  function overview(model) {
    M = model || {};
    const sc = Object.keys((M.poppy || {}).scopes || {});
    const srcs = ['poppy', 'requirements', 'aic', 'privilege'].map(s => {
      const t = (M.loaded || {})[s], err = (M.errors || {})[s];
      return `<li>${t ? mark(!err, s) : mark(false, s)} <span class="hint">${t ? new Date(t * 1000).toLocaleTimeString([], { hour12: false }) : 'not loaded'}${err ? ' · kept last copy: ' + esc(err) : ''}</span></li>`;
    }).join('');
    const rows = sc.map(s => {
      const tools = Object.entries(M.requirements || {}).filter(([, r]) => r.scope === s).map(([t]) => t);
      const privs = (A().privileges || []).filter(p => p.scopes.includes(s)).map(p => `${p.agent.replace(prefix, '')}→${p.resource.replace(prefix, '')}`);
      return `<tr><td><code>${esc(s)}</code></td><td>${esc(tools.join(', '))}</td><td class="hint">${esc(privs.join(', '))}</td></tr>`;
    }).join('');
    const rules = Object.entries(P().rules || {}).map(([n, r]) => `<li><code>${esc(n)}</code> · ${esc(r.state)}</li>`).join('');
    return `<ul class="sources">${srcs}</ul>
      ${rows ? `<table class="scopes"><tr><th>Poppy scope</th><th>tools that need it</th><th>AIC privileges</th></tr>${rows}</table>` : ''}
      ${rules ? `<p class="hint">Cedar rules</p><ul class="sources">${rules}</ul>` : ''}`;
  }

  return { why, chip, overview };
})();
