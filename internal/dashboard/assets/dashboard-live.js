// Cirak dashboard: the live map on Home (D245). Polls /api/state/live through the core; DOM calls only (no markup from data, no inline style). Without it Home is the list of today.
(function () {
  'use strict';
  var D = window.cirakDash, doc = document, root = doc.getElementById('live'), svg = doc.getElementById('live-svg');
  if (!D || !root || !svg) { return; }
  var W = {}, A = [], more = 0, extra = 0, key = '', recs = [], lastOk = Date.now(), raf = 0, MAX = 12;
  try { W = JSON.parse(doc.getElementById('live-words').textContent); } catch (x) { return; }
  var still = !!(window.matchMedia && window.matchMedia('(prefers-reduced-motion: reduce)').matches);
  var VK = 'cirak-live-view', mode = 'map'; // D247: one key, two words, try/catch
  try { var kept = window.localStorage.getItem(VK); if (kept === 'list') { mode = 'list'; } else if (kept !== null && kept !== 'map') { window.localStorage.removeItem(VK); } } catch (x) { mode = 'map'; }
  var NS = svg.namespaceURI, SIN = Math.sin, COS = Math.cos, PI = Math.PI;
  function t(k, a) { var s = W[k] || k; return a === undefined ? s : s.replace('{0}', function () { return a; }); }
  function g(id) { return doc.getElementById(id); }
  function n(tag, at, p) {
    var e = doc.createElementNS(NS, tag), k;
    if (tag === 'text') { e.setAttribute('text-anchor', 'middle'); e.setAttribute('aria-hidden', 'true'); } // every text on the map: centred, not read twice
    for (k in at) { e.setAttribute(k, at[k]); }
    if (p) { p.appendChild(e); }
    return e;
  }
  function on(a) { return a.state === 'working' || a.waiting; }
  function pt(r, d) { return [180 + r * SIN(d * PI / 180), 172 - r * COS(d * PI / 180)]; }
  function who(a) { return a.agent.charAt(0).toUpperCase() + a.agent.slice(1); }
  function sw(s) {
    var k = s.kind === 'test' && s.failed ? 'test.failed' : s.kind;
    return s.name && (k === 'read' || k === 'write') ? t('step.' + k + '.n', s.name) : t('step.' + k);
  }
  function step(a) { return a.current ? sw(a.current) : ''; }
  function said(a) {
    if (a.waiting) { return t('state.waiting'); }
    if (a.state === 'working') { return step(a) || t('state.working'); }
    return a.end ? t('end.' + a.end.kind) : t('state.' + a.state);
  }
  var G = {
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
      var tx = n('text', { 'font-size': '10', fill: 'var(--text-muted)' }, svg), tp = n('textPath', { href: '#lp' + j, startOffset: '50%' }, tx);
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
      else { n('text', { x: xy[0], y: xy[1] + 6, 'font-size': '16', 'font-weight': '700', fill: 'var(--text)' }, r.link).textContent = r.a.letter || '?'; }
      r.ring = n('circle', { cx: xy[0], cy: xy[1], r: 25, fill: 'none', stroke: 'var(--primary)', 'stroke-width': '3', 'stroke-linecap': 'round', 'stroke-dasharray': '42 115' }, r.link);
      r.bg = n('circle', { cx: xy[0] + 17, cy: xy[1] + (up ? 20 : -18), r: 8, fill: 'var(--attention)' }, r.link);
      r.bang = n('text', { x: xy[0] + 17, y: xy[1] + (up ? 25 : -13), 'font-size': '13', 'font-weight': '700', fill: 'var(--on-attention)' }, r.link);
      r.nm = n('text', { x: xy[0], y: up ? xy[1] - 28 : xy[1] + 34, 'font-size': '10.5', 'font-weight': '600', fill: 'var(--text)' }, svg);
      r.jb = n('text', { x: xy[0], y: up ? xy[1] - 39 : xy[1] + 45, 'font-size': '9.5', fill: 'var(--text-muted)' }, svg);
    });
    recs.ctr = n('circle', { cx: 180, cy: 172, r: 43, fill: 'var(--bg)', 'stroke-width': '3' }, svg);
    recs.num = n('text', { x: 180, y: 174, 'font-size': '26', 'font-weight': '700', fill: 'var(--text)' }, svg);
    recs.cap = n('text', { x: 180, y: 190, 'font-size': '9', fill: 'var(--text-muted)' }, svg);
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
    var ml = g('live-more'); ml.hidden = !more; setText(ml, more ? t('map.more.line', more) : '');
    recs.ctr.setAttribute('stroke', k ? 'var(--primary)' : 'var(--hairline)');
    svg.setAttribute('aria-label', t('map.aria'));
  }
  function frame(now) {
    recs.forEach(function (r) {
      var a = r.a, c = a.state === 'working' && a.current, kind = c ? c.kind : '', bad = !!(c && c.failed);
      r.net.setAttribute('d', ''); r.g.setAttribute('transform', 'scale(0)');
      if (!c) { return; }
      if (r.kind !== kind || r.bad !== bad) { glyph(r, kind, bad); }
      var inward = !!IN[kind], p0 = pt(46, r.d), p1 = pt(r.r - 27, r.d), age = still ? PER[kind] * 0.5 : now, q = (age / PER[kind]) % 1, e = still ? 0.5 : q, f = inward ? e : 1 - e;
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
  function busy() { return A.some(function (a) { return a.state === 'working'; }) ? 2000 : 30000; }
  function loop(now) { raf = 0; frame(now); if (!doc.hidden && !still && busy() === 2000) { raf = window.requestAnimationFrame(loop); } }
  // Rows are kept by key between answers (#3058): same element, only changed words and attributes change.
  function setText(e, v) { if (e.textContent !== v) { e.textContent = v; } }
  function setAttr(e, k, v) { if (e.getAttribute(k) !== v) { e.setAttribute(k, v); } }
  function setCls(e, v) { if (e.className !== v) { e.className = v; } }
  function keep(ul, recs, items, keyOf, make, fill) {
    var dup = {}, ks = items.map(function (it) { var k = keyOf(it); dup[k] = (dup[k] || 0) + 1; return k + '#' + dup[k]; });
    // the rows that left go first: a row that stays is never moved (a browser drops its focus)
    Object.keys(recs).forEach(function (k) { if (ks.indexOf(k) < 0) { if (recs[k].li.parentNode === ul) { ul.removeChild(recs[k].li); } delete recs[k]; } });
    items.forEach(function (it, i) {
      var r = recs[ks[i]] || (recs[ks[i]] = make()), cur;
      fill(r, it);
      cur = ul.children[i];
      if (cur !== r.li) { ul.insertBefore(r.li, cur || null); }
    });
  }
  var NR = {}, FR = {};
  function akey(a) { return a.project + '/' + a.workspace + '/' + a.agent; }
  function makeRow() {
    var r = { li: D.el('li'), l: D.el('a', '', 'hrow'), tx: D.el('span', '', 'hrow-text'), nm: D.el('span', '', 'hrow-name'), jb: D.el('span', '', 'label'), st: D.el('span', '', 'label'), tm: D.el('span', '', 'label'), f: null, fk: '' };
    r.tx.appendChild(r.nm); r.tx.appendChild(r.jb); r.tx.appendChild(r.st); r.l.appendChild(r.tx); r.l.appendChild(r.tm); r.li.appendChild(r.l);
    return r;
  }
  function fillRow(r, a) {
    setAttr(r.l, 'href', a.href);
    var fk = a.face ? 'i' + a.face : 'l' + (a.letter || '?');
    if (r.fk !== fk) {
      if (r.f) { r.l.removeChild(r.f); }
      if (a.face) { r.f = D.el('img', '', 'face'); r.f.setAttribute('src', a.face); r.f.setAttribute('alt', ''); r.f.setAttribute('width', '40'); r.f.setAttribute('height', '40'); }
      else { r.f = D.el('span', a.letter || '?', 'face face--letter'); }
      r.l.insertBefore(r.f, r.l.firstChild); r.fk = fk;
    }
    setText(r.nm, who(a)); setText(r.jb, a.project + (a.short_job ? ' / ' + a.short_job : ''));
    setText(r.st, said(a) + (a.since && a.state === 'working' ? ' \u00b7 ' + D.rel(a.since) : '')); setCls(r.st, a.waiting ? 'chip chip--warn' : 'label');
    var tm = [a.tool === 'claudecode' ? 'Claude Code' : a.tool, a.model].filter(Boolean).join(' \u00b7 ');
    setText(r.tm, tm); r.tm.hidden = !tm;
  }
  function makeStep() {
    var r = { li: D.el('li'), tm: D.el('time', '', 'label'), sp: D.el('span', '', '') };
    r.li.appendChild(r.tm); r.li.appendChild(r.sp); return r;
  }
  function lists() {
    var all = mode === 'list' || !A.some(on), rows = A.filter(function (a) { return all || on(a); }), ev = [];
    keep(g('live-now'), NR, rows, akey, makeRow, fillRow);
    setText(g('live-nowh'), all ? t('list.all') : t('list.now'));
    A.forEach(function (a) { a.steps.forEach(function (s) { ev.push({ a: a, s: s }); }); });
    ev.sort(function (x, y) { return y.s.at < x.s.at ? -1 : y.s.at > x.s.at ? 1 : 0; });
    keep(g('live-feed'), FR, ev.slice(0, 9), function (e) { return akey(e.a) + '|' + e.s.at + '|' + e.s.kind + '|' + (e.s.name || ''); }, makeStep, function (r, e) {
      setCls(r.li, e.s.failed ? 'live-bad' : ''); setText(r.tm, D.rel(e.s.at)); setText(r.sp, ' ' + who(e.a) + ' ' + sw(e.s));
    });
    g('live-latest').hidden = !ev.length;
  }
  function fits(c, p) { return c <= MAX && c * 26 <= 360 - 20 * p; }
  function pick() {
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
    if (cur !== busy()) { go(); }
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
  function go() { cur = busy(); D.poll({ base: cur, url: '/api/state/live', render: render }); }
  var cur = 0;
  go();
}());
