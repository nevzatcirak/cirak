// Cirak dashboard: the live map on Home (D245). Asks /api/state/live through the core's poll (2 s while an agent works, 30 s while none does, nothing while the tab is hidden) and draws it with DOM calls:
// no markup from data, no inline style, textContent and setAttribute only. The drawing is kept between answers: only what changed is changed. Without this script the page is the list of today.
(function () {
  'use strict';
  var D = window.cirakDash, doc = document, root = doc.getElementById('live'), svg = doc.getElementById('live-svg');
  if (!D || !root || !svg) { return; }
  var W = {}, A = [], more = 0, extra = 0, key = '', recs = [], lastOk = Date.now(), raf = 0, MAX = 12;
  try { W = JSON.parse(doc.getElementById('live-words').textContent); } catch (x) { return; }
  var still = !!(window.matchMedia && window.matchMedia('(prefers-reduced-motion: reduce)').matches);
  var VK = 'cirak-live-view', mode = 'map'; // D247: the choice of Map or List is kept in the browser: one key, two words, every use in try/catch
  try { var kept = window.localStorage.getItem(VK); if (kept === 'list') { mode = 'list'; } else if (kept !== null && kept !== 'map') { window.localStorage.removeItem(VK); } } catch (x) { mode = 'map'; }
  var NS = svg.namespaceURI, SIN = Math.sin, COS = Math.cos, PI = Math.PI;
  function t(k, a) { var s = W[k] || k; return a === undefined ? s : s.replace('{0}', a); }
  function g(id) { return doc.getElementById(id); }
  function n(tag, at, p) {
    var e = doc.createElementNS(NS, tag), k;
    for (k in at) { e.setAttribute(k, at[k]); }
    if (p) { p.appendChild(e); }
    return e;
  }
  function on(a) { return a.state === 'working' || a.waiting; }
  function pt(r, d) { return [180 + r * SIN(d * PI / 180), 172 - r * COS(d * PI / 180)]; }
  function who(a) { return a.agent.charAt(0).toUpperCase() + a.agent.slice(1); }
  function sw(s) { // a step in words: its kind, a failed test, and a file's name only for the two kinds that have one
    var k = s.kind === 'test' && s.failed ? 'test.failed' : s.kind;
    return s.name && (k === 'read' || k === 'write') ? t('step.' + k + '.n', s.name) : t('step.' + k);
  }
  function step(a) { return a.current ? sw(a.current) : ''; }
  function said(a) {
    if (a.waiting) { return t('state.waiting'); }
    if (a.state === 'working') { return step(a) || t('state.working'); }
    return a.end ? t('end.' + a.end.kind) : t('state.' + a.state);
  }
  var G = { // the shapes that move; the direction is the table of the design
    read: ['M-5-7h6l4 4V7H-5z'], write: ['M-5-7h6l4 4V7H-5z'], command: ['M-8-5h16v10H-8z', 'M-5-2l3 2-3 2M0 3h4'], test: ['M-6 0l4 4 8-8'], git: ['M-5 0a5 5 0 1 0 10 0a5 5 0 1 0-10 0'],
    message: ['M-7-6H7V3H0L-4 7V3H-7z'], think: ['M-4 0a4 4 0 1 0 8 0a4 4 0 1 0-8 0'], helper: ['M-4 0a4 4 0 1 0 8 0a4 4 0 1 0-8 0'], net: []
  };
  var IN = { read: 1, test: 1, net: 1, message: 1 }, PER = { read: 1500, write: 1500, command: 1100, test: 1500, git: 2100, message: 1300, think: 1800, helper: 1500, net: 1000 };
  function glyph(r, kind, bad) {
    while (r.g.firstChild) { r.g.removeChild(r.g.firstChild); }
    r.kind = kind; r.bad = bad;
    var ps = bad ? ['M-6-6l12 12M6-6l-12 12'] : G[kind] || [];
    ps.forEach(function (d) { n('path', { d: d, fill: kind === 'git' || bad ? 'none' : 'var(--primary)', stroke: bad ? 'var(--error)' : 'var(--primary)', 'stroke-width': '2', 'stroke-linecap': 'round', 'stroke-linejoin': 'round' }, r.g); });
  }
  function build() {
    while (svg.firstChild) { svg.removeChild(svg.firstChild); }
    var P = [], GAP = 20, N = recs.length, st = (360 - GAP * Math.max(1, new Set(recs.map(function (r) { return r.a.project; })).size)) / Math.max(1, N), d = -st - 6, last = null;
    recs.forEach(function (r) {
      if (r.a.project !== last) { if (last !== null) { d += GAP; } last = r.a.project; P.push({ name: last, from: d + st / 2 - 6, to: 0 }); }
      r.d = d + st / 2; P[P.length - 1].to = r.d + st / 2 - 6; d += st;
      r.r = COS(r.d * PI / 180) < -0.5 ? 103 : 114;
    });
    P.forEach(function (p, j) {
      var a = pt(174, p.from), b = pt(174, p.to), big = p.to - p.from > 180 ? 1 : 0;
      p.on = recs.some(function (r) { return r.a.project === p.name && on(r.a); });
      n('path', { d: 'M' + a[0] + ' ' + a[1] + 'A174 174 0 ' + big + ' 1 ' + b[0] + ' ' + b[1], fill: 'none', stroke: p.on ? 'var(--primary)' : 'var(--hairline)', 'stroke-width': '2.5', 'stroke-linecap': 'round' }, svg);
      var low = ((p.from + p.to) / 2 % 360 + 360) % 360, lw = low > 95 && low < 265, rr = lw ? 190 : 181, u = pt(rr, lw ? p.to : p.from), v = pt(rr, lw ? p.from : p.to);
      n('path', { id: 'lp' + j, d: 'M' + u[0] + ' ' + u[1] + 'A' + rr + ' ' + rr + ' 0 ' + big + ' ' + (lw ? 0 : 1) + ' ' + v[0] + ' ' + v[1], fill: 'none' }, svg);
      var tx = n('text', { 'font-size': '10', fill: 'var(--text-muted)', 'text-anchor': 'middle', 'aria-hidden': 'true' }, svg), tp = n('textPath', { href: '#lp' + j, startOffset: '50%' }, tx);
      tp.textContent = p.name;
    });
    recs.forEach(function (r, j) {
      var xy = pt(r.r, r.d), c = pt(44, r.d), up = COS(r.d * PI / 180) > 0.2, id = 'lc' + j;
      r.x = xy[0]; r.y = xy[1]; r.c = c;
      r.line = n('line', { x1: c[0], y1: c[1], x2: xy[0], y2: xy[1], stroke: 'var(--hairline)' }, svg);
      r.dots = n('g', {}, svg); r.g = n('g', {}, r.dots); r.net = n('path', { fill: 'none', 'stroke-width': '3', 'stroke-linecap': 'round' }, r.dots);
      r.link = n('a', { href: '/' }, svg); r.link.setAttribute('role', 'link');
      var cp = n('clipPath', { id: id }, r.link); n('circle', { cx: xy[0], cy: xy[1], r: 21 }, cp);
      r.face = n('circle', { cx: xy[0], cy: xy[1], r: 21, fill: 'var(--surface-low)', stroke: 'var(--hairline)', 'stroke-width': '2' }, r.link);
      if (r.a.face) { n('image', { href: r.a.face, x: xy[0] - 21, y: xy[1] - 21, width: 42, height: 42, 'clip-path': 'url(#' + id + ')' }, r.link); }
      else { n('text', { x: xy[0], y: xy[1] + 6, 'font-size': '16', 'font-weight': '700', fill: 'var(--text)', 'text-anchor': 'middle', 'aria-hidden': 'true' }, r.link).textContent = r.a.letter || '?'; }
      r.ring = n('circle', { cx: xy[0], cy: xy[1], r: 25, fill: 'none', stroke: 'var(--primary)', 'stroke-width': '3', 'stroke-linecap': 'round', 'stroke-dasharray': '42 115' }, r.link);
      r.bg = n('circle', { cx: xy[0] + 17, cy: xy[1] + (up ? 20 : -18), r: 8, fill: 'var(--attention)' }, r.link);
      r.bang = n('text', { x: xy[0] + 17, y: xy[1] + (up ? 25 : -13), 'font-size': '13', 'font-weight': '700', fill: 'var(--on-attention)', 'text-anchor': 'middle', 'aria-hidden': 'true' }, r.link);
      r.nm = n('text', { x: xy[0], y: up ? xy[1] - 28 : xy[1] + 34, 'font-size': '10.5', 'font-weight': '600', fill: 'var(--text)', 'text-anchor': 'middle', 'aria-hidden': 'true' }, svg);
      r.jb = n('text', { x: xy[0], y: up ? xy[1] - 39 : xy[1] + 45, 'font-size': '9.5', fill: 'var(--text-muted)', 'text-anchor': 'middle', 'aria-hidden': 'true' }, svg);
    });
    recs.ctr = n('circle', { cx: 180, cy: 172, r: 43, fill: 'var(--bg)', 'stroke-width': '3' }, svg);
    recs.num = n('text', { x: 180, y: 174, 'font-size': '26', 'font-weight': '700', fill: 'var(--text)', 'text-anchor': 'middle', 'aria-hidden': 'true' }, svg);
    recs.cap = n('text', { x: 180, y: 190, 'font-size': '9', fill: 'var(--text-muted)', 'text-anchor': 'middle', 'aria-hidden': 'true' }, svg);
  }
  function paint() {
    var k = 0;
    recs.forEach(function (r) {
      var a = r.a, w = a.state === 'working', yel = a.waiting;
      r.line.setAttribute('stroke-width', w ? '2.5' : '1.5');
      r.face.setAttribute('stroke', yel ? 'var(--attention)' : 'var(--hairline)');
      r.ring.setAttribute('visibility', w && !still ? 'visible' : 'hidden');
      r.link.setAttribute('href', a.href); r.link.setAttribute('opacity', on(a) ? '1' : '0.6');
      r.link.setAttribute('aria-label', [who(a), a.project, said(a)].join(', '));
      r.bang.textContent = yel ? '!' : ''; r.bg.setAttribute('visibility', yel ? 'visible' : 'hidden');
      r.nm.textContent = who(a); r.jb.textContent = a.short_job || '';
      if (w) { k++; }
    });
    recs.num.textContent = String(k);
    recs.cap.textContent = more ? t('map.more', more) : t('map.work');
    recs.ctr.setAttribute('stroke', k ? 'var(--primary)' : 'var(--hairline)');
    svg.setAttribute('aria-label', t('map.aria'));
  }
  function frame(now) {
    recs.forEach(function (r) {
      var a = r.a, c = a.state === 'working' && a.current, kind = c ? c.kind : '', bad = !!(c && c.failed);
      r.net.setAttribute('d', ''); r.g.setAttribute('transform', 'scale(0)');
      if (!c) { return; }
      if (r.kind !== kind || r.bad !== bad) { glyph(r, kind, bad); }
      var inward = !!IN[kind], p0 = pt(46, r.d), p1 = pt(r.r - 27, r.d), age = still ? PER[kind] * 0.5 : now, q = (age / PER[kind]) % 1, e = still ? 0.5 : q, f = inward ? e : 1 - e; // towards the agent runs from the middle out to its face, away from it runs back to the middle
      var x = p0[0] + (p1[0] - p0[0]) * f, y = p0[1] + (p1[1] - p0[1]) * f, z = Math.min(1, Math.min(q, 1 - q) * 6);
      if (kind === 'net') {
        var d = '', u, w, rad = r.d * PI / 180, ph = still ? 0 : now / 1000 * 9 * (inward ? 1 : -1);
        for (u = 0; u <= 24; u++) { var s = u / 24, wv = SIN(s * PI) * 5 * SIN(s * 13 + ph), pp = pt(46 + (r.r - 73) * s, r.d); d += (u ? 'L' : 'M') + (pp[0] + SIN(rad) * wv).toFixed(1) + ' ' + (pp[1] - COS(rad) * wv).toFixed(1); }
        r.net.setAttribute('d', d); r.net.setAttribute('stroke', 'var(--primary)'); return;
      }
      r.g.setAttribute('transform', 'translate(' + x.toFixed(1) + ' ' + y.toFixed(1) + ') scale(' + (kind === 'think' ? 0.5 + z : still ? 1 : 0.4 + z * 0.8).toFixed(2) + ')');
      if (!still) { r.ring.setAttribute('transform', 'rotate(' + ((now / 1500 * 360) % 360).toFixed(0) + ' ' + r.x.toFixed(1) + ' ' + r.y.toFixed(1) + ')'); }
    });
  }
  function loop(now) { raf = 0; frame(now); if (!doc.hidden && !still && A.some(function (a) { return a.state === 'working'; })) { raf = window.requestAnimationFrame(loop); } }
  function row(a, feed) {
    var li = D.el('li'), l = D.el('a', '', 'hrow'), tx = D.el('span', '', 'hrow-text');
    l.setAttribute('href', a.href);
    if (a.face) { var im = D.el('img', '', 'face'); im.setAttribute('src', a.face); im.setAttribute('alt', ''); im.setAttribute('width', '40'); im.setAttribute('height', '40'); l.appendChild(im); }
    else { l.appendChild(D.el('span', a.letter || '?', 'face face--letter')); }
    tx.appendChild(D.el('span', who(a), 'hrow-name')); tx.appendChild(D.el('span', a.project + (a.short_job ? ' / ' + a.short_job : ''), 'label'));
    tx.appendChild(D.el('span', said(a) + (a.since && a.state === 'working' ? ' · ' + D.rel(a.since) : ''), a.waiting ? 'chip chip--warn' : 'label'));
    var tm = [a.tool === 'claudecode' ? 'Claude Code' : a.tool, a.model].filter(Boolean).join(' · ');
    l.appendChild(tx); if (tm) { l.appendChild(D.el('span', tm, 'label')); }
    li.appendChild(l); return li;
  }
  function lists() {
    var now = g('live-now'), fd = g('live-feed'), all = mode === 'list' || !A.some(on), rows = A.filter(function (a) { return all || on(a); }), ev = [];
    D.clear(now); rows.forEach(function (a) { now.appendChild(row(a)); });
    g('live-nowh').textContent = all ? t('list.all') : t('list.now');
    A.forEach(function (a) { a.steps.forEach(function (s) { ev.push({ a: a, s: s }); }); });
    ev.sort(function (x, y) { return y.s.at < x.s.at ? -1 : y.s.at > x.s.at ? 1 : 0; });
    D.clear(fd);
    ev.slice(0, 9).forEach(function (e) {
      var li = D.el('li', '', e.s.failed ? 'live-bad' : '');
      li.appendChild(D.el('time', D.rel(e.s.at), 'label')); li.appendChild(D.el('span', ' ' + who(e.a) + ' ' + sw(e.s), ''));
      fd.appendChild(li);
    });
    g('live-latest').hidden = !ev.length;
  }
  function fits(c, p) { return c <= MAX && c * 26 <= 360 - 20 * p; } // 26 degrees of the ring for each face, 20 for the gap between projects: the names then do not cover each other
  function pick() { // who the map draws: all of them when they fit, else those who work or wait while they fit (the rest is counted), grouped by project
    var ps = [], show = [];
    A.forEach(function (a) { if (ps.indexOf(a.project) < 0) { ps.push(a.project); } });
    var all = fits(A.length, ps.length);
    ps = [];
    (all ? A : A.filter(on)).forEach(function (a) {
      var q = ps.indexOf(a.project) < 0 ? ps.length + 1 : ps.length;
      if (!fits(show.length + 1, q)) { return; }
      if (q > ps.length) { ps.push(a.project); }
      show.push(a);
    });
    more = A.length - show.length + extra;
    return show.sort(function (a, b) { return ps.indexOf(a.project) - ps.indexOf(b.project); });
  }
  function render(m) {
    A = (m && m.agents) || []; extra = (m && m.more) || 0; lastOk = Date.now();
    root.hidden = !A.length; if (!A.length) { return; }
    var map = mode === 'map' && A.some(on), show = pick();
    svg.setAttribute('display', map ? 'inline' : 'none'); g('live-map').hidden = !map;
    g('live-vm').setAttribute('aria-pressed', mode === 'map' ? 'true' : 'false'); g('live-vl').setAttribute('aria-pressed', mode === 'list' ? 'true' : 'false');
    var k = show.map(function (a) { return a.project + '/' + a.workspace + '/' + a.agent + (a.face || a.letter); }).join('|');
    if (k !== key) { key = k; recs = show.map(function (a) { return { a: a }; }); build(); }
    else { show.forEach(function (a, i) { recs[i].a = a; }); }
    paint(); lists(); g('live-age').hidden = true;
    if (!still) { if (!raf && !doc.hidden) { raf = window.requestAnimationFrame(loop); } } else { frame(0); }
    if (cur !== (A.some(function (a) { return a.state === 'working'; }) ? 2000 : 30000)) { go(); } // the interval follows what is shown: 2 s while an agent works, 30 s while none does
  }
  function setMode(m) { mode = m; try { window.localStorage.setItem(VK, m); } catch (x) { mode = m; } render({ agents: A, more: extra }); }
  g('live-vm').addEventListener('click', function () { setMode('map'); });
  g('live-vl').addEventListener('click', function () { setMode('list'); });
  function age() {
    var s = (Date.now() - lastOk) / 1000, e = g('live-age');
    if (s > 12) { e.textContent = t('old', D.rel(new Date(lastOk).toISOString())); e.hidden = false; }
    setTimeout(age, 5000);
  }
  age();
  doc.addEventListener('visibilitychange', function () { if (!doc.hidden && !raf && !still) { raf = window.requestAnimationFrame(loop); } });
  function go() { cur = A.some(function (a) { return a.state === 'working'; }) ? 2000 : 30000; D.poll({ base: cur, url: '/api/state/live', render: render }); }
  var cur = 0;
  go();
}());
