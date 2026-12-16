/* Fleet view: every hop of a conversation as a sequence across eight lanes (server.py /api/events).
 *   fleet   the fleet's trace: message (site -> concierge), exchange (an agent -> AIC, with the issued token's
 *           claims), a2a (concierge -> specialist) and its reply, tool (specialist -> MCP server), idm / core
 *   bff     the site's log: discovery, conversation started, sign-in asked for, connected, reply
 *   gateway the Privilege gateway's log: the identity it accepted for each call (joined onto the fleet hop it
 *           carried, named in the row's subtitle), and rows of their own for AI Guard alerts, filtered tools, refusals, approvals
 *   aic     AIC's am-access log: the personal agent's authorize, token and refresh calls; AIC's copy of exchanges on
 *           request (the fleet's own trace shows the same exchange with the token's claims)
 */
(function () {
  const $ = s => document.querySelector(s);
  const esc = s => String(s ?? '').replace(/[&<>"']/g, c => ({ '&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;', "'": '&#39;' }[c]));
  const L = { agent: 0, site: 1, gw: 2, concierge: 3, experts: 4, mcp: 5, aic: 6, back: 7, llm: 8 };
  const LANES = 9;
  const NODE = { bff: L.site, concierge: L.concierge, account: L.experts, markets: L.experts, trading: L.experts,
                 'mcp-account': L.mcp, 'mcp-invest': L.mcp, idm: L.back, core: L.back };
  let prefix = 'cymbal-', events = [], cleared = 0, selected = null, model = {};
  const whyCtx = list => ({ model, prefix, events: list || events });

  const hms = t => new Date(t * 1000).toLocaleTimeString([], { hour12: false });
  const short = (s, n = 10) => s && String(s).length > n ? String(s).slice(0, n) + '…' : (s || '');
  const scopeOf = c => Array.isArray(c?.scope) ? c.scope.join(' ') : (c?.scope || '');
  const audOf = c => [].concat(c?.aud || []).join(' ');
  const chain = act => { const out = []; while (act && typeof act === 'object') { out.push(act.sub); act = act.act; } return out; };
  const caller = s => s.replace(/-caller$/, '');

  // The identity the gateway should accept for a fleet hop, from the token that went with it.
  function expectedIdentity(e) {
    const c = e.token || {};
    if (!Object.keys(c).length) return '';
    if (c.serviceaccount) {
      const sa = caller(c.serviceaccount.replace(prefix, ''));
      return prefix + (sa === 'bff' ? 'bff' : sa) + '-own';
    }
    const aud = audOf(c);
    if (e.hop === 'message') return prefix + 'muse';
    if (aud.endsWith('account-agent-rs')) return prefix + 'concierge-for-account';
    if (aud.endsWith('trading-agent-rs')) return prefix + 'concierge-for-trading';
    if (aud.endsWith('mcp-account-rs')) return prefix + 'account-agent-for-mcp';
    if (aud.endsWith('mcp-invest-rs')) return prefix + 'trading-agent-for-mcp';
    const llm = aud.match(/^cymbal-(.+)-llm-rs$/);
    if (llm) return prefix + llm[1] + '-for-llm';
    return '';
  }
  const appFor = e => e.hop === 'message' ? prefix + 'concierge'
    : e.hop === 'a2a' ? `${prefix}${e.to}-agent` : e.hop === 'tool' ? prefix + e.to : '';

  // Join each gateway call record to the fleet hop it carried: same identity and app, within a few seconds.
  function join(list) {
    const calls = list.filter(e => e.src === 'gateway' && e.kind === 'call');
    const usage = list.filter(e => e.src === 'gateway' && e.kind === 'llm');
    const used = new Set();
    for (const e of list) {
      if (e.src !== 'fleet' || !['message', 'a2a', 'tool', 'llm'].includes(e.hop)) continue;
      e.expect = expectedIdentity(e);
      const app = appFor(e);
      // an LLM call's usage record comes when the model has answered: up to a few minutes later
      const match = e.hop === 'llm'
        ? usage.find(g => !used.has(g.id) && g.identity === e.expect && g.t >= e.t - 1 && g.t - e.t < 300)
        : calls.find(g => !used.has(g.id) && g.identity === e.expect && (!g.app || g.app === app)
          && Math.abs(g.t - e.t) < 6 && (e.hop !== 'tool' || !g.tool || g.tool === e.tool));
      if (match) { used.add(match.id); e.gw = match; }
    }
    return used;
  }

  function tone(state) {
    if (!state) return 'ok';
    if (/held|auth|needs|sign/.test(state)) return 'auth';
    if (/fail|refus|denied|error|reject/.test(state)) return 'deny';
    return 'ok';
  }

  // What a hop draws: lanes, label, status, the line below.
  function shape(e) {
    const tok = e.token || {};
    if (e.src === 'bff') {
      const m = {
        discovery: [L.agent, L.site, 'reads poppy.json', '', e.agent],
        started: [L.agent, L.site, 'starts a conversation', '', e.agent],
        asks: [L.site, L.agent, 'sign in and approve', 'auth', 'scopes ' + e.scope],
        connected: [L.agent, L.site, 'signed in · connected', 'ok', `client ${e.client} · ${e.scope}`],
        replied: [L.site, L.agent, e.needs ? 'reply · needs approval' : 'reply', e.needs ? 'auth' : 'ok', e.needs ? 'asks for ' + e.needs : ''],
        'web-change': [L.site, L.back, 'profile change (web)', 'ok', e.journey],
      }[e.kind];
      return m && { from: m[0], to: m[1], label: m[2], tone: m[3] || 'ok', status: '', sub: m[4] };
    }
    if (e.src === 'aic') {
      const isAgent = e.client && !e.client.startsWith(prefix);
      if (!isAgent && !$('#showAic').checked) return null;
      const from = isAgent ? L.agent : e.client.includes('concierge') ? L.concierge
        : e.client.includes('mcp-account') ? L.mcp : L.experts;
      const what = e.endpoint === 'access_token' ? `token · ${e.grant || ''}` : e.endpoint;
      const st = e.status ? String(e.status) : '';
      return { from, to: L.aic, label: what, status: st, tone: /^2|^3/.test(st) ? 'ok' : 'deny',
               sub: [e.client, e.scope && 'scope ' + e.scope, e.audience && 'audience ' + e.audience, e.reason].filter(Boolean).join(' · ') };
    }
    if (e.src === 'gateway') {
      const lane = id => !id ? L.site : id.includes('concierge') ? L.concierge
        : /(account|markets|trading)-agent/.test(id) ? L.experts : L.site;
      if (e.kind === 'aiguard') return { from: lane(e.identity), to: L.gw, label: `AI Guard · ${e.category} in the ${e.flow} ${e.direction}`,
                                         status: e.verdict, tone: e.verdict === 'blocked' ? 'deny' : 'auth', sub: e.identity };
      if (e.kind === 'denied') return { from: lane(e.identity), to: L.gw, label: `refused: no policy for ${e.app}`, status: '403', tone: 'deny', sub: e.identity };
      if (e.kind === 'held') return { from: lane(e.identity), to: L.gw, label: 'held for approval', status: e.approval, tone: 'auth', sub: e.identity };
      if (e.kind === 'released') return { from: L.experts, to: L.gw, label: 'approved: released once', status: 'ok', tone: 'ok', sub: '' };
      if (e.kind === 'rule') return { from: L.experts, to: L.gw, label: 'Cedar rule', status: '', tone: 'auth', sub: e.text };
      if (!$('#showGateway').checked) return null;
      if (e.kind === 'filtered') return { from: L.mcp, to: L.gw, label: `tools/list · removed ${e.tool}`, status: '', tone: 'auth', sub: 'not in this identity\'s policy' };
      if (e.kind === 'policy') return { from: lane(e.identity), to: L.gw, label: `policy check · ${e.capability || 'any'}`, status: 'ok', tone: 'ok', sub: `${e.identity} → ${e.app}` };
      if (e.kind === 'llm') return { from: L.gw, to: L.llm, label: `LLM gateway · ${e.model}`, status: String(e.status || ''),
                                     tone: e.status === 200 ? 'ok' : 'deny',
                                     sub: [e.identity, e.endUser && 'for ' + short(e.endUser, 12), `${e.prompt} in (${e.cacheRead || 0} cached) / ${e.completion} out`,
                                           e.cost != null && '$' + Number(e.cost).toFixed(4), e.latency && e.latency + ' ms', e.error].filter(Boolean).join(' · ') };
      if (e.kind === 'call') return { from: lane(e.identity), to: L.gw, label: `${e.app} ${e.tool || e.rpc || ''}`, status: 'accepted', tone: 'ok',
                                      sub: e.identity + (e.subject ? ' · for ' + short(e.subject, 12) : '') };
      return null;
    }
    // the fleet's trace
    const who = tok.serviceaccount ? `own token (${caller(tok.serviceaccount)})` : tok.sub ? `client ${short(tok.sub, 8)}` : 'no token';
    switch (e.hop) {
      case 'message':
        return { from: L.site, to: L.concierge, label: `“${short(e.text, 70)}”`, tone: 'ok', status: e.signed_in ? 'signed in' : 'signed out',
                 sub: [e.author === 'human' ? 'the client\'s words' : 'from ' + (e.agent || 'the personal agent'), who, scopeOf(tok)].filter(Boolean).join(' · '), via: true };
      case 'exchange': {
        const from = e.by === 'concierge' ? L.concierge : e.by === 'mcp-account' ? L.mcp : L.experts;
        return { from, to: L.aic, label: `exchange → ${e.audience}`, status: e.error ? 'refused' : e.cached ? 'cached' : 'issued',
                 tone: e.error ? 'deny' : e.cached ? 'cached' : 'ok',
                 sub: e.error || [`by ${e.by}`, e.scope && 'scope ' + e.scope, chain(tok.act).length && 'act ' + chain(tok.act).join(' ← ')].filter(Boolean).join(' · ') };
      }
      case 'a2a':
        return { from: L.concierge, to: L.experts, label: `${e.to}: ${short(e.request, 60)}`, tone: 'ok', status: '',
                 sub: [who, audOf(tok) && 'aud ' + audOf(tok), scopeOf(tok)].filter(Boolean).join(' · '), via: true };
      case 'a2a-reply':
        return { from: L.experts, to: L.concierge, label: `${e.frm}: ${short(e.reply, 60)}`, status: e.state, tone: tone(e.state),
                 sub: e.scope ? 'needs ' + e.scope : '' };
      case 'tool': {
        const args = e.args ? Object.entries(e.args).map(([k, v]) => `${k}=${short(String(v), 18)}`).join(', ') : '';
        return { from: L.experts, to: L.mcp, label: `${e.frm} · ${e.tool}(${args})`, status: e.state, tone: tone(e.state),
                 sub: [e.to, who, e.approval && 'approval ' + e.approval, e.error].filter(Boolean).join(' · '), via: true };
      }
      case 'idm':
        return { from: L.mcp, to: L.back, label: `IDM ${e.op}`, status: String(e.status || ''), tone: e.status < 300 ? 'ok' : 'deny',
                 sub: `alpha_user ${short(e.client, 8)} · with the client's own IDM token` };
      case 'core':
        return { from: L.mcp, to: L.back, label: e.op + (e.order ? ' · ' + short(e.order, 8) : ''), status: '', tone: 'ok',
                 sub: `gRPC core services · client ${short(e.client, 8)}` };
      case 'llm': {
        const from = e.frm === 'concierge' ? L.concierge : L.experts;
        return { from, to: L.llm, label: `${e.frm} → Claude`, status: '', tone: 'ok',
                 sub: [who, audOf(tok) && 'aud ' + audOf(tok), scopeOf(tok)].filter(Boolean).join(' · '), via: true };
      }
      case 'llm-reply': {
        const to = e.to === 'concierge' ? L.concierge : L.experts;
        return { from: L.llm, to, label: `Claude → ${e.to}`, status: e.stop, tone: e.stop === 'refusal' ? 'deny' : 'ok',
                 sub: `${e.input} new in · ${e.cache_read} cached · ${e.output} out` };
      }
      case 'scope':
        return { from: L.mcp, to: L.mcp, label: `${e.tool} needs ${e.scope}`, status: e.ok ? 'ok' : 'missing',
                 tone: e.ok ? 'ok' : 'auth', sub: `${e.at} · ${e.signed_in ? 'token has ' + (e.has || 'no scopes') : 'signed out'}` };
      case 'stepup': {
        const words = { asked: 'push sent, waiting for the phone', approved: 'approved on the phone', declined: 'declined or no answer',
                        expired: 'no answer in time', not_sent: 'couldn\'t send the push (no phone set up?)', unavailable: 'couldn\'t ask the phone',
                        off: 'step-up off' };
        return { from: e.outcome === 'asked' ? L.mcp : L.aic, to: e.outcome === 'asked' ? L.aic : L.mcp,
                 label: `${e.tool}: phone approval`, status: e.outcome,
                 tone: e.outcome === 'approved' ? 'ok' : e.outcome === 'asked' ? 'auth' : e.outcome === 'off' ? 'info' : 'deny',
                 sub: [words[e.outcome] || e.outcome, e.journey && 'back-channel transaction · ' + e.journey].filter(Boolean).join(' · ') };
      }
      case 'reply':
        return { from: L.concierge, to: L.site, label: `“${short(e.reply, 70)}”`, status: e.needs ? 'needs approval' : '',
                 tone: e.needs ? 'auth' : 'ok', sub: e.needs ? 'asks the client to approve ' + e.needs : '' };
    }
    return null;
  }

  // ------------------------------------------------------------------ drawing
  const pct = lane => (lane + 0.5) / LANES * 100;

  function rowHtml(e, s) {
    const a = Math.min(s.from, s.to), b = Math.max(s.from, s.to);
    const dir = s.from <= s.to ? 'ltr' : 'rtl';
    const dot = s.from === s.to;
    const width = dot ? 0 : (b - a) / LANES * 100;
    const sub = [s.sub, e.gw ? 'via Privilege as ' + e.gw.identity : (s.via && e.expect ? 'Privilege identity ' + e.expect : '')].filter(Boolean).join(' · ');
    const rule = window.FleetWhy ? FleetWhy.chip(e, whyCtx()) : '';
    return `<li class="row ${selected === e.id ? 'sel' : ''}" data-id="${esc(e.id)}"><time>${hms(e.t)}</time>
      <div class="track">
        ${dot ? `<span class="pin ${s.tone}" style="left:${pct(s.from)}%">${esc(s.label)}</span>`
              : `<div class="arrow ${dir} ${s.tone}" style="left:${pct(a)}%;width:${width}%"><span class="lbl">${esc(s.label)}</span>${s.status ? `<span class="st">${esc(s.status)}</span>` : ''}</div>`}
      </div><div class="rsub">${esc(sub)}${rule ? ` <span class="rule">⚖ ${esc(rule)}</span>` : ''}</div></li>`;
  }

  function conversations(list) {
    const out = new Map();
    for (const e of list) {
      if (!e.ctx) continue;
      if (!out.has(e.ctx)) out.set(e.ctx, { first: e.t, text: '' });
      const c = out.get(e.ctx);
      if (e.hop === 'message' && !c.text) c.text = e.text;
    }
    return out;
  }

  function render() {
    const conv = $('#conv').value;
    const list = events.filter(e => e.t >= cleared);
    join(list);
    const convs = conversations(list);
    const sel = $('#conv');
    const have = new Set([...sel.options].map(o => o.value));
    for (const [id, c] of convs) {
      if (!have.has(id)) { const o = document.createElement('option'); o.value = id; o.textContent = `${hms(c.first)} · ${short(c.text, 48) || id.slice(0, 8)}`; sel.appendChild(o); }
    }
    let shown = list.filter(e => !(e.src === 'gateway' && e.kind === 'call' && e._joined));
    if (conv) {
      const c = convs.get(conv);
      const span = list.filter(e => e.ctx === conv).map(e => e.t);
      const lo = Math.min(...span) - 3, hi = Math.max(...span) + 3;
      shown = list.filter(e => e.ctx === conv || (!e.ctx && e.t >= lo && e.t <= hi && e.src !== 'fleet'));
    }
    const html = [];
    let lastCtx = null;
    for (const e of shown) {
      if (e.src === 'gateway' && e.kind === 'call' && list.some(f => f.gw === e)) continue;   // named on its hop
      const s = shape(e);
      if (!s) continue;
      if (e.ctx && e.ctx !== lastCtx) {
        const c = convs.get(e.ctx);
        html.push(`<li class="convhead">Conversation ${esc(e.ctx.slice(0, 8))}<small>${esc(short(c?.text, 90))}</small></li>`);
      }
      if (e.ctx) lastCtx = e.ctx;
      html.push(rowHtml(e, s));
    }
    const rows = $('#rows');
    rows.innerHTML = (html.join('') || '<li class="empty hint">Nothing yet. Ask Muse something about Cymbal.</li>')
;
    lifelines();
    if ($('#follow').checked) rows.scrollTop = rows.scrollHeight;
    tokens(conv ? list.filter(e => e.ctx === conv) : list.filter(e => e.ctx === [...convs.keys()].pop()));
    counts(list);
    if (selected) detail(list.find(e => e.id === selected));
  }

  // The lifelines belong to the lanes box, not to the scrolling rows, so they run the full height of the diagram
  // whatever the scroll position.
  function lifelines() {
    const box = $('.lanes'), head = $('.lanehead');
    if (!box || box.querySelector(':scope > .lifeline')) return;
    box.insertAdjacentHTML('beforeend', [...Array(LANES).keys()].map(i =>
      `<div class="lifeline ${i === L.gw ? 'gw' : ''}" style="top:${head.offsetHeight}px;left:calc(64px + (100% - 64px) * ${(i + 0.5) / LANES})"></div>`).join(''));
  }

  function claimsHtml(c) {
    if (!c || !Object.keys(c).length) return '<p class="hint">no token</p>';
    const acts = chain(c.act);
    const rows = Object.entries(c).filter(([k]) => k !== 'act').map(([k, v]) => {
      let val = typeof v === 'object' ? JSON.stringify(v) : String(v);
      if ((k === 'exp' || k === 'iat') && typeof v === 'number') val += `  (${hms(v)})`;
      return `<dt>${esc(k)}</dt><dd>${esc(val)}</dd>`;
    }).join('');
    const who = c.serviceaccount ? `<span class="chip agent">service account ${esc(c.serviceaccount)}</span>`
      : `<span class="chip user">client ${esc(short(c.sub, 12))}</span>` + acts.map(a => `<span class="arrowtxt">←</span><span class="chip agent">${esc(a)}</span>`).join('');
    return `<div class="chain">${who}</div><dl>${rows}${acts.length ? `<dt>act</dt><dd>${esc(acts.join(' ← '))}</dd>` : ''}</dl>`;
  }

  function detail(e) {
    const box = $('#detail');
    if (!e) { box.innerHTML = 'Click a hop.'; box.classList.add('hint'); return; }
    box.classList.remove('hint');
    const said = e.text || e.request || e.reply;
    const parts = [`<b>${esc(e.hop)}${e.kind ? ' · ' + esc(e.kind) : ''}</b> <span class="hint">${hms(e.t)}${e.ctx ? ' · conversation ' + esc(e.ctx.slice(0, 8)) : ''}</span>`];
    if (said) parts.push(`<div class="said">${esc(said)}</div>`);
    if (e.tool) parts.push(`<p>Tool <b>${esc(e.tool)}</b>${e.args ? ' with ' + esc(JSON.stringify(e.args)) : ''}${e.state ? ' → ' + esc(e.state) : ''}</p>`);
    if (e.hop === 'exchange') parts.push(`<p>${esc(e.by)} exchanged ${e.received ? 'the token it was called with' : 'the client\'s token'} at AIC (RFC 8693) for audience <b>${esc(e.audience)}</b>${e.scope ? ', scopes ' + esc(e.scope) : ''}${e.cached ? ', from its cache' : ''}.</p>`);
    if (e.received) parts.push('<h3 class="hint">Token it was called with</h3>' + claimsHtml(e.received));
    if (e.token) parts.push(`<h3 class="hint">${e.hop === 'exchange' ? 'Token AIC issued' : 'Token sent with this hop'}</h3>` + claimsHtml(e.token));
    if (e.expect) parts.push(`<p>Privilege identity: <b>${esc(e.expect)}</b> ${e.gw ? '✓ accepted' + (e.gw.allowed ? ' · allowed tools ' + esc(e.gw.allowed.join(', ')) : '') + (e.gw.request ? ' · request ' + esc(e.gw.request.slice(0, 8)) : '') : '· no gateway record matched (yet)'}</p>`);
    if (e.src !== 'fleet') parts.push(`<dl>${Object.entries(e).filter(([k]) => !['id', 't', 'src', 'hop'].includes(k) && typeof e[k] !== 'object').map(([k, v]) => `<dt>${esc(k)}</dt><dd>${esc(v)}</dd>`).join('')}</dl>`);
    if (window.FleetWhy) parts.push(FleetWhy.why(e, whyCtx()));
    box.innerHTML = parts.join('');
  }

  // The distinct tokens of a conversation, in the order they appeared: the personal agent's, then each exchange.
  function tokens(list) {
    const seen = new Set(), out = [];
    for (const e of list) {
      if (e.src !== 'fleet' || !e.token || !Object.keys(e.token).length) continue;
      const c = e.token;
      const key = [c.iss, c.sub, audOf(c), scopeOf(c), JSON.stringify(c.act || ''), c.serviceaccount].join('|');
      if (seen.has(key)) continue;
      seen.add(key);
      const title = c.serviceaccount ? `Own token of ${caller(c.serviceaccount)}`
        : e.hop === 'message' ? 'The personal agent\'s token (for the site)'
        : e.hop === 'exchange' ? `Exchanged by ${e.by} for ${e.audience}` : `Token for ${e.to || e.hop}`;
      out.push(`<li><b>${esc(title)}</b>${claimsHtml(c)}</li>`);
    }
    $('#tokens').innerHTML = out.join('') || '<li class="hint">No tokens yet in this conversation.</li>';
  }

  function counts(list) {
    const n = {};
    for (const e of list) {
      const k = e.src === 'gateway' ? 'gateway ' + e.kind : e.src === 'fleet' ? e.hop : e.src + ' ' + (e.kind || e.endpoint || '');
      n[k] = (n[k] || 0) + 1;
    }
    $('#counts').innerHTML = Object.entries(n).sort().map(([k, v]) => `<span class="chip">${esc(k)} ${v}</span>`).join('');
  }

  // ------------------------------------------------------------------ wiring
  $('#rows').addEventListener('click', ev => {
    const li = ev.target.closest('.row');
    if (!li) return;
    selected = li.dataset.id;
    document.querySelectorAll('.row.sel').forEach(r => r.classList.remove('sel'));
    li.classList.add('sel');
    detail(events.find(e => e.id === selected));
  });
  for (const id of ['#conv', '#showGateway', '#showAic']) $(id).addEventListener('change', render);
  $('#clear').addEventListener('click', () => { cleared = Date.now() / 1000; selected = null; render(); });

  let pending = false;
  const later = () => { if (!pending) { pending = true; setTimeout(() => { pending = false; render(); }, 250); } };

  fetch('/api/config').then(r => r.json()).then(c => { prefix = c.prefix || prefix; });
  const showModel = m => { model = m || {}; $('#model').innerHTML = FleetWhy.overview(model); render(); };
  const loadModel = () => fetch('/api/model').then(r => r.json()).then(m => {
    showModel(m);
    if (!m.loaded || !Object.keys(m.loaded).length) setTimeout(loadModel, 4000);   // the server is still loading it
  });
  loadModel();
  $('#refreshModel').addEventListener('click', () => {
    $('#refreshModel').textContent = 'Loading…';
    fetch('/api/model/refresh', { method: 'POST' }).then(r => r.json()).then(showModel)
      .finally(() => { $('#refreshModel').textContent = 'Refresh'; });
  });
  const es = new EventSource('/api/events');
  es.addEventListener('backlog', m => { events = JSON.parse(m.data).filter(e => e.kind !== 'subject'); $('#status').textContent = `live · ${events.length} events`; render(); });
  es.onmessage = m => {
    const ev = JSON.parse(m.data);
    if (ev.kind === 'subject') { const c = events.find(e => e.id === ev.ref); if (c) c.subject = ev.subject; later(); return; }
    events.push(ev); events.sort((a, b) => a.t - b.t); $('#status').textContent = `live · ${events.length} events`; later();
  };
  es.onerror = () => { $('#status').textContent = 'reconnecting…'; };
})();
