'use strict';

// ---------- state ----------
let snap = null;
const ui = { view: 'overview', q: '', net: '', sort: 'bytes', dir: -1, alerts: 15 };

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

// ---------- throughput chart ----------
// History comes from /api/history per range; the chart's x axis always spans
// the whole range, so gaps (dashboard off, console unreachable) show as gaps.
const RANGES = [['1h', '1 h'], ['24h', '24 h'], ['7d', '7 d'], ['30d', '30 d']];
const REFRESH = { '1h': 15e3, '24h': 60e3, '7d': 300e3, '30d': 300e3 };
let hist = null, histLoading = false, histTimer = null;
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

function chartCard() {
  return `<section class="card">
    <div class="card-head"><div style="display:flex;align-items:center;gap:14px;flex-wrap:wrap"><h2>WAN throughput</h2>
      <div role="group" aria-label="Time range" class="seg">${RANGES.map(([k, l]) => `<button type="button" data-range="${k}" aria-pressed="${ui.range === k}">${l}</button>`).join('')}</div></div>
      <div class="legend"><span><i class="sw" style="background:var(--dl)"></i>Download</span><span><i class="sw" style="background:var(--ul)"></i>Upload</span><span><i class="sw" style="background:var(--red-light);box-shadow:inset 0 0 0 1px var(--red)"></i>On LTE backup</span></div></div>
    <div id="chart"></div>
  </section>`;
}

function drawChart() {
  const el = document.getElementById('chart');
  if (!el) return;
  if (!hist || hist.range !== ui.range) {
    el.innerHTML = '<div class="unavailable">Loading…</div>';
    return;
  }
  const pts = hist.points || [];
  if (pts.length < 2) {
    el.innerHTML = '<div class="unavailable">Collecting data. The chart fills in as the dashboard runs.</div>';
    return;
  }
  const W = 900, H = 220, pad = 8;
  const t0 = hist.from, t1 = hist.to, span = Math.max(1, t1 - t0), step = hist.step || 60;
  const top = Math.max(1, ...pts.map((p) => Math.max(p.rx, p.tx))) * 1.12;
  const x = (t) => ((t - t0) / span) * W;
  const y = (v) => H - pad - (v / top) * (H - pad * 2);
  // break the line where buckets are missing
  const path = (k) => {
    let d = '', prev = null;
    for (const p of pts) {
      const cmd = prev === null || p.t - prev > step * 2.5 ? 'M' : 'L';
      d += `${cmd}${x(p.t + step / 2).toFixed(1)},${y(p[k]).toFixed(1)} `;
      prev = p.t;
    }
    return d;
  };
  const area = () => {
    let d = '', run = [];
    const close = () => {
      if (run.length > 1) d += `M${x(run[0].t + step / 2).toFixed(1)},${H} ` + run.map((p) => `L${x(p.t + step / 2).toFixed(1)},${y(p.rx).toFixed(1)}`).join(' ') + ` L${x(run[run.length - 1].t + step / 2).toFixed(1)},${H}Z `;
      run = [];
    };
    let prev = null;
    for (const p of pts) {
      if (prev !== null && p.t - prev > step * 2.5) close();
      run.push(p); prev = p.t;
    }
    close();
    return d;
  };
  // LTE periods as shaded bands
  let bands = '', start = null, last = null;
  for (const p of pts.concat([{ t: Infinity }])) {
    if (p.lte && start === null) start = p.t;
    if ((!p.lte || p.t - last > step * 2.5) && start !== null) {
      bands += `<rect x="${x(start).toFixed(1)}" y="0" width="${Math.max(2, x(last + step) - x(start)).toFixed(1)}" height="${H}" style="fill:var(--red);fill-opacity:.14"/>`;
      start = p.lte ? p.t : null;
    }
    last = p.t;
  }
  const grid = [0.25, 0.5, 0.75].map((f) => `<line x1="0" x2="${W}" y1="${(H * f).toFixed(0)}" y2="${(H * f).toFixed(0)}"/>`).join('');
  const long = span > 2 * 86400;
  const fmt = (s) => long
    ? new Date(s * 1000).toLocaleDateString([], { weekday: 'short', day: 'numeric', month: 'short' })
    : hhmm(s * 1000);
  const ticks = [];
  for (let i = 0; i <= 6; i++) ticks.push(`<span>${i === 6 ? 'now' : fmt(t0 + (span * i) / 6)}</span>`);
  const peakRx = Math.max(...pts.map((p) => p.rxMax || p.rx)), peakTx = Math.max(...pts.map((p) => p.txMax || p.tx));
  el.innerHTML = `<div class="chart-box" style="position:relative" data-w="${W}">
      <svg role="img" aria-label="WAN throughput over ${esc(ui.range)}: peak ${esc(rateStr(peakRx))} down, ${esc(rateStr(peakTx))} up" viewBox="0 0 ${W} ${H}" preserveAspectRatio="none" style="width:100%;height:220px;display:block">
        ${bands}
        <g style="stroke:var(--border)" stroke-width="1">${grid}<line x1="0" x2="${W}" y1="${H - 1}" y2="${H - 1}"/></g>
        <path d="${area()}" style="fill:var(--dl);fill-opacity:.12"/>
        <path d="${path('rx')}" fill="none" style="stroke:var(--dl)" stroke-width="2" vector-effect="non-scaling-stroke"/>
        <path d="${path('tx')}" fill="none" style="stroke:var(--ul)" stroke-width="2" vector-effect="non-scaling-stroke"/>
        <line id="hover-line" x1="0" x2="0" y1="0" y2="${H}" style="stroke:var(--text-muted)" stroke-width="1" vector-effect="non-scaling-stroke" visibility="hidden"/>
      </svg>
      <div class="tiny mono" style="position:absolute;top:2px;left:4px">${esc(rateStr(top / 1.12))}</div>
      <div id="hover-tip" class="tip" hidden></div>
    </div>
    <div class="mono tiny" style="display:flex;justify-content:space-between;margin-top:6px">${ticks.join('')}</div>
    <div class="note">Peak in this range: ${esc(rateStr(peakRx))} down · ${esc(rateStr(peakTx))} up${long ? ' · each point is ' + Math.round(step / 60) + ' min' : ''}</div>`;
  if (ui.hover != null) showHover(ui.hover);
}

// Hover: nearest bucket to the pointer, with its time and values.
function showHover(frac) {
  const box = document.querySelector('.chart-box');
  if (!box || !hist || !hist.points.length) return;
  const t = hist.from + frac * (hist.to - hist.from);
  let best = null;
  for (const p of hist.points) if (!best || Math.abs(p.t - t) < Math.abs(best.t - t)) best = p;
  if (!best || Math.abs(best.t - t) > hist.step * 3) return hideHover(false);
  const W = 900, step = hist.step;
  const xv = ((best.t + step / 2 - hist.from) / (hist.to - hist.from)) * W;
  const line = document.getElementById('hover-line'), tip = document.getElementById('hover-tip');
  line.setAttribute('x1', xv); line.setAttribute('x2', xv); line.setAttribute('visibility', 'visible');
  const when = step > 60
    ? new Date(best.t * 1000).toLocaleString([], { weekday: 'short', hour: '2-digit', minute: '2-digit' }) + '–' + hhmm((best.t + step) * 1000)
    : new Date(best.t * 1000).toLocaleString([], { weekday: 'short', hour: '2-digit', minute: '2-digit' });
  tip.innerHTML = `<div class="tiny">${esc(when)}${best.lte ? ' · <span style="color:var(--red)">on LTE</span>' : ''}</div>
    <div><span style="color:var(--dl)">↓</span> <span class="mono">${esc(rateStr(best.rx))}</span>${step > 60 && best.rxMax > best.rx * 1.2 ? ` <span class="tiny">peak ${esc(rateStr(best.rxMax))}</span>` : ''}</div>
    <div><span style="color:var(--ul)">↑</span> <span class="mono">${esc(rateStr(best.tx))}</span>${step > 60 && best.txMax > best.tx * 1.2 ? ` <span class="tiny">peak ${esc(rateStr(best.txMax))}</span>` : ''}</div>`;
  tip.hidden = false;
  const bw = box.clientWidth, px = (xv / W) * bw;
  tip.style.left = Math.min(Math.max(0, px + 12), bw - tip.offsetWidth) + 'px';
  if (px + 12 + tip.offsetWidth > bw) tip.style.left = Math.max(0, px - tip.offsetWidth - 12) + 'px';
}
function hideHover(clear = true) {
  if (clear) ui.hover = null;
  const line = document.getElementById('hover-line'), tip = document.getElementById('hover-tip');
  if (line) line.setAttribute('visibility', 'hidden');
  if (tip) tip.hidden = true;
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
          ${top.map((cl) => `<tr><td>${esc(cl.name)}</td><td>${hasBytes ? chip(cl.network) : esc(cl.via || (cl.wired ? 'Wired' : 'Wi-Fi'))}</td><td class="r mono">${hasBytes ? bytes(cl.bytes) : dur(cl.uptime)}</td></tr>`).join('') || '<tr><td colspan="3" class="muted">No clients</td></tr>'}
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
          <td><div style="font-weight:500">${esc(c.name)}</div><div class="sub2">${esc(c.mac)}</div></td>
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
          <td>${esc(a.signature)}</td><td class="mono">${esc(a.source)}${a.country ? ` <span class="muted">${esc(a.country)}</span>` : ''}</td><td class="mono">${esc(a.dest)}</td>
          <td class="r" style="color:${/block|drop/i.test(a.action) ? 'var(--green)' : 'var(--muted)'}">${esc(a.action)}</td></tr>`).join('')}</tbody></table></div>
      ${snap.alerts.length > ui.alerts ? `<div style="padding-top:12px"><button class="btn" id="more-alerts">Show ${Math.min(25, snap.alerts.length - ui.alerts)} more</button> <span class="note">of the latest ${snap.alerts.length}</span></div>` : ''}`}
    </section>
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
    <div class="card-head"><div style="display:flex;align-items:center;gap:10px"><h2>Mobile backup${l.operator ? ' · ' + esc(l.operator) : ''}</h2>${bars}</div>
      <span class="chip" style="background:${status[1]};color:${status[2]}">${status[0]}</span></div>
    <div class="note" style="margin:-4px 0 14px">${[l.name || l.model, l.mode, l.band && 'band ' + l.band, l.ip].filter((v, i, a) => v && a.findIndex((x) => String(x).toLowerCase() === String(v).toLowerCase()) === i).map(esc).join(' · ')}</div>
    ${metrics ? `<div class="grid g-tiles">${metrics}</div>` : '<div class="muted" style="font-size:13px">The console reports no signal values for this device.</div>'}
  </section>`;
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

const TITLES = { overview: 'Overview', clients: 'Clients', devices: 'Devices', device: 'Devices', networks: 'Networks', security: 'Traffic & security' };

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
  try {
    html = problems() + (views[ui.view] || views.overview)();
  } catch (err) {
    console.error(err);
    html = `<div class="head"><h1>Something went wrong</h1></div><div class="unavailable">This screen couldn't be drawn: ${esc(err.message)}. The raw data is at <a href="api/snapshot">api/snapshot</a>.</div>`;
  }
  $('#view').innerHTML = html;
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
  const navView = ui.view === 'device' ? 'devices' : ui.view;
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
  if (v === 'devices' && m[2]) {
    ui.hlPort = null;
    ui.view = 'device';
    ui.deviceId = decodeURIComponent(m[2]);
  } else {
    ui.view = views[v] && v !== 'device' ? v : 'overview';
  }
  const dev = ui.view === 'device' && snap ? (snap.devices || []).find((d) => d.id === ui.deviceId) : null;
  $('#crumb').textContent = ui.view === 'device' ? 'Devices › ' + (dev ? dev.name : 'Device') : TITLES[ui.view];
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
});

$('#view').addEventListener('pointermove', (e) => {
  const box = e.target.closest && e.target.closest('.chart-box');
  if (!box) { if (ui.hover != null) hideHover(); return; }
  const r = box.getBoundingClientRect();
  ui.hover = Math.min(1, Math.max(0, (e.clientX - r.left) / r.width));
  showHover(ui.hover);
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
