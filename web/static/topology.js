'use strict';
// The Topology screen: internet → WAN links → gateway → switches → access
// points → clients, drawn from the same snapshot as every other screen.
// Loaded before app.js; it uses app.js helpers (esc, rateStr, dur, …) only
// once the page runs. Elements are kept between polls and updated in place,
// so the moving dots, zoom and scroll position survive every update.
const topo = (() => {
  const W = 208, H = 46, GAP_X = 40, ROW = 58, INDENT = 20, MAX_CLIENTS = 12;
  const NARROW = matchMedia('(max-width: 820px)'), CALM = matchMedia('(prefers-reduced-motion: reduce)');
  const state = { q: '', sel: null, open: new Set(), all: new Set(), layout: null, k: 1, x: 0, y: 0, moved: false };
  const els = { nodes: new Map(), edges: new Map() };
  let tree = null, stage = null, sizeWatch = null;
  const byId = (id) => document.getElementById(id);
  try {
    state.open = new Set(JSON.parse(localStorage.getItem('topo-open') || '[]'));
    state.layout = localStorage.getItem('topo-layout');
    state.motion = localStorage.getItem('topo-motion');
  } catch (e) { /* private mode */ }
  const store = (k, v) => { try { localStorage.setItem(k, v); } catch (e) { /* private mode */ } };
  const asList = () => (state.layout || (NARROW.matches ? 'list' : 'map')) === 'list';

  const svg = (d) => `<svg aria-hidden="true" width="16" height="16" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round">${d}</svg>`;
  const ICON = {
    internet: svg('<circle cx="12" cy="12" r="9"/><path d="M3 12h18M12 3c3 3 3 15 0 18M12 3c-3 3-3 15 0 18"/>'),
    link: svg('<path d="M4 12h16M14 6l6 6-6 6"/>'),
    lte: svg('<path d="M4 20v-3M9 20v-7M14 20V9M19 20V4"/>'),
    gateway: svg('<rect x="3" y="8" width="18" height="8" rx="2"/><path d="M7 12h.01M11 12h6"/>'),
    switch: svg('<rect x="2" y="7" width="20" height="10" rx="2"/><path d="M6 11v2M10 11v2M14 11v2M18 11v2"/>'),
    ap: svg('<path d="M5 12a10 10 0 0 1 14 0M8.5 15.5a5 5 0 0 1 7 0M12 19h.01M2 8.5a15 15 0 0 1 20 0"/>'),
    other: svg('<rect x="4" y="4" width="16" height="16" rx="2"/>'),
    wired: svg('<rect x="3" y="4" width="18" height="12" rx="2"/><path d="M8 20h8M12 16v4"/>'),
    wifi: svg('<rect x="7" y="2" width="10" height="20" rx="2"/><path d="M12 18h.01"/>'),
    more: svg('<path d="M5 12h.01M12 12h.01M19 12h.01"/>'),
  };
  const STATUS = { ok: 'Online', warn: 'Needs attention', down: 'Down', idle: 'Standby' };
  const TYPE = { internet: 'Internet', link: 'Internet connection', lte: 'Mobile backup', gateway: 'Gateway', switch: 'Switch', ap: 'Access point', other: 'Device', wired: 'Wired client', wifi: 'Wi-Fi client' };
  const plural = (n, s) => `${n} ${s}${n === 1 ? '' : 's'}`;
  const flow = (n) => `↓ ${rateStr(n.rx)} · ↑ ${rateStr(n.tx)}`;

  // ---------- data ----------
  // build turns a snapshot into nodes. rx is towards the client (download).
  function build(s) {
    const nodes = new Map();
    const add = (n) => { nodes.set(n.id, Object.assign({ kids: [], clients: [], parents: [], rx: 0, tx: 0, why: [] }, n)); return nodes.get(n.id); };
    const w = s.wan;
    const links = w.links.length ? w.links : [{ name: 'WAN', kind: 'ethernet', up: w.status === 'ok', active: true, isp: w.isp, ip: w.ip, latency: w.latency, availability: -1 }];
    const net = add({ id: 'internet', kind: 'internet', name: 'Internet' });

    const gwDev = s.devices.find((d) => d.type === 'gateway');
    const gw = add({ id: gwDev ? 'd:' + gwDev.id : 'gateway', kind: 'gateway', dev: gwDev, name: (gwDev && gwDev.name) || s.gateway.name || 'Gateway', status: gwDev && !gwDev.online ? 'down' : 'ok', rx: w.rxBps, tx: w.txBps });

    // Two lines can come from the same provider: then add the interface.
    const isp = (l) => l.isp || (l.kind === 'lte' && w.lte && w.lte.operator) || l.name;
    const linkName = (l) => links.some((o) => o !== l && isp(o) === isp(l)) && isp(l) !== l.name ? `${isp(l)} · ${l.name}` : isp(l);
    for (const l of links) {
      const n = add({ id: 'l:' + l.name, kind: l.kind === 'lte' ? 'lte' : 'link', link: l, name: linkName(l), parents: [net], status: !l.up ? 'down' : l.active ? 'ok' : 'idle' });
      if (l.active && l.up) { n.rx = w.rxBps; n.tx = w.txBps; }
      if (l.active && l.up && l.kind === 'lte') { n.status = 'warn'; n.why.push('The main line is down, so traffic runs over mobile data.'); }
      n.sub = !l.up ? 'Down' : l.active ? flow(n) : 'Standby' + (l.latency >= 0 ? ` · ${Math.round(l.latency)} ms` : '');
      net.kids.push(n); gw.parents.push(n);
    }
    const up = links.filter((l) => l.up).length;
    net.status = !up ? 'down' : up < links.length ? 'warn' : 'ok';
    net.sub = `${up} of ${plural(links.length, 'connection')} up`;
    net.rx = w.rxBps; net.tx = w.txBps;

    // The LTE modem is drawn as its internet connection, not as a device too.
    const hasLTE = links.some((l) => l.kind === 'lte');
    const devs = s.devices.filter((d) => d !== gwDev && !(d.type === 'lte' && hasLTE));
    for (const d of devs) {
      const n = add({ id: 'd:' + d.id, kind: ICON[d.type] ? d.type : 'other', dev: d, name: d.name, status: d.online ? 'ok' : 'down' });
      if (!d.online) continue;
      if (d.cpu >= 90) n.why.push(`CPU at ${Math.round(d.cpu)} %.`);
      if (d.mem >= 90) n.why.push(`Memory at ${Math.round(d.mem)} %.`);
      for (const r of d.radios || []) if (r.utilisation >= 70) n.why.push(`${r.band} channel ${r.channel} is ${Math.round(r.utilisation)} % busy.`);
      if (n.why.length) n.status = 'warn';
    }
    for (const d of devs) {
      const n = nodes.get('d:' + d.id);
      let p = nodes.get('d:' + d.uplinkId);
      // No uplink reported, or a loop: hang it on the gateway.
      for (let q = p, i = 0; q && q !== gw; q = q.dev && nodes.get('d:' + q.dev.uplinkId)) if (q === n || ++i > 50) { p = null; break; }
      n.guessed = !p;
      p = p || gw;
      n.parents = [p]; p.kids.push(n);
    }
    // Wired clients behind one port (virtual machines, say) can't be told apart
    // when the console gives no rate for them: that is unknown, not idle.
    const perPort = {}, portOf = (c) => c.deviceId + '#' + c.port;
    for (const c of s.clients) if (c.wired) perPort[portOf(c)] = (perPort[portOf(c)] || 0) + 1;
    for (const c of s.clients) {
      const p = nodes.get('d:' + c.deviceId) || gw;
      const n = add({ id: 'c:' + c.mac, kind: c.wired ? 'wired' : 'wifi', client: c, name: c.name || c.mac, parents: [p], status: 'ok', rx: c.rxBps, tx: c.txBps });
      if (!c.wired && c.signal && c.signal < -75) { n.status = 'warn'; n.why.push(`Weak Wi-Fi signal: ${c.signal} dBm.`); }
      n.unknown = c.wired && c.rxBps + c.txBps === 0 && perPort[portOf(c)] > 1;
      n.sub = (c.network ? c.network + ' · ' : '') + (c.rxBps + c.txBps >= 1000 ? `↓ ${rateStr(c.rxBps)}` : n.unknown ? 'not measured' : 'idle');
      p.clients.push(n);
    }

    // A device's traffic: the counters of the port it hangs on, else those of its
    // own uplink port (some switches measure nothing), else the sum of its clients.
    const total = (n) => {
      let rx = 0, tx = 0, count = n.clients.length;
      for (const c of n.clients) { rx += c.rx; tx += c.tx; }
      for (const k of n.kids) { const t = total(k); rx += t.rx; tx += t.tx; count += t.count; }
      n.count = count;
      if (n !== gw) {
        const pd = n.parents[0].dev;
        n.port = pd && (pd.ports || []).find((p) => (p.peers || []).some((x) => x.kind === 'device' && x.id === n.dev.id));
        if (n.port && n.port.rxBps + n.port.txBps > 0) { rx = n.port.txBps; tx = n.port.rxBps; } else {
          const own = (n.dev.ports || []).filter((p) => p.uplink && p.rxBps + p.txBps > 0);
          if (own.length) { rx = own.reduce((a, p) => a + p.rxBps, 0); tx = own.reduce((a, p) => a + p.txBps, 0); }
        }
        n.rx = n.status === 'down' ? 0 : rx; n.tx = n.status === 'down' ? 0 : tx;
      }
      n.sub = n.status === 'down' ? 'Offline' : `${plural(count, 'client')} · ↓ ${rateStr(n.rx)}`;
      return { rx: n.rx, tx: n.tx, count };
    };
    total(gw);
    const order = { switch: 0, other: 1, ap: 2 };
    const sort = (n) => {
      n.kids.sort((a, b) => (order[a.kind] ?? 1) - (order[b.kind] ?? 1) || a.name.localeCompare(b.name));
      n.clients.sort((a, b) => a.name.localeCompare(b.name));
      n.kids.forEach(sort);
    };
    sort(gw);
    return { net, gw, nodes, links: net.kids };
  }

  // ---------- which nodes show, and where ----------
  const hit = (n, q) => [n.name, n.client && n.client.ip, n.client && n.client.mac, n.client && n.client.network, n.dev && n.dev.ip, n.dev && n.dev.mac, n.dev && model(n.dev.model)].some((v) => (v || '').toLowerCase().includes(q));

  function shownKids(n) {
    const q = state.q.trim().toLowerCase();
    let cl = [];
    if (state.open.has(n.id)) {
      cl = n.clients;
      if (cl.length > MAX_CLIENTS + 1 && !state.all.has(n.id)) {
        cl = cl.slice(0, MAX_CLIENTS);
        const rest = n.clients.length - cl.length;
        cl.push({ id: 'm:' + n.id, kind: 'more', more: n.id, name: `${rest} more clients`, sub: 'Show all', status: 'idle', kids: [], clients: [], parents: [n], rx: 0, tx: 0 });
      }
    }
    // A search, or a selected client, shows itself even in a closed group.
    const extra = n.clients.filter((c) => !cl.includes(c) && ((q && hit(c, q)) || c.id === state.sel));
    return n.kids.concat(extra, cl);
  }

  function place() {
    const list = asList(), out = [];
    const put = (n, x, y, depth) => { n.x = x; n.y = y; n.depth = depth; out.push(n); };
    if (list) {
      let row = 0;
      const down = (n, depth) => { put(n, depth * INDENT, row++ * ROW, depth); shownKids(n).forEach((k) => down(k, depth + 1)); };
      put(tree.net, 0, row++ * ROW, 0);
      tree.links.forEach((l) => put(l, INDENT, row++ * ROW, 1));
      down(tree.gw, 2);
    } else {
      let row = 0;
      const right = (n, depth) => {
        const kids = shownKids(n);
        let y;
        if (!kids.length) y = row++ * ROW;
        else { kids.forEach((k) => right(k, depth + 1)); y = (kids[0].y + kids[kids.length - 1].y) / 2; }
        put(n, depth * (W + GAP_X), y, depth);
      };
      right(tree.gw, 2);
      const mid = tree.gw.y, first = mid - ((tree.links.length - 1) * ROW * 1.3) / 2;
      tree.links.forEach((l, i) => put(l, W + GAP_X, first + i * ROW * 1.3, 1));
      put(tree.net, 0, mid, 0);
      const min = Math.min(...out.map((n) => n.y));
      out.forEach((n) => { n.y -= min; });
    }
    return out;
  }

  // ---------- drawing ----------
  function curve(a, b) {
    if (asList()) {
      const x = a.x + 10, y = b.y + H / 2;
      return `M${x},${a.y + H} V${y - 8} Q${x},${y} ${Math.min(x + 8, b.x)},${y} H${b.x}`;
    }
    const x1 = a.x + W, y1 = a.y + H / 2, x2 = b.x, y2 = b.y + H / 2, c = (x2 - x1) * 0.55;
    return `M${x1},${y1} C${x1 + c},${y1} ${x2 - c},${y2} ${x2},${y2}`;
  }
  const level = (bps) => bps < 1e3 ? 0 : bps < 1e6 ? 1 : bps < 2e7 ? 2 : bps < 2e8 ? 3 : 4;
  // Only write what changed, so running animations aren't restarted.
  const attr = (el, k, v) => { if (el.getAttribute(k) !== v) el.setAttribute(k, v); };

  function draw() {
    const shown = place(), list = asList();
    const q = state.q.trim().toLowerCase();
    const path = new Set();
    const walk = (n) => { if (path.has(n.id)) return; path.add(n.id); n.parents.forEach((p) => { if (!(p.link && !p.link.active)) walk(p); }); };
    const sel = state.sel && tree.nodes.get(state.sel);
    if (sel) walk(sel);

    const layer = byId('topo-nodes'), g = byId('topo-edges'), seenN = new Set(), seenE = new Set();
    let w = 0, h = 0;
    for (const n of shown) {
      seenN.add(n.id);
      w = Math.max(w, n.x + W); h = Math.max(h, n.y + H);
      let el = els.nodes.get(n.id);
      if (!el) {
        el = document.createElement('div');
        el.innerHTML = '<button type="button" class="tn-main"><span class="tn-icon"></span><span class="tn-text"><b></b><small></small></span></button><button type="button" class="tn-toggle" hidden></button>';
        el.dataset.id = n.id;
        el.querySelector('.tn-icon').innerHTML = ICON[n.kind];
        els.nodes.set(n.id, el);
        layer.appendChild(el);
      }
      const dim = q && !hit(n, q) ? ' dim' : '';
      attr(el, 'class', `tn ${n.status} k-${n.kind}${n.id === state.sel ? ' sel' : ''}${dim}`);
      const at = `translate(${n.x}px, ${n.y.toFixed(1)}px)`;
      if (el.style.transform !== at) el.style.transform = at;
      const [main, tog] = el.children, name = main.querySelector('b'), sub = main.querySelector('small');
      if (name.textContent !== n.name) { name.textContent = n.name; main.title = n.name; }
      if (sub.textContent !== n.sub) sub.textContent = n.sub;
      attr(main, 'aria-pressed', String(n.id === state.sel));
      attr(main, 'aria-label', `${n.name}, ${STATUS[n.status]}, ${n.sub}`);
      const open = state.open.has(n.id);
      tog.hidden = !n.clients.length;
      if (!tog.hidden) {
        const hidden = open ? 0 : n.clients.filter((c) => c.status === 'warn').length;
        attr(tog, 'class', 'tn-toggle' + (hidden ? ' warn' : ''));
        tog.title = hidden ? `${plural(hidden, 'client')} with a weak signal` : '';
        tog.textContent = open ? '−' : '+';
        attr(tog, 'aria-expanded', String(open));
        attr(tog, 'aria-label', `${open ? 'Hide' : 'Show'} ${plural(n.clients.length, 'client')} on ${n.name}`);
      }
      for (const p of n.parents) {
        const id = p.id + '>' + n.id;
        seenE.add(id);
        let e = els.edges.get(id);
        if (!e) {
          e = document.createElementNS('http://www.w3.org/2000/svg', 'g');
          e.innerHTML = '<path class="line"/><path class="dots"/>';
          els.edges.set(id, e);
          g.appendChild(e);
        }
        // Into the gateway, a line carries what its internet connection does.
        const src = p.link ? p : n, st = src.status === 'warn' && !src.link ? 'ok' : src.status;
        const lv = st === 'down' || st === 'idle' ? 0 : level(src.rx + src.tx);
        attr(e, 'class', `te ${st} f${lv}${src.tx > src.rx ? ' up' : ''}${path.has(n.id) && path.has(p.id) ? ' path' : ''}${dim}${n.guessed ? ' guessed' : ''}`);
        const d = curve(p, n);
        for (const x of e.children) attr(x, 'd', d);
      }
    }
    for (const [id, el] of els.nodes) if (!seenN.has(id)) { el.remove(); els.nodes.delete(id); }
    for (const [id, el] of els.edges) if (!seenE.has(id)) { el.remove(); els.edges.delete(id); }

    state.w = w; state.h = h;
    const s = byId('topo-svg');
    attr(s, 'width', String(Math.ceil(w))); attr(s, 'height', String(Math.ceil(h)));
    byId('topo').classList.toggle('list', list);
    stage.style.height = list ? h + 32 + 'px' : '';
    document.querySelectorAll('[data-topo-layout]').forEach((b) => attr(b, 'aria-pressed', String((b.dataset.topoLayout === 'list') === list)));
    if (list || !state.moved) fit(); else view();
    panel(sel);
    const n = q ? shown.filter((x) => x.kind !== 'more' && hit(x, q)).length : 0;
    byId('topo-found').textContent = q ? (n ? `${n} match${n === 1 ? '' : 'es'}` : 'No matches') : '';
  }

  // Moving dots follow the system's reduced-motion setting (on Windows:
  // Animation effects) until someone presses the button.
  const moving = () => state.motion ? state.motion === 'on' : !CALM.matches;
  function motion() {
    const on = moving(), b = byId('topo-motion'), label = on ? 'Stop the moving dots' : 'Show traffic moving';
    byId('topo').classList.toggle('still', !on);
    b.innerHTML = svg(on ? '<path d="M8 5v14M16 5v14"/>' : '<path d="M7 4l13 8-13 8z"/>');
    b.setAttribute('aria-label', label); b.title = label;
  }
  CALM.addEventListener('change', () => { if (byId('topo')) motion(); });

  // ---------- zoom and pan ----------
  function view() { byId('topo-world').style.transform = `translate(${state.x}px, ${state.y}px) scale(${state.k})`; }
  function fit(whole) {
    const bw = stage.clientWidth, bh = stage.clientHeight;
    if (!bw) return;
    if (asList()) { state.k = Math.min(1.1, (bw - 24) / Math.max(state.w, 1)); state.x = 12; state.y = 16; stage.style.height = state.h * state.k + 32 + 'px'; } else {
      state.k = Math.max(whole ? 0.25 : NARROW.matches ? 0.62 : 0.55, Math.min(1.25, (bw - 48) / state.w, (bh - 48) / state.h));
      state.x = Math.max(16, (bw - state.w * state.k) / 2); 
      // Too tall to fit: start at the gateway, not at an empty corner.
      state.y = state.h * state.k > bh - 32 ? bh / 2 - (tree.gw.y + H / 2) * state.k : (bh - state.h * state.k) / 2;
    }
    view();
  }
  function zoom(f, cx = stage.clientWidth / 2, cy = stage.clientHeight / 2) {
    const k = Math.max(0.25, Math.min(2.5, state.k * f));
    state.x = cx - (cx - state.x) * (k / state.k); state.y = cy - (cy - state.y) * (k / state.k);
    state.k = k; state.moved = true;
    view();
  }
  function centre(n) {
    if (!n || n.x === undefined) return;
    if (asList()) { const el = els.nodes.get(n.id); if (el) el.scrollIntoView({ block: 'center' }); return; }
    state.k = Math.max(state.k, 0.9); state.moved = true;
    state.x = stage.clientWidth / 2 - (n.x + W / 2) * state.k; state.y = stage.clientHeight / 2 - (n.y + H / 2) * state.k;
    view();
  }

  function mount() {
    stage = byId('topo-stage');
    els.nodes.clear(); els.edges.clear();
    state.moved = false;
    motion();
    if (sizeWatch) sizeWatch.disconnect();
    let lastW = 0;
    sizeWatch = new ResizeObserver(() => {
      if (!stage.isConnected || !tree || stage.clientWidth === lastW) return;
      lastW = stage.clientWidth;
      if (asList() !== byId('topo').classList.contains('list')) draw(); else if (asList() || !state.moved) fit();
    });
    sizeWatch.observe(stage);

    const pts = new Map();
    let drag = null, dragged = false;
    const rel = (e) => { const r = stage.getBoundingClientRect(); return [e.clientX - r.left, e.clientY - r.top]; };
    const spread = () => { const [a, b] = [...pts.values()]; return [Math.hypot(a[0] - b[0], a[1] - b[1]), (a[0] + b[0]) / 2, (a[1] + b[1]) / 2]; };
    stage.addEventListener('pointerdown', (e) => {
      if (asList() || e.button || e.target.closest('.topo-zoom')) return;
      if (!pts.size) dragged = false;
      pts.set(e.pointerId, rel(e));
      drag = pts.size === 2 ? spread() : rel(e);
    });
    stage.addEventListener('pointermove', (e) => {
      if (!pts.has(e.pointerId)) return;
      const p = rel(e);
      if (pts.size === 1) {
        if (!dragged && Math.hypot(p[0] - drag[0], p[1] - drag[1]) < 5) return;
        if (!dragged) { dragged = true; stage.setPointerCapture(e.pointerId); stage.classList.add('dragging'); }
        state.x += p[0] - drag[0]; state.y += p[1] - drag[1]; state.moved = true;
        drag = p; pts.set(e.pointerId, p);
        view();
      } else if (pts.size === 2) {
        dragged = true;
        pts.set(e.pointerId, p);
        const s = spread();
        state.x += s[1] - drag[1]; state.y += s[2] - drag[2];
        zoom(s[0] / Math.max(1, drag[0]), s[1], s[2]);
        drag = s;
      }
    });
    const end = (e) => { pts.delete(e.pointerId); if (pts.size === 1) drag = [...pts.values()][0]; if (!pts.size) stage.classList.remove('dragging'); };
    ['pointerup', 'pointercancel', 'pointerleave'].forEach((t) => stage.addEventListener(t, end));
    // A drag that ends on a node must not also select it.
    stage.addEventListener('click', (e) => { if (dragged) { e.stopPropagation(); e.preventDefault(); dragged = false; } }, true);
    stage.addEventListener('wheel', (e) => {
      if (asList()) return;
      e.preventDefault();
      const [x, y] = rel(e);
      zoom(Math.exp(-Math.max(-60, Math.min(60, e.deltaY)) * 0.004), x, y);
    }, { passive: false });
  }

  // ---------- details ----------
  function panel(n) {
    const el = byId('topo-panel');
    byId('topo').classList.toggle('has-panel', !!n);
    el.hidden = !n;
    if (!n) { el.innerHTML = ''; return; }
    const rows = [], row = (k, v) => { if (v !== undefined && v !== null && v !== '') rows.push(`<div><dt>${k}</dt><dd>${v}</dd></div>`); };
    const text = (k, v) => row(k, v ? esc(v) : '');
    const c = n.client, d = n.dev, l = n.link;
    let href = '', label = '';
    if (n.unknown) row('Traffic', 'Not measured: shares a switch port'); else { row('Download', rateStr(n.rx)); row('Upload', rateStr(n.tx)); }
    if (c) {
      text('IP address', c.ip); text('MAC', c.mac); row('Network', c.network ? chip(c.network) : ''); text('Connected via', c.via);
      if (!c.wired) row('Signal', signal(c.signal));
      row('Online for', dur(c.uptime));
      href = '#/clients/' + encodeURIComponent(c.mac); label = 'Open client page';
    } else if (l) {
      text('Interface', l.name); text('IP address', l.ip);
      if (l.latency >= 0) row('Latency', Math.round(l.latency) + ' ms');
      if (l.availability >= 0) row('Availability', l.availability.toFixed(1) + ' %');
      if (l.kind === 'lte') { row('Signal', esc(lteSignal())); href = '#/lte'; label = 'Open LTE backup'; }
    } else if (n.kind === 'internet') {
      text('Public IP', snap.wan.ip); row('IPv6', snap.wan.ipv6 ? 'Yes' : 'No');
      if (snap.wan.latency >= 0) row('Latency', Math.round(snap.wan.latency) + ' ms');
      href = '#/overview'; label = 'Open overview';
    } else {
      if (n.count !== undefined) row('Clients', n.count === n.clients.length ? n.count : `${n.count} (${n.clients.length} directly)`);
      if (d) {
        text('Model', model(d.model)); text('IP address', d.ip);
        text('Uplink', n.kind === 'gateway' ? '' : n.guessed ? 'Not reported by the console' : d.uplink);
        if (n.port && n.port.speed) row('Link speed', n.port.speed >= 1000 ? n.port.speed / 1000 + ' GbE' : n.port.speed + ' Mbps');
        if (d.online) { row('CPU / memory', `${Math.round(d.cpu)} % / ${Math.round(d.mem)} %`); row('Uptime', dur(d.uptime)); }
        text('Firmware', d.version + (d.upgrade ? ' (update available)' : ''));
        href = '#/devices/' + encodeURIComponent(d.id); label = 'Open device page';
      }
    }
    const busiest = [...n.clients].filter((x) => x.rx + x.tx >= 1000).sort((a, b) => b.rx + b.tx - a.rx - a.tx).slice(0, 5);
    const html = `<div class="tp-head"><div><h2>${esc(n.name)}</h2><div class="label">${TYPE[n.kind]}</div></div><button type="button" class="icon-btn" data-topo-close aria-label="Close details">${svg('<path d="M6 6l12 12M18 6L6 18"/>')}</button></div>
      <p class="tp-status ${n.status}"><span class="dot"></span>${STATUS[n.status]}</p>
      ${n.why.map((t) => `<p class="note">${esc(t)}</p>`).join('')}
      <dl>${rows.join('')}</dl>
      ${busiest.length ? `<h3>Busiest right now</h3><ul>${busiest.map((x) => `<li><button type="button" data-topo-go="${esc(x.id)}">${esc(x.name)}</button><span class="mono">↓ ${rateStr(x.rx)}</span></li>`).join('')}</ul>` : ''}
      ${href ? `<a class="btn" href="${esc(href)}">${label}</a>` : ''}`;
    const focus = [...el.querySelectorAll('a,button')].indexOf(document.activeElement), top = el.scrollTop;
    el.innerHTML = html;
    el.scrollTop = top;
    if (focus >= 0) { const f = el.querySelectorAll('a,button')[focus]; if (f) f.focus({ preventScroll: true }); }
  }

  // ---------- events ----------
  const root = byId('view');
  root.addEventListener('input', (e) => {
    if (e.target.id !== 'topo-q') return;
    state.q = e.target.value; state.moved = false;
    draw();
  });
  root.addEventListener('keydown', (e) => {
    if (e.target.id !== 'topo-q' || e.key !== 'Enter' || !state.q.trim()) return;
    const n = [...tree.nodes.values()].find((x) => hit(x, state.q.trim().toLowerCase()));
    if (n) { state.sel = n.id; draw(); centre(n); }
  });
  document.addEventListener('keydown', (e) => { if (e.key === 'Escape' && state.sel && byId('topo') && !document.fullscreenElement) { state.sel = null; draw(); } });
  root.addEventListener('click', (e) => {
    if (!byId('topo') || !tree) return;
    const t = (s) => e.target.closest(s);
    const node = t('.tn');
    if (node) {
      const id = node.dataset.id;
      if (id.startsWith('m:')) state.all.add(id.slice(2));
      else if (t('.tn-toggle')) {
        // Opening a device moves the rest around it, not the device itself.
        const at = state.y + tree.nodes.get(id).y * state.k;
        toggle(id); draw();
        if (!asList() && state.h * state.k > stage.clientHeight - 32) { state.y = at - tree.nodes.get(id).y * state.k; state.moved = true; view(); }
        return;
      }
      else state.sel = state.sel === id ? null : id;
      draw();
      // On a phone the details cover the bottom half: keep the node above them.
      if (state.sel === id && NARROW.matches && asList()) node.scrollIntoView({ block: 'start' });
      return;
    }
    if (t('[data-topo-close]')) { state.sel = null; return draw(); }
    const go = t('[data-topo-go]');
    if (go) { state.sel = go.dataset.topoGo; draw(); return centre(tree.nodes.get(state.sel)); }
    const z = t('[data-topo-zoom]');
    if (z) { if (z.dataset.topoZoom === 'fit') { state.moved = false; fit(true); } else zoom(z.dataset.topoZoom === 'in' ? 1.3 : 1 / 1.3); return; }
    const lay = t('[data-topo-layout]');
    if (lay) { state.layout = lay.dataset.topoLayout; store('topo-layout', state.layout); state.moved = false; return draw(); }
    if (t('#topo-all')) {
      const ids = [...tree.nodes.values()].filter((n) => n.clients.length).map((n) => n.id), any = ids.some((id) => state.open.has(id));
      state.open = new Set(any ? [] : ids);
      store('topo-open', JSON.stringify([...state.open])); state.moved = false;
      draw(); label(); return;
    }
    if (t('#topo-motion')) { state.motion = moving() ? 'off' : 'on'; store('topo-motion', state.motion); return motion(); }
    if (t('#topo-full')) {
      if (document.fullscreenElement) document.exitFullscreen(); else if (byId('topo').requestFullscreen) byId('topo').requestFullscreen().catch(() => {});
      state.moved = false;
    }
  });
  function toggle(id) {
    if (state.open.has(id)) { state.open.delete(id); state.all.delete(id); } else state.open.add(id);
    store('topo-open', JSON.stringify([...state.open]));
    label();
  }
  function label() { byId('topo-all').textContent = [...tree.nodes.values()].some((n) => n.clients.length && state.open.has(n.id)) ? 'Hide clients' : 'Show clients'; }

  return {
    html() {
      return `<div id="topo-problems"></div>
      <div class="head"><div><h1>Topology</h1><p class="sub" id="topo-sub"></p></div>
        <div style="display:flex;gap:8px;flex-wrap:wrap;align-items:center"><span class="tiny" id="topo-found" role="status"></span><label for="topo-q" class="sr">Search the map</label><input id="topo-q" class="input" placeholder="Search device, client, IP" value="${esc(state.q)}" autocomplete="off">
          <button type="button" class="btn" id="topo-all">Show clients</button>
          <div class="seg" role="group" aria-label="Layout"><button type="button" data-topo-layout="map">Map</button><button type="button" data-topo-layout="list">List</button></div></div></div>
      <section class="card topo" id="topo" aria-label="Network map">
        <div class="topo-stage" id="topo-stage">
          <div id="topo-world"><svg id="topo-svg" aria-hidden="true"><g id="topo-edges"></g></svg><div id="topo-nodes"></div></div>
          <div class="topo-zoom"><button type="button" class="icon-btn" id="topo-motion"></button><button type="button" class="icon-btn" data-topo-zoom="in" aria-label="Zoom in">+</button><button type="button" class="icon-btn" data-topo-zoom="out" aria-label="Zoom out">−</button><button type="button" class="icon-btn" data-topo-zoom="fit" aria-label="Fit the map" title="Fit">${svg('<path d="M4 9V4h5M20 9V4h-5M4 15v5h5M20 15v5h-5"/>')}</button><button type="button" class="icon-btn" id="topo-full" aria-label="Full screen" title="Full screen">${svg('<rect x="3" y="4" width="18" height="13" rx="2"/><path d="M8 21h8"/>')}</button></div>
        </div>
        <aside class="topo-panel" id="topo-panel" aria-label="Details" hidden></aside>
      </section>
      <div class="legend topo-legend"><span><i class="dot dot-green"></i>Online</span><span><i class="dot dot-amber"></i>Needs attention</span><span><i class="dot dot-red"></i>Down</span><span><i class="dot dot-grey"></i>Standby</span><span>Dots move with the traffic: faster when busier, reversed when mostly upload.</span></div>`;
    },
    // Called after every poll and when the screen opens.
    update() {
      if (!stage || !stage.isConnected) mount();
      tree = build(snap);
      if (state.sel && !tree.nodes.has(state.sel)) state.sel = null;
      byId('topo-problems').innerHTML = ok('devices') ? problems() : problems() + unavailable('devices');
      const down = [...tree.nodes.values()].filter((n) => n.status === 'down').length, warn = [...tree.nodes.values()].filter((n) => n.status === 'warn' && n.kind !== 'internet').length;
      byId('topo-sub').textContent = `${plural(snap.devices.length, 'device')} · ${plural(snap.clients.length, 'client')} · ${down ? down + ' down' : 'nothing down'}${warn ? ` · ${warn} need${warn === 1 ? 's' : ''} attention` : ''}`;
      label();
      draw();
    },
  };
})();
