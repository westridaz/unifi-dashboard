'use strict';

// ---------- state ----------
let snap = null;
const ui = { lteDays: 7, view: 'overview', q: '', net: '', sort: 'bytes', dir: -1, alerts: 15 };

// ---------- helpers ----------
const $ = (s) => document.querySelector(s);
const esc = (v) => String(v ?? '').replace(/[&<>"']/g, (c) => ({ '&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;', "'": '&#39;' }[c]));

function rate(bps) {
  if (!(bps >= 0)) return ['–', ''];
  if (bps >= 1e9) return [(bps / 1e9).toFixed(2), 'Gbps'];
  if (bps >= 1e6) return [(bps / 1e6).toFixed(bps >= 1e8 ? 0 : 1), 'Mbps'];
  if (bps >= 1e3) return [(bps / 1e3).toFixed(0), 'kbps'];
  return [bps.toFixed(0), 'bps'];
}
const rateStr = (b) => rate(b).join(' ');
function bytes(b) {
  if (!(b > 0)) return '0 B';
  const u = ['B', 'KB', 'MB', 'GB', 'TB'];
  const i = Math.min(Math.floor(Math.log(b) / Math.log(1000)), u.length - 1);
  return (b / 1000 ** i).toFixed(i >= 3 ? 1 : 0) + ' ' + u[i];
}
function dur(s) {
  if (!(s > 0)) return '–';
  const d = Math.floor(s / 86400), h = Math.floor((s % 86400) / 3600), m = Math.floor((s % 3600) / 60);
  if (d) return h ? `${d} d ${h} h` : `${d} d`;
  if (h) return m ? `${h} h ${m} min` : `${h} h`;
  return `${m} min`;
}
const hhmm = (ms) => new Date(ms).toLocaleTimeString([], { hour: '2-digit', minute: '2-digit' });
function when(ms) {
  const d = new Date(ms), now = new Date();
  return d.toDateString() === now.toDateString() ? hhmm(ms) : d.toLocaleDateString([], { day: 'numeric', month: 'short' }) + ' ' + hhmm(ms);
}
const pct = (v) => Math.max(0, Math.min(100, v || 0));
const ok = (k) => !snap.sources || !snap.sources[k] || snap.sources[k] === 'ok';
const unavailable = (k) => `<div class="unavailable">Not available: ${esc(snap.sources[k])}</div>`;

const palette = [
  ['var(--green-soft)', 'var(--green-dark)'], ['var(--blue-soft)', 'var(--blue)'], ['var(--amber-soft)', 'var(--amber)'],
  ['var(--purple-soft)', 'var(--purple)'], ['var(--neutral-light)', 'var(--text-muted)'], ['var(--red-soft)', 'var(--red)'],
];
const netColor = {};
function chip(name) {
  if (!name) return '<span class="muted">–</span>';
  if (!(name in netColor)) {
    const i = (snap.networks || []).findIndex((n) => n.name === name);
    netColor[name] = palette[(i >= 0 ? i : Object.keys(netColor).length) % palette.length];
  }
  const [bg, fg] = netColor[name];
  return `<span class="chip" style="background:${bg};color:${fg}">${esc(name)}</span>`;
}
function signal(dbm) {
  if (!dbm) return '<span class="muted">Wired</span>';
  const c = dbm >= -60 ? 'var(--green)' : dbm >= -72 ? 'var(--amber)' : 'var(--red)';
  return `<span style="color:${c}">${dbm} dBm</span>`;
}

const models = { ULTEPEU: 'U-LTE Pro', ULTEPUS: 'U-LTE Pro', ULTE: 'U-LTE', UDMPROSE: 'UDM SE', UDMPRO: 'UDM Pro', UDM: 'UDM', UDR: 'UDR', UDMPROMAX: 'UDM Pro Max', UCGMAX: 'UCG Max', UCGULTRA: 'UCG Ultra', UXG: 'UXG' };
const model = (m) => models[m] || m || '';

// ---------- charts ----------
// A throughput chart: download/upload over a time range. The x axis always
// spans the whole range, so gaps (dashboard off, console unreachable) show.
// Charts are kept by element id so hover works on each of them.
const RANGES = [['1h', '1 h'], ['24h', '24 h'], ['7d', '7 d'], ['30d', '30 d']];
const REFRESH = { '1h': 15e3, '24h': 60e3, '7d': 300e3, '30d': 300e3 };
let hist = null, histLoading = false, histTimer = null;
const charts = {}; // element id → {data, opts}
try { ui.range = localStorage.getItem('range') || '24h'; } catch (e) { ui.range = '24h'; }
if (!REFRESH[ui.range]) ui.range = '24h';

async function loadHistory() {
  if (histLoading) return;
  histLoading = true;
  try {
    const r = await fetch('api/history?range=' + ui.range);
    if (r.ok) hist = await r.json();
  } catch (e) { /* keep the last data */ }
  histLoading = false;
  clearTimeout(histTimer);
  histTimer = setTimeout(loadHistory, REFRESH[ui.range]);
  if (snap && ui.view === 'overview') drawChart();
}

function setRange(r) {
  if (!REFRESH[r] || r === ui.range) return;
  ui.range = r;
  try { localStorage.setItem('range', r); } catch (e) { /* private mode */ }
  hist = null;
  ui.hover = null;
  document.querySelectorAll('[data-range]').forEach((b) => b.setAttribute('aria-pressed', String(b.dataset.range === r)));
  drawChart();
  loadHistory();
}

const legend = (lte) => `<div class="legend"><span><i class="sw" style="background:var(--dl)"></i>Download</span><span><i class="sw" style="background:var(--ul)"></i>Upload</span>${lte ? '<span><i class="sw" style="background:var(--red-light);box-shadow:inset 0 0 0 1px var(--red)"></i>On LTE backup</span>' : ''}</div>`;

function chartCard() {
  return `<section class="card">
    <div class="card-head"><div style="display:flex;align-items:center;gap:14px;flex-wrap:wrap"><h2>WAN throughput</h2>
      <div role="group" aria-label="Time range" class="seg small">${RANGES.map(([k, l]) => `<button type="button" data-range="${k}" aria-pressed="${ui.range === k}">${l}</button>`).join('')}</div></div>
      ${legend(true)}</div>
    <div id="chart"></div>
  </section>`;
}

function drawChart() {
  if (!hist || hist.range !== ui.range) {
    const el = document.getElementById('chart');
    if (el) el.innerHTML = '<div class="unavailable">Loading…</div>';
    return;
  }
  drawSeries('chart', hist, { lte: true, label: 'WAN throughput over ' + ui.range });
}

// drawSeries draws {from, to, step, points: [{t, rx, tx, rxMax?, txMax?, lte?}]} into #id.
function drawSeries(id, data, opts = {}) {
  const el = document.getElementById(id);
  if (!el) return;
  const pts = (data && data.points) || [];
  if (pts.length < 2) {
    el.innerHTML = `<div class="unavailable">${opts.empty || 'Collecting data. The chart fills in as the dashboard runs.'}</div>`;
    return;
  }
  charts[id] = { data, opts };
  const W = 900, H = opts.height || 220, pad = 8;
  const t0 = data.from, t1 = data.to, span = Math.max(1, t1 - t0), step = data.step || 60;
  const top = Math.max(1, ...pts.map((p) => Math.max(p.rx, p.tx))) * 1.12;
  const x = (t) => ((t - t0) / span) * W;
  const y = (v) => H - pad - (v / top) * (H - pad * 2);
  const gap = (a, b) => b - a > step * 2.5;
  const path = (k) => {
    let d = '', prev = null;
    for (const p of pts) {
      d += `${prev === null || gap(prev, p.t) ? 'M' : 'L'}${x(p.t + step / 2).toFixed(1)},${y(p[k]).toFixed(1)} `;
      prev = p.t;
    }
    return d;
  };
  const area = () => {
    let d = '', run = [], prev = null;
    const close = () => {
      if (run.length > 1) d += `M${x(run[0].t + step / 2).toFixed(1)},${H} ` + run.map((p) => `L${x(p.t + step / 2).toFixed(1)},${y(p.rx).toFixed(1)}`).join(' ') + ` L${x(run[run.length - 1].t + step / 2).toFixed(1)},${H}Z `;
      run = [];
    };
    for (const p of pts) { if (prev !== null && gap(prev, p.t)) close(); run.push(p); prev = p.t; }
    close();
    return d;
  };
  let bands = '';
  if (opts.lte) {
    let start = null, last = null;
    for (const p of pts.concat([{ t: Infinity }])) {
      if (p.lte && start === null) start = p.t;
      if ((!p.lte || p.t - last > step * 2.5) && start !== null) {
        bands += `<rect x="${x(start).toFixed(1)}" y="0" width="${Math.max(2, x(last + step) - x(start)).toFixed(1)}" height="${H}" style="fill:var(--red);fill-opacity:.14"/>`;
        start = p.lte ? p.t : null;
      }
      last = p.t;
    }
  }
  const grid = [0.25, 0.5, 0.75].map((f) => `<line x1="0" x2="${W}" y1="${(H * f).toFixed(0)}" y2="${(H * f).toFixed(0)}"/>`).join('');
  const long = span > 2 * 86400;
  const fmt = (s) => long ? new Date(s * 1000).toLocaleDateString([], { weekday: 'short', day: 'numeric', month: 'short' }) : hhmm(s * 1000);
  const ticks = [];
  for (let i = 0; i <= 6; i++) ticks.push(`<span>${i === 6 ? 'now' : fmt(t0 + (span * i) / 6)}</span>`);
  const peakRx = Math.max(...pts.map((p) => p.rxMax || p.rx)), peakTx = Math.max(...pts.map((p) => p.txMax || p.tx));
  el.innerHTML = `<div class="chart-box" data-chart="${id}" style="position:relative">
      <svg role="img" aria-label="${esc(opts.label || 'Traffic')}: peak ${esc(rateStr(peakRx))} down, ${esc(rateStr(peakTx))} up" viewBox="0 0 ${W} ${H}" preserveAspectRatio="none" style="width:100%;height:${H}px;display:block">
        ${bands}
        <g style="stroke:var(--border)" stroke-width="1">${grid}<line x1="0" x2="${W}" y1="${H - 1}" y2="${H - 1}"/></g>
        <path d="${area()}" style="fill:var(--dl);fill-opacity:.12"/>
        <path d="${path('rx')}" fill="none" style="stroke:var(--dl)" stroke-width="2" vector-effect="non-scaling-stroke"/>
        <path d="${path('tx')}" fill="none" style="stroke:var(--ul)" stroke-width="2" vector-effect="non-scaling-stroke"/>
        <line class="hover-line" x1="0" x2="0" y1="0" y2="${H}" style="stroke:var(--text-muted)" stroke-width="1" vector-effect="non-scaling-stroke" visibility="hidden"/>
      </svg>
      <div class="tiny mono" style="position:absolute;top:2px;left:4px">${esc(rateStr(top / 1.12))}</div>
      <div class="tip" hidden></div>
    </div>
    <div class="mono tiny" style="display:flex;justify-content:space-between;margin-top:6px">${ticks.join('')}</div>
    <div class="note">Peak: ${esc(rateStr(peakRx))} down · ${esc(rateStr(peakTx))} up${step > 60 ? ' · each point is ' + Math.round(step / 60) + ' min' : ''}</div>`;
  if (ui.hover && ui.hover.id === id) showHover(id, ui.hover.frac);
}

// Hover: the nearest bucket to the pointer, with its time and values.
function showHover(id, frac) {
  const c = charts[id], box = document.querySelector(`.chart-box[data-chart="${id}"]`);
  if (!c || !box) return;
  const { data } = c, step = data.step || 60;
  const t = data.from + frac * (data.to - data.from);
  let best = null;
  for (const p of data.points) if (!best || Math.abs(p.t - t) < Math.abs(best.t - t)) best = p;
  if (!best || Math.abs(best.t - t) > step * 3) return hideHover(false);
  const W = 900, xv = ((best.t + step / 2 - data.from) / (data.to - data.from)) * W;
  const line = box.querySelector('.hover-line'), tip = box.querySelector('.tip');
  line.setAttribute('x1', xv); line.setAttribute('x2', xv); line.setAttribute('visibility', 'visible');
  const start = new Date(best.t * 1000).toLocaleString([], { weekday: 'short', hour: '2-digit', minute: '2-digit' });
  const peak = (v, m) => step > 60 && m > v * 1.2 ? ` <span class="tiny">peak ${esc(rateStr(m))}</span>` : '';
  tip.innerHTML = `<div class="tiny">${esc(start)}${step > 60 ? '–' + hhmm((best.t + step) * 1000) : ''}${best.lte ? ' · <span style="color:var(--red)">on LTE</span>' : ''}</div>
    <div><span style="color:var(--dl)">↓</span> <span class="mono">${esc(rateStr(best.rx))}</span>${peak(best.rx, best.rxMax)}</div>
    <div><span style="color:var(--ul)">↑</span> <span class="mono">${esc(rateStr(best.tx))}</span>${peak(best.tx, best.txMax)}</div>
    ${best.signal ? `<div class="tiny">Signal ${best.signal} dBm</div>` : ''}`;
  tip.hidden = false;
  const bw = box.clientWidth, px = (xv / W) * bw;
  tip.style.left = (px + 12 + tip.offsetWidth > bw ? Math.max(0, px - tip.offsetWidth - 12) : px + 12) + 'px';
}
function hideHover(clear = true) {
  if (clear) ui.hover = null;
  document.querySelectorAll('.chart-box .hover-line').forEach((l) => l.setAttribute('visibility', 'hidden'));
  document.querySelectorAll('.chart-box .tip').forEach((t) => { t.hidden = true; });
}

// A small line chart for signal values, e.g. RSRP over a week.
function lineChart(points, series, from, to, opts = {}) {
  const W = 900, H = opts.height || 160, pad = 10;
  const vals = points.flatMap((p) => series.filter((s) => s.has(p)).map((s) => p[s.key]));
  if (!series.some((s) => points.filter(s.has).length >= 2)) return `<div class="unavailable">${opts.empty || 'Not enough readings yet.'}</div>`;
  let lo = Math.min(...vals), hi = Math.max(...vals);
  if (hi - lo < 6) { lo -= 3; hi += 3; }
  const x = (t) => ((t - from) / Math.max(1, to - from)) * W;
  const y = (v) => pad + (1 - (v - lo) / (hi - lo)) * (H - pad * 2);
  const gapS = opts.gap || 900;
  const paths = series.map((s) => {
    let d = '', prev = null;
    for (const p of points) {
      if (!s.has(p)) { prev = null; continue; }
      d += `${prev === null || p.t - prev > gapS ? 'M' : 'L'}${x(p.t).toFixed(1)},${y(p[s.key]).toFixed(1)} `;
      prev = p.t;
    }
    return `<path d="${d}" fill="none" style="stroke:${s.color}" stroke-width="2" vector-effect="non-scaling-stroke"/>`;
  }).join('');
  const long = to - from > 2 * 86400;
  const fmt = (s) => long ? new Date(s * 1000).toLocaleDateString([], { weekday: 'short', day: 'numeric' }) : hhmm(s * 1000);
  const ticks = [0, 1, 2, 3, 4].map((i) => `<span>${i === 4 ? 'now' : fmt(from + ((to - from) * i) / 4)}</span>`).join('');
  return `<div style="position:relative"><svg role="img" aria-label="${esc(opts.label || 'Signal')}" viewBox="0 0 ${W} ${H}" preserveAspectRatio="none" style="width:100%;height:${H}px;display:block">
      <g style="stroke:var(--border)" stroke-width="1"><line x1="0" x2="${W}" y1="${pad}" y2="${pad}"/><line x1="0" x2="${W}" y1="${H / 2}" y2="${H / 2}"/><line x1="0" x2="${W}" y1="${H - pad}" y2="${H - pad}"/></g>${paths}</svg>
    <div class="tiny mono" style="position:absolute;top:0;left:4px">${Math.round(hi)} ${opts.unit || ''}</div>
    <div class="tiny mono" style="position:absolute;bottom:0;left:4px">${Math.round(lo)} ${opts.unit || ''}</div></div>
    <div class="mono tiny" style="display:flex;justify-content:space-between;margin-top:6px">${ticks}</div>`;
}

// ---------- views ----------
const views = {
  overview() {
    const w = snap.wan, g = snap.gateway, c = snap.counts;
    const [dn, du] = w.hasRates ? rate(w.rxBps) : ['–', ''], [un, uu] = w.hasRates ? rate(w.txBps) : ['–', ''];
    const wanOk = w.status === 'ok';
    const hasBytes = snap.clients.some((c) => c.bytes > 0);
    const top = [...snap.clients].sort((a, b) => hasBytes ? b.bytes - a.bytes : b.uptime - a.uptime).slice(0, 5);
    const tile = (label, inner, note) => `<div class="card tile"><div class="label">${label}</div>${inner}<div class="note">${note}</div></div>`;
    const meter = (label, v, unit, color) => `<div class="card tile"><div class="label">${label}</div><div class="big" style="font-size:22px">${v < 0 ? '–' : Math.round(v) + ' ' + unit}</div><div class="bar"><div style="width:${pct(v)}%;background:${color}"></div></div></div>`;

    return `
    <div class="head"><div><h1>Overview</h1><p class="sub">${esc(g.name || 'Gateway')}${g.model ? ' · ' + esc(model(g.model)) : ''}${g.version ? ' · UniFi OS ' + esc(g.version) : ''}</p></div></div>
    <section aria-label="Key figures" class="grid g-tiles">
      ${w.links.length > 1 ? linksTile(w) : tile(esc(w.isp || 'Internet'), `<div style="display:flex;align-items:center;gap:8px;margin-top:8px"><span class="dot ${wanOk ? 'dot-green' : w.status === 'down' ? 'dot-red' : 'dot-grey'}" style="width:10px;height:10px"></span><span style="font-size:22px;font-weight:700">${wanOk ? 'Online' : w.status === 'down' ? 'Down' : 'Unknown'}</span></div>`,
        `${w.ipv6 ? 'IPv4 + IPv6' : 'IPv4'}${w.uptime ? ' · up ' + dur(w.uptime) : ''}`)}
      ${tile('Download now', `<div class="big" style="color:var(--dl)">${dn} <small>${du}</small></div>`, w.hasRates ? `Peak today ${rateStr(w.peakRx)}` : 'Not reported by the console')}
      ${tile('Upload now', `<div class="big" style="color:var(--ul)">${un} <small>${uu}</small></div>`, w.hasRates ? `Peak today ${rateStr(w.peakTx)}` : 'Not reported by the console')}
      ${tile('Latency', `<div class="big">${w.latency >= 0 ? Math.round(w.latency) : '–'} <small>ms</small></div>`, w.drops ? `${w.drops} drops` : 'To the internet')}
      ${tile('Clients online', `<div class="big">${c.clients}</div>`, `${c.wifi} Wi-Fi · ${c.wired} wired`)}
    </section>
    ${w.lte ? lteCard(w.lte) : ''}
    ${chartCard()}
    <section class="grid g-two">
      <div class="card">
        <div class="card-head"><h2>${hasBytes ? 'Top clients' : 'Clients'}</h2><a href="#/clients">All clients</a></div>
        ${ok('clients') ? `<div class="scroll"><table class="t"><thead><tr><th scope="col">Client</th><th scope="col">${hasBytes ? 'Network' : 'Connected via'}</th><th scope="col" class="r">${hasBytes ? 'Traffic' : 'Uptime'}</th></tr></thead><tbody>
          ${top.map((cl) => `<tr><td><a href="#/clients/${encodeURIComponent(cl.mac)}" style="color:var(--text);font-weight:500">${esc(cl.name)}</a></td><td>${hasBytes ? chip(cl.network) : esc(cl.via || (cl.wired ? 'Wired' : 'Wi-Fi'))}</td><td class="r mono">${hasBytes ? bytes(cl.bytes) : dur(cl.uptime)}</td></tr>`).join('') || '<tr><td colspan="3" class="muted">No clients</td></tr>'}
        </tbody></table></div>` : unavailable('clients')}
      </div>
      <div class="card">
        <div class="card-head"><h2>Recent events</h2><a href="#/security">Security</a></div>
        ${ok('events') ? eventsList(snap.events.slice(0, 6)) : unavailable('events')}
      </div>
    </section>
    <section aria-label="Gateway health" class="grid g-tiles">
      ${meter('Gateway CPU', g.cpu, '%', 'var(--accent)')}
      ${meter('Gateway memory', g.mem, '%', 'var(--accent)')}
      ${g.temp >= 0 ? `<div class="card tile"><div class="label">Temperature</div><div class="big" style="font-size:22px">${Math.round(g.temp)} °C</div><div class="bar"><div style="width:${pct(g.temp)}%;background:${g.temp > 75 ? 'var(--red)' : 'var(--amber)'}"></div></div></div>` : ''}
      <div class="card tile"><div class="label">Devices</div><div class="big" style="font-size:22px">${c.devicesOnline} / ${c.devices} online</div><div class="note">${c.updates ? c.updates + ' update' + (c.updates > 1 ? 's' : '') + ' available' : 'All up to date'}</div></div>
    </section>`;
  },

  clients() {
    if (!ok('clients')) return `<div class="head"><h1>Clients</h1></div>${unavailable('clients')}`;
    const q = ui.q.toLowerCase();
    let list = snap.clients.filter((c) => (!ui.net || c.network === ui.net) &&
      (!q || [c.name, c.ip, c.mac, c.via, c.network].some((v) => (v || '').toLowerCase().includes(q))));
    const key = { name: (c) => c.name.toLowerCase(), ip: (c) => c.ip.split('.').map((n) => n.padStart(3, '0')).join('.'), network: (c) => c.network, signal: (c) => c.signal || -999, now: (c) => c.rxBps + c.txBps, bytes: (c) => c.bytes, uptime: (c) => c.uptime }[ui.sort];
    list.sort((a, b) => (key(a) > key(b) ? 1 : key(a) < key(b) ? -1 : 0) * ui.dir);
    const th = (k, label, cls = '') => `<th scope="col" class="${cls}" aria-sort="${ui.sort === k ? (ui.dir > 0 ? 'ascending' : 'descending') : 'none'}"><button data-sort="${k}">${label}${ui.sort === k ? (ui.dir > 0 ? ' ↑' : ' ↓') : ''}</button></th>`;
    const nets = snap.networks || [];
    const filter = (name, label, n) => `<button class="filter" data-net="${esc(name)}" aria-pressed="${ui.net === name}"><div class="label">${esc(label)}</div><div class="mono" style="font-size:22px;margin-top:4px">${n}</div></button>`;

    return `
    <div class="head">
      <div><h1>Clients</h1><p class="sub">${snap.counts.clients} online${snap.counts.known > snap.counts.clients ? ' · ' + snap.counts.known + ' known' : ''}</p></div>
      <div style="display:flex;gap:8px;flex-wrap:wrap"><label for="q" class="sr">Search clients</label><input id="q" class="input" placeholder="Search name, IP, MAC or AP" value="${esc(ui.q)}" autocomplete="off"><button class="btn" id="csv">Export CSV</button></div>
    </div>
    ${nets.length ? `<section aria-label="Filter by network" class="grid" style="grid-template-columns:repeat(auto-fit,minmax(160px,1fr));gap:12px">
      ${filter('', 'All networks', snap.counts.clients)}
      ${nets.map((n) => filter(n.name, n.name + (n.vlan ? ' · VLAN ' + n.vlan : ''), n.clients)).join('')}
    </section>` : ''}
    <section class="card" style="padding:8px 8px 4px">
      <div class="scroll"><table class="t" style="min-width:900px">
        <thead><tr>${th('name', 'Name')}${th('ip', 'IP address')}${th('network', 'Network')}<th scope="col">Connected via</th>${th('signal', 'Signal')}${th('now', '↓ / ↑ now', 'r')}${th('uptime', 'Uptime', 'r')}</tr></thead>
        <tbody>${list.map((c) => `<tr>
          <td><a href="#/clients/${encodeURIComponent(c.mac)}" style="font-weight:600;color:var(--text)">${esc(c.name)}</a><div class="sub2">${esc(c.mac)}</div></td>
          <td class="mono">${esc(c.ip || '–')}</td><td>${chip(c.network)}</td><td>${esc(c.via || '–')}</td><td>${signal(c.signal)}</td>
          <td class="r mono" style="white-space:nowrap">${rateStr(c.rxBps)} / ${rateStr(c.txBps)}</td><td class="r mono">${dur(c.uptime)}</td></tr>`).join('') || '<tr><td colspan="7" class="muted">No clients match.</td></tr>'}
        </tbody></table></div>
      <div style="display:flex;justify-content:space-between;padding:12px;font-size:12px;color:var(--muted);flex-wrap:wrap;gap:8px"><span>Showing ${list.length} of ${snap.clients.length}</span><span>Signal: <span style="color:var(--green)">good</span> · <span style="color:var(--amber)">fair</span> · <span style="color:var(--red)">weak</span></span></div>
    </section>`;
  },

  devices() {
    if (!ok('devices')) return `<div class="head"><h1>Devices</h1></div>${unavailable('devices')}`;
    const c = snap.counts;
    const card = (d) => `<a class="card dev dev-link" href="#/devices/${encodeURIComponent(d.id)}" aria-label="${esc(d.name)}: details">
      <div class="dev-head"><div><div style="display:flex;align-items:center;gap:8px"><span class="dot ${d.online ? (d.upgrade ? 'dot-amber' : 'dot-green') : 'dot-red'}"></span><h3>${esc(d.name)}</h3></div><div class="label" style="margin-top:4px">${esc(model(d.model))}${d.type !== 'other' ? ' · ' + ({ gateway: 'Gateway', switch: 'Switch', ap: 'Access point', lte: 'Mobile backup' })[d.type] : ''}</div></div>
        ${!d.online ? '<span class="chip" style="background:var(--red-soft);color:var(--red)">Offline</span>' : d.upgrade ? `<span class="chip" style="background:var(--amber-soft);color:var(--amber)">Update${d.upgrade !== 'available' ? ' ' + esc(d.upgrade) : ' available'}</span>` : '<span class="chip" style="background:var(--green-soft);color:var(--green-dark)">Up to date</span>'}</div>
      <div class="kv"><div><div>IP</div><div class="mono">${esc(d.ip || '–')}</div></div><div><div>Firmware</div><div class="mono">${esc(d.version || '–')}</div></div><div><div>Uptime</div><div class="mono">${dur(d.uptime)}</div></div><div><div>${d.type === 'lte' ? 'Signal' : 'Clients'}</div><div class="mono">${d.type === 'lte' ? lteSignal() : d.type === 'gateway' ? '–' : d.clients}</div></div></div>
      <div><div class="meter"><span class="muted">CPU</span><span class="mono">${Math.round(d.cpu)} %</span></div><div class="bar"><div style="width:${pct(d.cpu)}%"></div></div>
      <div class="meter" style="margin-top:6px"><span class="muted">Memory</span><span class="mono">${Math.round(d.mem)} %</span></div><div class="bar"><div style="width:${pct(d.mem)}%"></div></div></div>
    </a>`;
    const portClass = (p) => !p.up ? '' : p.poe > 0 ? 'ppoe' : p.speed >= 2500 ? 'pfast' : p.speed >= 1000 ? 'p1g' : 'pslow';
    const portLabel = (p) => !p.up ? '–' : p.poe > 0 ? p.poe.toFixed(1) + ' W' : p.speed >= 1000 ? p.speed / 1000 + 'G' : p.speed + 'M';
    const switches = snap.devices.filter((d) => d.ports && d.ports.length && d.type !== 'ap');
    return `
    <div class="head"><div><h1>Devices</h1><p class="sub">${c.devices} adopted · ${c.devicesOnline === c.devices ? 'all online' : c.devices - c.devicesOnline + ' offline'}${c.updates ? ' · ' + c.updates + ' update' + (c.updates > 1 ? 's' : '') + ' available' : ''}</p></div></div>
    <section aria-label="Adopted devices" class="grid g-cards">${snap.devices.map(card).join('')}</section>
    ${switches.map((d) => `<section class="card">
      <div class="card-head"><h2>${esc(d.name)} · ports</h2><div class="legend">
        <span><i class="sw" style="width:10px;height:10px;border:1px solid var(--green);background:var(--green-soft)"></i>1 GbE</span>
        <span><i class="sw" style="width:10px;height:10px;border:1px solid var(--accent);background:var(--accent-soft)"></i>2.5 GbE +</span>
        <span><i class="sw" style="width:10px;height:10px;border:1px solid var(--red);background:var(--red-soft)"></i>Below 1 GbE</span>
        <span><i class="sw" style="width:10px;height:10px;border:1px solid var(--amber);background:var(--amber-soft)"></i>PoE powering</span>
        <span><i class="sw" style="width:10px;height:10px;border:1px solid var(--border)"></i>Down</span></div></div>
      <div class="ports">${d.ports.map((p) => `<div class="port ${portClass(p)}" title="${esc(p.name || 'Port ' + p.idx)}${p.up ? ' · ' + p.speed + ' Mbps' : ' · down'}${p.sfp ? ' · SFP' : ''}"><span class="mono" style="font-size:12px">${p.idx}</span><span>${portLabel(p)}</span></div>`).join('')}</div>
      ${d.poeBudget ? `<div class="note" style="margin-top:14px">PoE <span class="mono" style="color:var(--text)">${d.poeUsed.toFixed(1)} / ${d.poeBudget} W</span></div>` : ''}
    </section>`).join('')}`;
  },

  topology() { return topo.html(); },

  // One device: an access point's radios, SSIDs and clients; a switch's ports.
  device() {
    const d = (snap.devices || []).find((x) => x.id === ui.deviceId);
    if (!d) return `<div class="head"><div><a href="#/devices">← Devices</a><h1 style="margin-top:8px">Device not found</h1></div></div><div class="unavailable">This device isn't in the console's list (anymore).</div>`;
    const typeName = { gateway: 'Gateway', switch: 'Switch', ap: 'Access point', lte: 'Mobile backup' }[d.type] || 'Device';
    const myClients = snap.clients.filter((c) => c.deviceId === d.id);
    const tile = (label, value, note = '') => `<div class="card tile"><div class="label">${label}</div><div style="font-size:18px;font-weight:700;margin-top:6px">${value}</div>${note ? `<div class="note">${note}</div>` : ''}</div>`;
    const status = !d.online ? '<span class="chip" style="background:var(--red-soft);color:var(--red)">Offline</span>'
      : d.upgrade ? `<span class="chip" style="background:var(--amber-soft);color:var(--amber)">Update${d.upgrade !== 'available' ? ' ' + esc(d.upgrade) : ' available'}</span>`
        : '<span class="chip" style="background:var(--green-soft);color:var(--green-dark)">Up to date</span>';
    let body = '';

    if (d.radios && d.radios.length) {
      const util = (u) => `<div style="display:flex;align-items:center;gap:8px;min-width:120px"><div class="bar" style="margin:0;flex:1"><div style="width:${pct(u)}%;background:${u >= 70 ? 'var(--red)' : u >= 45 ? 'var(--amber)' : 'var(--green)'}"></div></div><span class="mono">${Math.round(u)} %</span></div>`;
      body += `<section class="card"><div class="card-head"><div><h2>Radios</h2><p class="note" style="margin-top:4px">Utilisation is how busy the channel is, from this AP and its neighbours. Above about 50 % Wi-Fi slows down.</p></div></div>
        <div class="scroll"><table class="t"><thead><tr><th scope="col">Band</th><th scope="col">Channel</th><th scope="col">Width</th><th scope="col">Utilisation</th><th scope="col" class="r">Clients</th><th scope="col" class="r">Tx power</th><th scope="col" class="r">Satisfaction</th></tr></thead><tbody>
        ${d.radios.map((r) => `<tr><td style="font-weight:600">${esc(r.band)}</td><td class="mono">${r.channel || '–'}</td><td class="mono">${r.width ? esc(r.width) + ' MHz' : '–'}</td><td>${util(r.utilisation)}</td><td class="r mono">${r.clients}</td><td class="r mono">${r.txPower ? r.txPower + ' dBm' : '–'}</td><td class="r mono">${r.satisfaction >= 0 ? Math.round(r.satisfaction) + ' %' : '–'}</td></tr>`).join('')}
        </tbody></table></div></section>`;
      if (d.ssids && d.ssids.length) {
        body += `<section class="card"><div class="card-head"><h2>Wi-Fi networks</h2></div>
          <div class="scroll"><table class="t"><thead><tr><th scope="col">SSID</th><th scope="col">Band</th><th scope="col" class="r">Clients</th></tr></thead><tbody>
          ${d.ssids.map((x) => `<tr><td style="font-weight:600">${esc(x.name)}</td><td>${esc(x.band)}</td><td class="r mono">${x.clients}</td></tr>`).join('')}
          </tbody></table></div></section>`;
      }
    }

    if (d.ports && d.ports.length && d.type !== 'ap') {
      const portClass = (p) => !p.up ? '' : p.poe > 0 ? 'ppoe' : p.speed >= 2500 ? 'pfast' : p.speed >= 1000 ? 'p1g' : 'pslow';
      const portLabel = (p) => !p.up ? '–' : p.poe > 0 ? p.poe.toFixed(1) + ' W' : p.speed >= 1000 ? p.speed / 1000 + 'G' : p.speed + 'M';
      const speed = (p) => !p.up ? '<span class="chip" style="background:var(--neutral-light);color:var(--text-muted)">Down</span>'
        : `<span class="chip" style="background:${p.speed >= 2500 ? 'var(--blue-soft);color:var(--blue)' : p.speed >= 1000 ? 'var(--green-soft);color:var(--green-dark)' : 'var(--red-soft);color:var(--red)'}">${p.speed >= 1000 ? p.speed / 1000 + ' GbE' : p.speed + ' Mbps'}${p.fullDuplex || !p.speed ? '' : ' half'}</span>`;
      const peer = (x) => x.kind === 'device' && x.id ? `<a href="#/devices/${encodeURIComponent(x.id)}">${esc(x.name)}</a>` : esc(x.name);
      body += `<section class="card"><div class="card-head"><h2>Ports</h2><div class="legend">
          <span><i class="sw" style="background:var(--green-light);box-shadow:inset 0 0 0 1px var(--green)"></i>1 GbE</span>
          <span><i class="sw" style="background:var(--blue-light);box-shadow:inset 0 0 0 1px var(--blue)"></i>2.5 GbE +</span>
          <span><i class="sw" style="background:var(--red-light);box-shadow:inset 0 0 0 1px var(--red)"></i>Below 1 GbE</span>
          <span><i class="sw" style="background:var(--amber-light);box-shadow:inset 0 0 0 1px var(--amber)"></i>PoE</span></div></div>
        <div class="ports" style="margin-bottom:20px">${d.ports.map((p) => `<button type="button" data-port="${p.idx}" class="port ${portClass(p)}" style="color:inherit;font:inherit;cursor:pointer" title="${esc(p.name || 'Port ' + p.idx)}${(p.peers || []).length ? ' · ' + esc(p.peers.map((x) => x.name).join(', ')) : ''}"><span class="mono" style="font-size:12px">${p.idx}</span><span>${portLabel(p)}</span></button>`).join('')}</div>
        ${d.poeBudget ? `<div class="note" style="margin:-8px 0 16px">PoE in use: <span class="mono" style="color:var(--text)">${d.poeUsed.toFixed(1)} / ${d.poeBudget} W</span></div>` : ''}
        <div class="scroll"><table class="t" style="min-width:820px"><thead><tr><th scope="col">Port</th><th scope="col">Connected</th><th scope="col">Link</th><th scope="col" class="r">In now</th><th scope="col" class="r">Out now</th><th scope="col" class="r">PoE</th><th scope="col" class="r">Errors</th></tr></thead><tbody>
        ${d.ports.map((p) => `<tr id="port-${p.idx}"${ui.hlPort === p.idx ? ' class="hl"' : ''}><td><div style="font-weight:600">${p.idx}${p.uplink ? ' <span class="chip" style="background:var(--purple-soft);color:var(--purple)">Uplink</span>' : ''}${p.sfp ? ' <span class="tiny">SFP</span>' : ''}</div>${p.name && p.name !== 'Port ' + p.idx ? `<div class="tiny">${esc(p.name)}</div>` : ''}</td>
          <td>${(p.peers || []).length ? p.peers.map(peer).join('<br>') : '<span class="muted">–</span>'}</td><td>${speed(p)}</td>
          <td class="r mono">${p.up ? rateStr(p.rxBps) : '–'}</td><td class="r mono">${p.up ? rateStr(p.txBps) : '–'}</td>
          <td class="r mono">${p.poe > 0 ? p.poe.toFixed(1) + ' W' : '–'}</td><td class="r mono" style="${p.errors ? 'color:var(--red)' : ''}">${p.errors ? Math.round(p.errors).toLocaleString() : '0'}</td></tr>`).join('')}
        </tbody></table></div></section>`;
    }

    if (myClients.length) {
      body += `<section class="card"><div class="card-head"><h2>Clients on ${esc(d.name)}</h2><a href="#/clients">All clients</a></div>
        <div class="scroll"><table class="t"><thead><tr><th scope="col">Client</th><th scope="col">Network</th><th scope="col">${d.type === 'ap' ? 'Band' : 'Port'}</th>${d.type === 'ap' ? '<th scope="col">Signal</th>' : ''}<th scope="col" class="r">↓ / ↑ now</th></tr></thead><tbody>
        ${myClients.map((c) => `<tr><td><div style="font-weight:500">${esc(c.name)}</div><div class="sub2">${esc(c.ip || c.mac)}</div></td><td>${chip(c.network)}</td><td>${d.type === 'ap' ? esc(c.band || '–') : c.port || '–'}</td>${d.type === 'ap' ? `<td>${signal(c.signal)}</td>` : ''}<td class="r mono" style="white-space:nowrap">${rateStr(c.rxBps)} / ${rateStr(c.txBps)}</td></tr>`).join('')}
        </tbody></table></div></section>`;
    }

    return `<div class="head"><div><a href="#/devices">← Devices</a><h1 style="margin-top:8px">${esc(d.name)}</h1><p class="sub">${esc(model(d.model))} · ${typeName}</p></div>${status}</div>
      <section class="grid g-tiles">
        ${tile('IP address', `<span class="mono">${esc(d.ip || '–')}</span>`)}
        ${tile('Firmware', `<span class="mono">${esc(d.version || '–')}</span>`, d.upgrade && d.upgrade !== 'available' ? 'Update to ' + esc(d.upgrade) : '')}
        ${tile('Uptime', dur(d.uptime))}
        ${tile('CPU · memory', `${Math.round(d.cpu)} % · ${Math.round(d.mem)} %`)}
        ${d.type === 'gateway' ? '' : tile(d.type === 'lte' ? 'Signal' : 'Clients', d.type === 'lte' ? lteSignal() : myClients.length || d.clients)}
        ${d.uplink ? tile('Uplink', d.uplinkId ? `<a href="#/devices/${encodeURIComponent(d.uplinkId)}" style="font-size:15px">${esc(d.uplink)}</a>` : esc(d.uplink)) : ''}
      </section>
      ${body || '<div class="unavailable">No radio or port details for this device.</div>'}`;
  },

  // One client: what it is now, its last 24 hours and what the log says about it.
  client() {
    const mac = ui.clientMac;
    const c = snap.clients.find((x) => x.mac.toLowerCase() === mac.toLowerCase());
    if (!detail.client || detail.client.mac !== mac || Date.now() - detail.client.at > 60e3) loadClient(mac);
    const d = detail.client && detail.client.mac === mac ? detail.client.data : null;
    const name = c ? c.name : (d && d.events[0] ? d.events[0].message.split(' ')[0] : mac);
    const dev = c && c.deviceId ? (snap.devices || []).find((x) => x.id === c.deviceId) : null;
    const tile = (label, value, note = '') => `<div class="card tile"><div class="label">${label}</div><div style="font-size:17px;font-weight:700;margin-top:6px">${value}</div>${note ? `<div class="note">${note}</div>` : ''}</div>`;
    const sigPts = d ? d.points.filter((p) => p.signal) : [];
    return `<div class="head"><div><a href="#/clients">← Clients</a><h1 style="margin-top:8px">${esc(name)}</h1><p class="sub mono">${esc(c ? c.ip : '')}${c && c.ip ? ' · ' : ''}${esc(mac)}</p></div>
        ${c ? '<span class="chip" style="background:var(--green-soft);color:var(--green-dark)">Connected</span>' : '<span class="chip" style="background:var(--neutral-light);color:var(--text-muted)">Not connected now</span>'}</div>
      ${c ? `<section class="grid g-tiles">
        ${tile('Network', chip(c.network), c.vlan ? 'VLAN ' + c.vlan : '')}
        ${tile('Connected via', dev ? `<a href="#/devices/${encodeURIComponent(dev.id)}">${esc(dev.name)}</a>` : esc(c.via || '–'), dev ? esc(c.wired ? (c.port ? 'Port ' + c.port : 'Wired') : [c.band, c.via.split(' · ').slice(2).join(' · ')].filter(Boolean).join(' · ')) : '')}
        ${c.wired ? tile('Link', 'Wired', esc(c.via.split(' · ').slice(-1)[0] || '')) : tile('Signal', signal(c.signal))}
        ${tile('Now', `<span class="mono" style="font-size:15px">${rateStr(c.rxBps)} ↓ · ${rateStr(c.txBps)} ↑</span>`)}
        ${tile('This session', bytes(c.bytes), 'Connected ' + dur(c.uptime))}
        ${c.dnsQueries ? tile('DNS queries', Math.round(c.dnsQueries).toLocaleString(), 'AdGuard · ' + (snap.dns && snap.dns.units === 'days' ? snap.dns.series.length + ' days' : '24 h')) : ''}
      </section>` : ''}
      <section class="card"><div class="card-head"><h2>Traffic · last 24 h</h2>${legend(false)}</div><div id="client-chart">${d ? '' : '<div class="unavailable">Loading…</div>'}</div></section>
      ${sigPts.length > 1 ? `<section class="card"><div class="card-head"><h2>Wi-Fi signal · last 24 h</h2><span class="tiny">Above −60 dBm is good, below −72 dBm weak</span></div>
        ${lineChart(sigPts, [{ key: 'signal', color: 'var(--green)', has: (p) => p.signal }], d.from, d.to, { unit: 'dBm', label: 'Signal over 24 hours', gap: d.step * 3 })}</section>` : ''}
      <section class="card"><div class="card-head"><h2>Events · last 24 h</h2></div>
        ${!d ? '<div class="unavailable">Loading…</div>' : !d.logOk ? '<div class="unavailable">The console\'s system log isn\'t available, so there are no events per client.</div>' : eventsList(d.events.slice(0, ui.allEvents ? 50 : 15).map((e) => ({ ...e, category: '' })))
          + (d.events.length > 15 && !ui.allEvents ? `<div style="padding-top:12px"><button type="button" class="btn" id="all-events">Show all ${d.events.length}</button></div>` : '')}</section>`;
  },

  // The LTE backup: when it took over, and how good its signal was.
  lte() {
    const l = snap.wan.lte, link = (snap.wan.links || []).find((x) => x.kind === 'lte');
    if (!detail.lte || detail.lte.days !== ui.lteDays || Date.now() - detail.lte.at > 120e3) loadLTE(ui.lteDays);
    const d = detail.lte && detail.lte.days === ui.lteDays ? detail.lte.data : null;
    const now = Date.now() / 1000;
    const periods = d ? d.periods : [];
    const monthAgo = now - 30 * 86400;
    const inMonth = periods.filter((p) => p.end >= monthAgo);
    const totalSec = inMonth.reduce((a, p) => a + (p.end - p.start), 0);
    const sig = d ? d.signal : [];
    const has = (bit) => (p) => (p.has & bit) !== 0;
    const from = now - ui.lteDays * 86400;
    return `<div class="head"><div><a href="#/overview">← Overview</a><h1 style="margin-top:8px">LTE backup</h1><p class="sub">${esc([l && (l.name || model(l.model)), l && l.operator, l && l.mode, l && l.band && 'band ' + l.band].filter(Boolean).join(' · ') || 'Mobile backup')}</p></div>
        <div role="group" aria-label="Time range" class="seg small">${[[1, '24 h'], [7, '7 d'], [30, '30 d']].map(([k, t]) => `<button type="button" data-lte-days="${k}" aria-pressed="${ui.lteDays === k}">${t}</button>`).join('')}</div></div>
      <section class="grid g-tiles">
        <div class="card tile"><div class="label">Status</div><div style="font-size:17px;font-weight:700;margin-top:6px">${!link ? '–' : !link.up ? '<span style="color:var(--red)">Unavailable</span>' : link.active ? '<span style="color:var(--amber)">Carrying traffic</span>' : 'Standby'}</div>${link && link.latency > 0 ? `<div class="note">Latency ${Math.round(link.latency)} ms</div>` : ''}</div>
        <div class="card tile"><div class="label">Failovers · 30 days</div><div class="big">${d ? inMonth.length : '–'}</div><div class="note">${d ? (totalSec ? dur(totalSec) + ' on LTE in total' : 'Never on LTE') : ''}</div></div>
        <div class="card tile"><div class="label">Last failover</div><div style="font-size:17px;font-weight:700;margin-top:6px">${periods[0] ? when(periods[0].start * 1000) : '–'}</div><div class="note">${periods[0] ? (periods[0].open ? 'still on LTE' : 'lasted ' + dur(periods[0].end - periods[0].start)) : 'Not in the stored history'}</div></div>
        <div class="card tile"><div class="label">Signal now</div><div style="font-size:17px;font-weight:700;margin-top:6px">${l ? lteSignal() : '–'}</div><div class="note">${l && l.bars >= 0 ? l.bars + ' of 5 bars' : ''}</div></div>
      </section>
      <section class="card"><div class="card-head"><div><h2>Signal strength</h2><p class="note" style="margin-top:4px">RSRP and RSSI in dBm; closer to zero is better. One reading every 5 minutes.</p></div>
          <div class="legend"><span><i class="sw" style="background:var(--dl)"></i>RSRP</span><span><i class="sw" style="background:var(--purple)"></i>RSSI</span></div></div>
        ${!d ? '<div class="unavailable">Loading…</div>' : lineChart(sig, [{ key: 'rsrp', color: 'var(--dl)', has: has(1) }, { key: 'rssi', color: 'var(--purple)', has: has(4) }], from, now, { unit: 'dBm', label: 'RSRP and RSSI', empty: 'The dashboard stores a reading every 5 minutes; the chart fills in from now on.' })}</section>
      ${sig.some(has(2)) || sig.some(has(8)) ? `<section class="card"><div class="card-head"><div><h2>Signal quality</h2><p class="note" style="margin-top:4px">RSRQ and SINR in dB; higher is better.</p></div>
          <div class="legend"><span><i class="sw" style="background:var(--green)"></i>RSRQ</span><span><i class="sw" style="background:var(--ul)"></i>SINR</span></div></div>
        ${lineChart(sig, [{ key: 'rsrq', color: 'var(--green)', has: has(2) }, { key: 'sinr', color: 'var(--ul)', has: has(8) }], from, now, { unit: 'dB', label: 'RSRQ and SINR' })}</section>` : ''}
      <section class="card"><div class="card-head"><h2>Failovers</h2><span class="tiny">From the dashboard's own history (last ${snap.historyDays || 30} days)</span></div>
        ${!d ? '<div class="unavailable">Loading…</div>' : !periods.length ? '<div class="muted" style="font-size:13.5px">No failover to LTE in the stored history.</div>' : `<div class="scroll"><table class="t"><thead><tr><th scope="col">Started</th><th scope="col">Ended</th><th scope="col" class="r">Duration</th></tr></thead><tbody>
          ${periods.slice(0, 50).map((p) => `<tr><td class="mono">${when(p.start * 1000)}</td><td class="mono">${p.open ? '<span style="color:var(--amber)">still on LTE</span>' : when(p.end * 1000)}</td><td class="r mono">${dur(p.end - p.start)}</td></tr>`).join('')}
        </tbody></table></div>`}</section>`;
  },

  // Every network, with its clients and traffic.
  networks() {
    if (!ok('clients')) return `<div class="head"><h1>Networks</h1></div>${unavailable('clients')}`;
    const nets = (snap.networks || []).filter((n) => n.name);
    const maxBytes = Math.max(1, ...nets.map((n) => n.bytes));
    const total = nets.reduce((a, n) => a + n.rxBps + n.txBps, 0);
    return `<div class="head"><div><h1>Networks</h1><p class="sub">${nets.length} networks · ${snap.counts.clients} clients · ${rateStr(total)} right now. Traffic adds up what each network's clients used since they connected; click a network to see its clients.</p></div></div>
      <section class="card"><div class="scroll" style="margin-top:-20px"><table class="t" style="min-width:820px"><thead><tr>
        <th scope="col">Network</th><th scope="col">VLAN</th><th scope="col">Subnet</th><th scope="col" class="r">Clients</th><th scope="col" class="r">↓ / ↑ now</th><th scope="col">Traffic this session</th></tr></thead><tbody>
        ${nets.map((n) => `<tr><td><button type="button" class="linkish" data-net-link="${esc(n.name)}">${chip(n.name)}</button>${n.purpose === 'guest' ? ' <span class="tiny">guest</span>' : ''}</td>
          <td class="mono">${n.vlan || '–'}</td><td class="mono">${esc(n.subnet || '–')}</td>
          <td class="r"><span class="mono" style="font-weight:600">${n.clients}</span><div class="tiny">${n.wifi} Wi-Fi · ${n.wired} wired</div></td>
          <td class="r mono" style="white-space:nowrap">${rateStr(n.rxBps)} / ${rateStr(n.txBps)}</td>
          <td><div style="display:flex;align-items:center;gap:10px;min-width:180px"><div class="bar" style="margin:0;flex:1"><div style="width:${(n.bytes / maxBytes) * 100}%;background:var(--dl)"></div></div><span class="mono" style="min-width:70px;text-align:right">${bytes(n.bytes)}</span></div></td></tr>`).join('')}
      </tbody></table></div></section>`;
  },

  security() {
    const apps = snap.apps || [], max = Math.max(1, ...apps.map((a) => a.bytes));
    const tests = (snap.speedTests || []).slice(-14);
    const tmax = Math.max(1, ...tests.map((t) => Math.max(t.down, t.up)));
    const thr = snap.speedtestThreshold;
    const th = snap.threats || {};
    const sev = { High: ['var(--red-soft)', 'var(--red)'], Medium: ['var(--amber-soft)', 'var(--amber)'], Low: ['var(--blue-soft)', 'var(--blue)'] };
    return `
    <div class="head"><div><h1>Traffic &amp; security</h1><p class="sub">Traffic identification, speed tests and threat management</p></div></div>
    <section class="grid g-two">
      <div class="card" style="display:flex;flex-direction:column;gap:14px">
        <div><h2>Top traffic categories · 24 h</h2><p class="note" style="margin-top:4px">Everything the gateway routes, including traffic between your own networks.</p></div>
        ${ok('apps') ? (apps.map((a) => `<div class="app-row"><div>${esc(a.name)}</div><div class="bar"><div style="width:${(a.bytes / max) * 100}%"></div></div><div class="mono r" style="text-align:right">${bytes(a.bytes)}</div></div>`).join('') || '<div class="muted">No traffic recorded yet.</div>') : unavailable('apps')}
      </div>
      <div class="card">
        <div class="card-head"><h2>Speed tests</h2><div class="legend"><span><i class="sw" style="background:var(--dl)"></i>Download</span><span><i class="sw" style="background:var(--ul)"></i>Upload</span></div></div>
        ${!ok('speedtests') ? unavailable('speedtests') : !tests.length ? '<div class="unavailable">No speed tests in the last 7 days. Schedule them in UniFi Network under Internet settings.</div>' : `
        <div class="st">${tests.map((t) => `<div class="st-col" title="${when(t.time)} · ${t.down.toFixed(0)} ↓ / ${t.up.toFixed(0)} ↑ Mbps · ${t.latency} ms">
          <div class="tiny mono">${t.down.toFixed(0)}</div>
          <div class="st-bars"><div style="height:${(t.down / tmax) * 140}px;background:${thr && t.down < thr ? 'var(--red)' : 'var(--dl)'}"></div><div style="height:${(t.up / tmax) * 140}px;background:var(--ul)"></div></div>
          <div class="tiny">${new Date(t.time).toLocaleDateString([], { weekday: 'short' })}</div></div>`).join('')}</div>
        ${thr ? `<p class="note" style="margin-top:14px">Red: download below ${thr} Mbps.</p>` : ''}`}
      </div>
    </section>
    <section aria-label="Threat summary" class="grid g-tiles">
      <div class="card tile"><div class="label">Threats detected · 7 d</div><div class="big">${ok('alerts') ? (th.count7d || 0).toLocaleString() : '–'}</div></div>
      <div class="card tile"><div class="label">IPS mode</div><div style="font-size:20px;font-weight:700;margin-top:8px">${esc(th.mode || '–')}</div></div>
      <div class="card tile"><div class="label">Top source country</div><div style="font-size:20px;font-weight:700;margin-top:8px">${esc(th.topCountry || '–')}</div></div>
    </section>
    <section class="card">
      <div class="card-head"><h2>IDS / IPS alerts</h2></div>
      ${!ok('alerts') ? unavailable('alerts') : !snap.alerts.length ? '<div class="muted">No alerts in the last 7 days.</div>' : `<div class="scroll"><table class="t" style="min-width:820px">
        <thead><tr><th scope="col">Time</th><th scope="col">Severity</th><th scope="col">Detection</th><th scope="col">Source</th><th scope="col">Destination</th><th scope="col" class="r">Action</th></tr></thead>
        <tbody>${snap.alerts.slice(0, ui.alerts).map((a) => `<tr><td class="mono muted" style="white-space:nowrap">${when(a.time)}</td>
          <td><span class="chip" style="background:${sev[a.severity][0]};color:${sev[a.severity][1]}">${a.severity}</span></td>
          <td style="white-space:nowrap">${esc(a.signature)}</td><td class="mono">${esc(a.source)}${a.country ? ` <span class="muted">${esc(a.country)}</span>` : ''}</td><td class="mono">${esc(a.dest)}</td>
          <td class="r" style="color:${/block|drop/i.test(a.action) ? 'var(--green)' : 'var(--muted)'}">${esc(a.action)}</td></tr>`).join('')}</tbody></table></div>
      ${snap.alerts.length > ui.alerts ? `<div style="padding-top:12px"><button class="btn" id="more-alerts">Show ${Math.min(25, snap.alerts.length - ui.alerts)} more</button> <span class="note">of the latest ${snap.alerts.length}</span></div>` : ''}`}
    </section>
    ${blocksCard()}
    ${dnsCard()}
    <section class="card">
      <div class="card-head"><h2>Events</h2></div>
      ${ok('events') ? eventsList(snap.events) : unavailable('events')}
    </section>
    ${notifyCard()}`;
  },
};

// ---------- internet connections ----------
function linksTile(w) {
  const row = (l) => {
    const state = !l.up ? ['Down', 'var(--red-soft)', 'var(--red)'] : l.active ? ['Active', 'var(--green-soft)', 'var(--green-dark)'] : ['Standby', 'var(--blue-soft)', 'var(--blue)'];
    return `<div style="display:flex;align-items:center;gap:8px;justify-content:space-between">
      <div style="display:flex;align-items:center;gap:8px;min-width:0"><span class="dot ${l.up ? (l.active ? 'dot-green' : 'dot-accent') : 'dot-red'}"></span>
      <div style="min-width:0"><div style="font-weight:600;white-space:nowrap;overflow:hidden;text-overflow:ellipsis">${esc(l.isp || l.name)}</div><div class="tiny">${l.isp ? esc(l.name) + (l.kind === 'lte' ? ' · mobile' : '') : l.kind === 'lte' ? 'Mobile backup' : 'Wired'}${l.latency > 0 ? ' · ' + Math.round(l.latency) + ' ms' : ''}</div></div></div>
      <span class="chip" style="background:${state[1]};color:${state[2]}">${state[0]}</span></div>`;
  };
  return `<div class="card tile" style="grid-column:span 2"><div class="label">Internet</div><div style="display:flex;flex-direction:column;gap:10px;margin-top:10px">${w.links.map(row).join('')}</div>
    <div class="note">${w.ipv6 ? 'IPv4 + IPv6' : 'IPv4'}${w.uptime ? ' · up ' + dur(w.uptime) : ''}</div></div>`;
}

function lteCard(l) {
  // Rough quality bands commonly used for LTE.
  const q = {
    rsrp: (v) => v >= -80 ? 0 : v >= -90 ? 1 : v >= -100 ? 2 : 3,
    rsrq: (v) => v >= -10 ? 0 : v >= -15 ? 2 : 3,
    sinr: (v) => v >= 20 ? 0 : v >= 13 ? 1 : v >= 0 ? 2 : 3,
    rssi: (v) => v >= -65 ? 0 : v >= -75 ? 1 : v >= -85 ? 2 : 3,
  };
  const label = ['Excellent', 'Good', 'Fair', 'Poor'], color = ['var(--green)', 'var(--accent)', 'var(--amber)', 'var(--red)'];
  const metric = (k, name, unit) => {
    if (!l.has || !l.has[k]) return '';
    const v = l[k], g = q[k](v);
    return `<div class="card tile" style="background:var(--bg)"><div class="label">${name}</div><div class="big" style="font-size:22px">${v} <small>${unit}</small></div><div class="note" style="color:${color[g]}">${label[g]}</div></div>`;
  };
  const bars = l.bars >= 0 ? `<span aria-label="${l.bars} of 5 bars" style="display:inline-flex;align-items:flex-end;gap:2px;height:16px">${[1, 2, 3, 4, 5].map((i) => `<i style="width:4px;height:${i * 3 + 1}px;border-radius:1px;background:${i <= l.bars ? 'var(--accent)' : 'var(--border)'}"></i>`).join('')}</span>` : '';
  const status = !l.connected ? ['Not connected', 'var(--red-soft)', 'var(--red)'] : l.active ? ['Failover active', 'var(--amber-soft)', 'var(--amber)'] : ['Standby', 'var(--blue-soft)', 'var(--blue)'];
  const metrics = metric('rsrp', 'RSRP', 'dBm') + metric('rsrq', 'RSRQ', 'dB') + metric('sinr', 'SINR', 'dB') + metric('rssi', 'RSSI', 'dBm');
  return `<section class="card">
    <div class="card-head"><div style="display:flex;align-items:center;gap:10px"><h2>Mobile backup${l.operator ? ' · ' + esc(l.operator) : ''}</h2>${bars}<a href="#/lte" style="font-size:13px">History</a></div>
      <span class="chip" style="background:${status[1]};color:${status[2]}">${status[0]}</span></div>
    <div class="note" style="margin:-4px 0 14px">${[l.name || l.model, l.mode, l.band && 'band ' + l.band, l.ip].filter((v, i, a) => v && a.findIndex((x) => String(x).toLowerCase() === String(v).toLowerCase()) === i).map(esc).join(' · ')}</div>
    ${metrics ? `<div class="grid g-tiles">${metrics}</div>` : '<div class="muted" style="font-size:13px">The console reports no signal values for this device.</div>'}
  </section>`;
}

// ---------- detail data (client page, LTE page) ----------
const detail = {};
async function loadClient(mac) {
  if (detail.clientLoading === mac) return;
  detail.clientLoading = mac;
  try {
    const r = await fetch('api/client/' + encodeURIComponent(mac));
    if (r.ok) {
      const data = await r.json();
      data.points = data.points || []; data.events = data.events || [];
      detail.client = { mac, at: Date.now(), data };
    }
  } catch (e) { /* keep */ }
  detail.clientLoading = null;
  if (ui.view === 'client' && ui.clientMac === mac) render();
}
async function loadLTE(days) {
  if (detail.lteLoading === days) return;
  detail.lteLoading = days;
  try {
    const r = await fetch('api/lte?days=' + days);
    if (r.ok) {
      const data = await r.json();
      data.periods = data.periods || []; data.signal = data.signal || [];
      detail.lte = { days, at: Date.now(), data };
    }
  } catch (e) { /* keep */ }
  detail.lteLoading = null;
  if (ui.view === 'lte') render();
}

// ---------- firewall blocks ----------
function blocksCard() {
  if (!ok('blocks')) return `<section class="card"><div class="card-head"><h2>Firewall blocks · 24 h</h2></div>${unavailable('blocks')}</section>`;
  const b = snap.blocks;
  if (!b) return '';
  const maxH = Math.max(1, ...b.hourly);
  const known = new Set(snap.clients.map((c) => c.mac.toLowerCase()));
  const name = (x) => x.id && known.has(x.id.toLowerCase()) ? `<a href="#/clients/${encodeURIComponent(x.id)}">${esc(x.name)}</a>` : esc(x.name);
  const list = (title, rows, link) => `<div><div class="label" style="margin-bottom:8px">${title}</div>${rows.length ? rows.map((r) => `<div style="display:flex;justify-content:space-between;gap:10px;padding:6px 0;border-bottom:1px solid var(--border);font-size:13.5px"><span style="min-width:0;overflow:hidden;text-overflow:ellipsis;white-space:nowrap">${link ? name(r) : esc(r.name)}</span><span class="mono">${r.n.toLocaleString()}</span></div>`).join('') : '<div class="muted" style="font-size:13px">–</div>'}</div>`;
  return `<section class="card"><div class="card-head"><div><h2>Firewall blocks · 24 h</h2><p class="note" style="margin-top:4px">Traffic your firewall policies stopped, from the console's system log.</p></div><div class="big" style="margin:0">${b.total.toLocaleString()}</div></div>
    <div aria-label="Blocks per hour, last 24 hours" role="img" style="display:flex;align-items:flex-end;gap:3px;height:56px;margin-bottom:6px">${b.hourly.map((n, i) => `<div title="${n} blocks, ${23 - i === 0 ? 'this hour' : 23 - i + ' h ago'}" style="flex:1;height:${Math.max(2, (n / maxH) * 56)}px;background:var(--red);opacity:${n ? 0.75 : 0.15};border-radius:2px 2px 0 0"></div>`).join('')}</div>
    <div class="mono tiny" style="display:flex;justify-content:space-between;margin-bottom:18px"><span>24 h ago</span><span>12 h ago</span><span>now</span></div>
    <div class="grid" style="grid-template-columns:repeat(auto-fit,minmax(220px,1fr));gap:24px">
      ${list('Most blocked devices', b.clients, true)}${list('Policies', b.policies)}${list('Blocked destinations', b.targets)}
    </div></section>`;
}

// ---------- AdGuard DNS ----------
function dnsCard() {
  if (!snap.sources || !('dns' in snap.sources)) return '';
  const period = (d) => d && d.units === 'days' ? `${d.series.length} days` : '24 h';
  if (!ok('dns')) return `<section class="card"><div class="card-head"><h2>DNS · AdGuard</h2></div>${unavailable('dns')}</section>`;
  const d = snap.dns;
  if (!d) return '';
  const maxQ = Math.max(1, ...d.series.map((p) => p.q));
  const row = (label, n) => `<div style="display:flex;justify-content:space-between;gap:10px;padding:6px 0;border-bottom:1px solid var(--border);font-size:13.5px"><span style="min-width:0;overflow:hidden;text-overflow:ellipsis;white-space:nowrap">${label}</span><span class="mono">${Math.round(n).toLocaleString()}</span></div>`;
  const list = (title, rows) => `<div><div class="label" style="margin-bottom:8px">${title}</div>${rows.length ? rows.join('') : '<div class="muted" style="font-size:13px">–</div>'}</div>`;
  const peers = (d.clients || []).slice(0, 10).map((c) => row(c.mac ? `<a href="#/clients/${encodeURIComponent(c.mac)}">${esc(c.name)}</a> <span class="muted mono tiny">${esc(c.ip)}</span>` : `<span class="mono">${esc(c.ip)}</span>`, c.queries));
  return `<section class="card"><div class="card-head"><div><h2>DNS · AdGuard · ${period(d)}</h2><p class="note" style="margin-top:4px">From ${esc(d.source)} · ${d.blockedPct.toFixed(1)}% blocked · ${d.avgMs.toFixed(1)} ms average</p></div>
      <div style="text-align:right"><div class="big" style="margin:0">${Math.round(d.queries).toLocaleString()}</div><div class="note">${Math.round(d.blocked).toLocaleString()} blocked</div></div></div>
    <div aria-label="DNS queries and blocks per ${d.units === 'days' ? 'day' : 'hour'}" role="img" style="display:flex;align-items:flex-end;gap:3px;height:56px;margin-bottom:18px">${d.series.map((p) => `<div title="${p.q.toLocaleString()} queries, ${p.b.toLocaleString()} blocked" style="flex:1;height:${Math.max(2, (p.q / maxQ) * 56)}px;display:flex;flex-direction:column;justify-content:flex-end;background:var(--green);opacity:.75;border-radius:2px 2px 0 0"><div style="height:${(p.b / Math.max(1, p.q)) * 100}%;background:var(--red)"></div></div>`).join('')}</div>
    <div class="grid" style="grid-template-columns:repeat(auto-fit,minmax(220px,1fr));gap:24px">
      ${list('Top clients', peers)}${list('Most queried', d.domains.map((r) => row(esc(r.name), r.n)))}${list('Most blocked', d.blockedDomains.map((r) => row(esc(r.name), r.n)))}
    </div></section>`;
}

// ---------- notifications ----------
let notif = null, notifAt = 0, notifMsg = '';
async function loadNotify() {
  try { const r = await fetch('api/notify'); if (r.ok) notif = await r.json(); } catch (e) { /* keep */ }
  notifAt = Date.now();
  if (ui.view === 'security') render();
}
async function testNotify() {
  notifMsg = 'Sending…'; render();
  try {
    const r = await fetch('api/notify/test', { method: 'POST' });
    const j = await r.json();
    notifMsg = r.ok ? `Test sent to ${j.sent.join(', ')}. Delivery results appear below in a few seconds.` : j.error;
  } catch (e) { notifMsg = 'Could not reach the dashboard.'; }
  render();
  setTimeout(loadNotify, 4000);
}
function notifyCard() {
  if (!notif || Date.now() - notifAt > 30e3) { if (Date.now() - notifAt > 5e3) loadNotify(); }
  if (!notif) return '';
  const names = { ntfy: 'ntfy', telegram: 'Telegram', email: 'E-mail', apprise: 'Apprise', webhook: 'Webhook' };
  const ch = notif.channels || [];
  const sent = (notif.sent || []).slice(0, 10);
  return `<section class="card">
    <div class="card-head"><div><h2>Notifications</h2><p class="note" style="margin-top:4px">${ch.length
      ? `Sending to ${ch.map((c) => esc(names[c] || c)).join(', ')} · ${notif.events && notif.events.length ? 'events: ' + notif.events.map(esc).join(', ') : 'all events'} · down or offline must last ${esc(notif.grace)}`
      : 'No channel set up yet. Add ntfy, Telegram, e-mail, Apprise or a webhook in <span class="mono">.env</span> (see the README) and restart.'}</p></div>
      ${ch.length ? '<button type="button" class="btn" id="notify-test">Send test</button>' : ''}</div>
    ${notifMsg ? `<p class="note" role="status" style="margin:0 0 10px">${esc(notifMsg)}</p>` : ''}
    ${sent.length ? `<div class="scroll"><table class="t"><thead><tr><th scope="col">Time</th><th scope="col">Message</th><th scope="col">Channel</th><th scope="col" class="r">Result</th></tr></thead><tbody>
      ${sent.map((m) => `<tr><td class="mono muted" style="white-space:nowrap">${when(new Date(m.time).getTime())}</td><td>${esc(m.title)}</td><td>${esc(names[m.channel] || m.channel)}</td>
        <td class="r" style="color:${m.error ? 'var(--red)' : 'var(--green)'}">${m.error ? esc(m.error) : 'Delivered'}</td></tr>`).join('')}
    </tbody></table></div>` : ch.length ? '<div class="muted" style="font-size:13px">Nothing sent since the dashboard started.</div>' : ''}
  </section>`;
}

// Connection problems with the console, shown above every screen.
function problems() {
  const errs = Object.entries(snap.sources).filter(([k, v]) => v !== 'ok' && ['overview', 'clients', 'devices', 'user'].includes(k));
  if (!errs.length) return '';
  const names = { overview: 'Gateway & WAN', clients: 'Clients', devices: 'Devices', user: 'Read-only user' };
  return `<div role="alert" class="card" style="border-color:var(--amber);background:var(--amber-soft)">
    <h2 style="color:var(--amber)">Can't read everything from the console</h2>
    <ul style="margin:10px 0 0;padding-left:18px">${errs.map(([k, v]) => `<li><b>${names[k]}:</b> <span class="mono" style="font-size:12px">${esc(v)}</span></li>`).join('')}</ul>
  </div>`;
}

function lteSignal() {
  const l = snap.wan.lte;
  if (!l) return '–';
  if (l.has && l.has.rsrp) return l.rsrp + ' dBm';
  if (l.has && l.has.rssi) return l.rssi + ' dBm';
  return l.bars >= 0 ? l.bars + ' / 5' : '–';
}

function eventsList(list) {
  if (!list || !list.length) return '<div class="muted">No recent events.</div>';
  const dot = { alert: 'dot-red', warn: 'dot-amber', ok: 'dot-green', info: 'dot-accent' };
  return `<ul class="events">${list.map((e) => `<li><span class="dot ${dot[e.level] || 'dot-accent'}"></span><div style="flex:1;min-width:0"><div>${esc(e.message)}</div><div class="muted" style="font-size:12px">${esc(e.category)}</div></div><span class="time">${when(e.time)}</span></li>`).join('')}</ul>`;
}


// ---------- shell: theme, menu, breadcrumb, status ----------
const THEMES = [
  ['auto', 'Automatic: light 07:00–19:00, dark 19:00–07:00', '<rect x="2" y="3" width="20" height="14" rx="2"/><line x1="8" y1="21" x2="16" y2="21"/><line x1="12" y1="17" x2="12" y2="21"/>'],
  ['light', 'Light theme', '<circle cx="12" cy="12" r="4"/><line x1="12" y1="2" x2="12" y2="4"/><line x1="12" y1="20" x2="12" y2="22"/><line x1="4.93" y1="4.93" x2="6.34" y2="6.34"/><line x1="17.66" y1="17.66" x2="19.07" y2="19.07"/><line x1="2" y1="12" x2="4" y2="12"/><line x1="20" y1="12" x2="22" y2="12"/><line x1="4.93" y1="19.07" x2="6.34" y2="17.66"/><line x1="17.66" y1="6.34" x2="19.07" y2="4.93"/>'],
  ['dark', 'Dark theme', '<path d="M21 12.79A9 9 0 1 1 11.21 3 7 7 0 0 0 21 12.79z"/>'],
];
let themePref = 'auto';
try { themePref = localStorage.getItem('theme') || 'auto'; } catch (e) { /* private mode */ }
function applyTheme() {
  const h = new Date().getHours();
  const t = themePref === 'auto' ? (h >= 7 && h < 19 ? 'light' : 'dark') : themePref;
  document.documentElement.setAttribute('data-theme', t);
  document.querySelector('meta[name="theme-color"]').setAttribute('content', t === 'dark' ? '#0a0f18' : '#67b279');
  document.querySelectorAll('.theme-switch').forEach((g) => {
    g.innerHTML = THEMES.map(([v, label, icon]) => `<button type="button" data-theme-pref="${v}" aria-pressed="${themePref === v}" title="${label}" aria-label="${label}"><svg aria-hidden="true" width="16" height="16" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round">${icon}</svg></button>`).join('');
  });
}
document.addEventListener('click', (e) => {
  const b = e.target.closest('[data-theme-pref]');
  if (!b) return;
  themePref = b.dataset.themePref;
  try { localStorage.setItem('theme', themePref); } catch (err) { /* ignore */ }
  applyTheme();
});
setInterval(() => { if (themePref === 'auto') applyTheme(); }, 60000);
applyTheme();

// Sidebar folds to an icon rail on wide screens; a drawer on phones.
try { if (localStorage.getItem('nav-collapsed') === '1') $('#layout').classList.add('collapsed'); } catch (e) { /* ignore */ }
$('#collapse').addEventListener('click', () => {
  const on = $('#layout').classList.toggle('collapsed');
  const label = on ? 'Expand menu' : 'Collapse menu';
  $('#collapse').setAttribute('aria-label', label); $('#collapse').title = label;
  try { localStorage.setItem('nav-collapsed', on ? '1' : '0'); } catch (e) { /* ignore */ }
});
function drawer(open) {
  $('#sidebar').classList.toggle('open', open);
  $('#nav-overlay').classList.toggle('open', open);
  $('#nav-toggle').setAttribute('aria-expanded', String(open));
}
$('#nav-toggle').addEventListener('click', () => drawer(!$('#sidebar').classList.contains('open')));
$('#nav-overlay').addEventListener('click', () => drawer(false));
document.addEventListener('keydown', (e) => { if (e.key === 'Escape') drawer(false); });

const TITLES = { overview: 'Overview', clients: 'Clients', client: 'Clients', devices: 'Devices', device: 'Devices', topology: 'Topology', networks: 'Networks', lte: 'Overview › LTE backup', security: 'Traffic & security' };

// The header pill: what needs attention most, like aa's status pill.
function pillState() {
  if (!snap) return ['', 'Connecting'];
  const src = snap.sources || {};
  if (!live) return ['critical', 'Reconnecting'];
  if (['overview', 'clients', 'devices'].every((k) => src[k] && src[k] !== 'ok')) return ['critical', 'Console unreachable'];
  const off = (snap.devices || []).filter((d) => !d.online).length;
  const lteActive = (snap.wan.links || []).some((l) => l.kind === 'lte' && l.active);
  const main = (snap.wan.links || []).find((l) => l.kind !== 'lte');
  if (snap.wan.status === 'down' || (main && !main.up && !lteActive)) return ['critical', 'Internet down'];
  if (off) return ['critical', off === 1 ? '1 device offline' : off + ' devices offline'];
  if (lteActive) return ['warning', 'On LTE backup'];
  const lte = (snap.wan.links || []).find((l) => l.kind === 'lte');
  if (lte && !lte.up) return ['warning', 'LTE backup unavailable'];
  if (['overview', 'clients', 'devices'].some((k) => src[k] && src[k] !== 'ok')) return ['warning', 'Partly connected'];
  return ['ok', 'Operational'];
}

// ---------- rendering ----------
function render() {
  if (!snap) return;
  const active = document.activeElement, id = active && active.id, caret = active && active.selectionStart;
  const sx = window.scrollX, sy = window.scrollY;
  let html;
  const onMap = ui.view === 'topology', keep = onMap && document.getElementById('topo');
  try {
    // The map keeps its elements between polls and shows problems() itself.
    if (!keep) html = (onMap ? '' : problems()) + (views[ui.view] || views.overview)();
  } catch (err) {
    console.error(err);
    html = `<div class="head"><h1>Something went wrong</h1></div><div class="unavailable">This screen couldn't be drawn: ${esc(err.message)}. The raw data is at <a href="api/snapshot">api/snapshot</a>.</div>`;
  }
  if (!keep) $('#view').innerHTML = html;
  if (onMap) topo.update();
  if (ui.view === 'client' && detail.client && detail.client.mac === ui.clientMac) {
    drawSeries('client-chart', detail.client.data, { label: 'Traffic over 24 hours', empty: 'No traffic recorded for this client yet. The dashboard keeps 24 hours per client, from when it started.' });
  }
  if (ui.view === 'overview') {
    drawChart();
    if (!hist || hist.range !== ui.range) loadHistory();
  }
  if (id && document.getElementById(id)) {
    const el = document.getElementById(id);
    el.focus();
    if (caret != null && el.setSelectionRange) el.setSelectionRange(caret, caret);
  }
  window.scrollTo(sx, sy);
  const navView = { device: 'devices', client: 'clients', lte: 'overview' }[ui.view] || ui.view;
  document.querySelectorAll('.nav a').forEach((a) => { if (a.dataset.view === navView) a.setAttribute('aria-current', 'page'); else a.removeAttribute('aria-current'); });
  if (ui.view === 'device' && snap) { const d = (snap.devices || []).find((x) => x.id === ui.deviceId); if (d) $('#crumb').textContent = 'Devices › ' + d.name; }
  status();
}

function status() {
  if (!snap) return;
  const age = Math.round((Date.now() - new Date(snap.updatedAt)) / 1000);
  const core = ['overview', 'clients', 'devices'].map((k) => (snap.sources || {})[k]);
  const down = core.filter((v) => v && v !== 'ok').length;
  $('#status-dot').className = 'dot ' + (!live || down === 3 ? 'dot-red' : down || (snap.sources || {}).user ? 'dot-amber' : 'dot-green');
  $('#status-text').textContent = !live ? 'Reconnecting' : down === 3 ? 'Console unreachable' : down ? 'Partly connected' : 'API connected';
  $('#status-mode').textContent = { 'api-key': 'Integration API key', user: 'Read-only user', 'api-key+user': 'API key + read-only user' }[snap.mode] || '';
  $('#status-age').textContent = age < 5 ? 'Updated just now' : `Updated ${age} s ago`;
  const v = snap.version || {};
  const cur = /^main-/.test(v.current || '') ? 'main · ' + v.current.slice(5, 12) : v.current || '';
  $('#status-version').innerHTML = v.updateAvailable
    ? `${esc(cur)} · <a href="${esc(v.url)}" target="_blank" rel="noopener">${esc(v.latest)} available</a>`
    : esc(cur);
  $('#brand-sub').textContent = `${model(snap.gateway.model) || snap.gateway.name || 'UniFi OS'} · ${snap.site}`;
  const [kind, text] = pillState();
  $('#pill').className = 'status-pill ' + kind;
  $('#pill-text').textContent = text;
  $('#pill').href = kind === 'critical' && text.includes('device') ? '#/devices' : '#/overview';
  document.title = `${rateStr(snap.wan.rxBps)} ↓ · ${TITLES[ui.view]} · UniFi dashboard`;
}

// ---------- events ----------
function route() {
  const m = location.hash.match(/^#\/(\w+)(?:\/([^?#]+))?/) || [];
  const v = m[1];
  if (v === 'clients' && m[2]) {
    ui.allEvents = false;
    ui.view = 'client';
    ui.clientMac = decodeURIComponent(m[2]);
  } else if (v === 'devices' && m[2]) {
    ui.hlPort = null;
    ui.view = 'device';
    ui.deviceId = decodeURIComponent(m[2]);
  } else {
    ui.view = views[v] && v !== 'device' && v !== 'client' ? v : 'overview';
  }
  const dev = ui.view === 'device' && snap ? (snap.devices || []).find((d) => d.id === ui.deviceId) : null;
  const cl = ui.view === 'client' && snap ? snap.clients.find((c) => c.mac.toLowerCase() === (ui.clientMac || '').toLowerCase()) : null;
  $('#crumb').textContent = ui.view === 'device' ? 'Devices › ' + (dev ? dev.name : 'Device') : ui.view === 'client' ? 'Clients › ' + (cl ? cl.name : ui.clientMac) : TITLES[ui.view];
  document.title = $('#crumb').textContent + ' · UniFi dashboard';
  drawer(false);
  render();
  $('#view').focus({ preventScroll: true });
  window.scrollTo(0, 0);
}
window.addEventListener('hashchange', route);

$('#view').addEventListener('input', (e) => {
  if (e.target.id === 'q') { ui.q = e.target.value; render(); }
});
$('#view').addEventListener('click', (e) => {
  const ld = e.target.closest('[data-lte-days]');
  if (ld) { ui.lteDays = Number(ld.dataset.lteDays); render(); return; }
  const pb = e.target.closest('[data-port]');
  if (pb) {
    const row = document.getElementById('port-' + pb.dataset.port);
    ui.hlPort = Number(pb.dataset.port);
    if (row) {
      document.querySelectorAll('tr.hl').forEach((r) => r.classList.remove('hl'));
      row.classList.add('hl');
      row.scrollIntoView({ block: 'center', behavior: matchMedia('(prefers-reduced-motion: reduce)').matches ? 'auto' : 'smooth' });
    }
    return;
  }
  const nl = e.target.closest('[data-net-link]');
  if (nl) { ui.net = nl.dataset.netLink; location.hash = '#/clients'; return; }
  const rb = e.target.closest('[data-range]');
  if (rb) { setRange(rb.dataset.range); return; }
  const net = e.target.closest('[data-net]');
  if (net) { ui.net = net.dataset.net; render(); return; }
  const s = e.target.closest('[data-sort]');
  if (s) { const k = s.dataset.sort; ui.dir = ui.sort === k ? -ui.dir : (k === 'name' || k === 'ip' || k === 'network' ? 1 : -1); ui.sort = k; render(); return; }
  if (e.target.id === 'csv') exportCSV();
  if (e.target.id === 'more-alerts') { ui.alerts += 25; render(); }
  if (e.target.id === 'notify-test') testNotify();
  if (e.target.id === 'all-events') { ui.allEvents = true; render(); }
});

$('#view').addEventListener('pointermove', (e) => {
  const box = e.target.closest && e.target.closest('.chart-box');
  if (!box) { if (ui.hover) hideHover(); return; }
  const r = box.getBoundingClientRect();
  ui.hover = { id: box.dataset.chart, frac: Math.min(1, Math.max(0, (e.clientX - r.left) / r.width)) };
  showHover(ui.hover.id, ui.hover.frac);
});
$('#view').addEventListener('pointerleave', () => hideHover());

function exportCSV() {
  const rows = [['name', 'mac', 'ip', 'network', 'vlan', 'wired', 'connected_via', 'signal_dbm', 'bytes', 'uptime_s']]
    .concat(snap.clients.map((c) => [c.name, c.mac, c.ip, c.network, c.vlan, c.wired, c.via, c.signal || '', c.bytes, c.uptime]));
  const csv = rows.map((r) => r.map((v) => `"${String(v ?? '').replace(/"/g, '""')}"`).join(',')).join('\n');
  const a = Object.assign(document.createElement('a'), { href: URL.createObjectURL(new Blob([csv], { type: 'text/csv' })), download: 'clients.csv' });
  a.click();
  URL.revokeObjectURL(a.href);
}

// ---------- data ----------
let live = false;
function connect() {
  const es = new EventSource('api/stream');
  es.onmessage = (m) => {
    live = true;
    snap = JSON.parse(m.data);
    // Go sends null for an empty list; the views expect arrays.
    for (const k of ['clients', 'networks', 'devices', 'events', 'alerts', 'apps', 'speedTests']) snap[k] = snap[k] || [];
    snap.sources = snap.sources || {};
    snap.threats = snap.threats || {};
    snap.wan.links = snap.wan.links || [];
    render();
  };
  es.onerror = () => { live = false; status(); };
}
setInterval(status, 1000);
route();
connect();
