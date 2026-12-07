// The shop assistant: a search-and-ask panel the BFF adds to every page. It asks the shop's own /ask endpoint (the
// NLWeb protocol) and shows the answer as product cards while it streams in. Everything the answer contains is
// placed as text, never as markup, and only links and pictures on the shop's own origin are used.
(() => {
  if (window.__shopAssistant) return;
  window.__shopAssistant = true;

  const KEY = 'shop-assistant', KEEP = 6, MAX_QUERY = 500;
  const TRY = ['Something to keep the sun out of my eyes', 'A gift for someone who loves cooking', 'What goes with a tank top?'];
  const state = load();

  function load() {
    try {
      const s = JSON.parse(sessionStorage.getItem(KEY));
      if (s && Array.isArray(s.turns)) return s;
    } catch (_) { /* start fresh */ }
    return { open: false, turns: [] };
  }
  function save() {
    state.turns = state.turns.slice(-KEEP);
    try { sessionStorage.setItem(KEY, JSON.stringify(state)); } catch (_) { /* private mode: nothing kept */ }
  }

  function el(tag, cls, text) {
    const n = document.createElement(tag);
    if (cls) n.className = cls;
    if (text != null) n.textContent = text;
    return n;
  }
  // A link or picture is used only when it points at this shop.
  function own(u) {
    try {
      const url = new URL(u, location.origin);
      return url.origin === location.origin ? url : null;
    } catch (_) { return null; }
  }

  // One product out of an NLWeb result item, or null when it is not a product page of this shop.
  function product(item) {
    const so = item.schema_object || {};
    const url = own(item.url || so.url);
    const m = url && url.pathname.match(/^\/product\/([A-Za-z0-9]+)$/);
    if (!m) return null;
    const offer = Array.isArray(so.offers) ? so.offers[0] : so.offers;
    const image = own(so.image);
    return {
      id: m[1], url: url.pathname, name: String(item.name || so.name || 'Product'),
      why: String(item.description || so.description || ''), score: Number(item.score) || 0,
      image: image ? image.pathname : '', price: offer ? String(offer.price || '') : '',
      currency: offer ? String(offer.priceCurrency || '') : '',
    };
  }
  function money(p) {
    const n = Number(p.price);
    if (!p.price || isNaN(n)) return '';
    try { return new Intl.NumberFormat(undefined, { style: 'currency', currency: p.currency || 'USD' }).format(n); }
    catch (_) { return p.price + ' ' + p.currency; }
  }

  function card(p) {
    const c = el('article', 'sa-card');
    const img = el('img');
    img.alt = ''; img.loading = 'lazy';
    if (p.image) img.src = p.image;
    const body = el('div');
    const h = el('h3'), a = el('a', null, p.name);
    a.href = p.url; h.append(a);
    body.append(h);
    const price = money(p);
    if (price) body.append(el('p', 'sa-price', price));
    if (p.why) body.append(el('p', 'sa-why', p.why));
    const form = el('form');                       // the frontend's own add-to-cart, exactly as its product page posts it
    form.method = 'POST'; form.action = '/cart';
    for (const [k, v] of [['product_id', p.id], ['quantity', '1']]) {
      const i = el('input'); i.type = 'hidden'; i.name = k; i.value = v; form.append(i);
    }
    const add = el('button', null, 'Add to cart');
    add.type = 'submit'; add.setAttribute('aria-label', 'Add ' + p.name + ' to cart');
    form.append(add); body.append(form);
    form.addEventListener('submit', () => { state.open = false; save(); });   // the cart page comes next: step aside
    c.append(img, body);
    return c;
  }

  // --- the panel
  const root = el('div', 'sa-root');
  const launch = el('button', 'sa-launch');
  launch.type = 'button'; launch.setAttribute('aria-haspopup', 'dialog');
  launch.innerHTML = '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" aria-hidden="true"><circle cx="11" cy="11" r="7"/><path d="M20 20l-3.5-3.5"/></svg>';
  launch.append(el('span', null, 'Ask the shop'));

  const panel = el('section', 'sa-panel');
  panel.setAttribute('role', 'dialog'); panel.setAttribute('aria-label', 'Ask the shop');
  const head = el('header', 'sa-head');
  const close = el('button', null, '×');
  close.type = 'button'; close.setAttribute('aria-label', 'Close');
  head.append(el('h2', null, 'Ask the shop'), close);
  const log = el('div', 'sa-log');
  log.setAttribute('aria-live', 'polite');
  const form = el('form', 'sa-form');
  const input = el('input', 'sa-input');
  input.type = 'text'; input.maxLength = MAX_QUERY; input.autocomplete = 'off';
  input.placeholder = 'Describe what you are looking for';
  input.setAttribute('aria-label', 'Your question');
  const send = el('button', null, 'Ask');
  send.type = 'submit';
  form.append(input, send);
  panel.append(head, log, form, el('p', 'sa-foot', 'Answers are written by AI from this shop’s catalog. Prices are shown in US dollars.'));
  root.append(launch, panel);

  function setOpen(open) {
    state.open = open; save();
    document.documentElement.classList.toggle('sa-open', open);
    if (open) input.focus(); else launch.focus();
  }
  launch.addEventListener('click', () => setOpen(true));
  close.addEventListener('click', () => setOpen(false));
  panel.addEventListener('keydown', (e) => { if (e.key === 'Escape') setOpen(false); });

  function intro() {
    const hint = el('p', 'sa-hint', 'Ask in your own words and the shop will find what fits. For example:');
    const tries = el('div', 'sa-try');
    for (const t of TRY) {
      const b = el('button', null, t);
      b.type = 'button';
      b.addEventListener('click', () => ask(t));
      tries.append(b);
    }
    log.append(hint, tries);
  }
  function scroll() { log.scrollTop = log.scrollHeight; }

  // Draws one question and its answer; returns the pieces a live answer keeps filling in.
  function turnView(query) {
    const status = el('p', 'sa-status'), cards = el('div', 'sa-cards');
    log.append(el('p', 'sa-q', query), cards, status);
    return { status, cards };
  }
  function show(view, products, note) {
    view.cards.replaceChildren(...products.map(card));
    view.status.classList.remove('sa-busy');
    view.status.textContent = note;
  }
  function summary(products) {
    if (!products.length) return 'Nothing in the shop matches that. Try describing it another way.';
    return products.length === 1 ? 'One match.' : products.length + ' matches, best first.';
  }

  function said(text) { return { said: text }; }   // a failure with words meant for the person

  let busy = false;
  async function ask(query) {
    query = String(query || '').trim().slice(0, MAX_QUERY);
    if (!query || busy) return;
    busy = true; send.disabled = true; input.value = '';
    if (!state.turns.length) log.replaceChildren();
    const view = turnView(query);
    view.status.classList.add('sa-busy');
    view.status.textContent = 'Looking';
    scroll();

    const found = new Map();
    const ranked = () => [...found.values()].sort((a, b) => b.score - a.score);
    let note = '';
    try {
      const params = new URLSearchParams({ query, streaming: 'true' });
      const prev = state.turns.slice(-3).map((t) => t.q.replace(/,/g, ' '));
      if (prev.length) params.set('prev', prev.join(','));
      const res = await fetch('/ask?' + params, { headers: { Accept: 'text/event-stream' }, credentials: 'omit' });
      if (res.status === 429) throw said('The shop is answering a lot of questions right now. Try again in a minute.');
      if (!res.ok || !res.body) throw said('The assistant is not available right now. You can still browse the shop.');
      const reader = res.body.pipeThrough(new TextDecoderStream()).getReader();
      let buffer = '';
      for (;;) {
        const { value, done } = await reader.read();
        if (done) break;
        buffer += value;
        let cut;
        while ((cut = buffer.indexOf('\n\n')) >= 0) {
          const event = buffer.slice(0, cut); buffer = buffer.slice(cut + 2);
          const data = event.split('\n').filter((l) => l.startsWith('data:')).map((l) => l.slice(5).trim()).join('');
          if (!data) continue;
          let msg;
          try { msg = JSON.parse(data); } catch (_) { continue; }
          if (msg.message_type !== 'result' || !Array.isArray(msg.content)) continue;
          for (const item of msg.content) {
            const p = product(item);
            if (p && (!found.has(p.id) || found.get(p.id).score < p.score)) found.set(p.id, p);
          }
          view.cards.replaceChildren(...ranked().map(card));
          scroll();
        }
      }
      note = summary(ranked());
    } catch (e) {
      note = found.size ? summary(ranked())
        : (e && e.said) || 'The assistant could not be reached. Check your connection and try again.';
    }
    const products = ranked();
    show(view, products, note);
    state.turns.push({ q: query, items: products, note });
    save(); scroll();
    busy = false; send.disabled = false;
    if (state.open) input.focus();
  }
  form.addEventListener('submit', (e) => { e.preventDefault(); ask(input.value); });

  function start() {
    document.body.append(root);
    if (state.turns.length) for (const t of state.turns) show(turnView(t.q), t.items || [], t.note || '');
    else intro();
    if (state.open) { document.documentElement.classList.add('sa-open'); scroll(); }
  }
  if (document.body) start(); else document.addEventListener('DOMContentLoaded', start);
})();
