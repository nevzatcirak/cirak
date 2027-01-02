// Cirak dashboard: Home's live map (D245), and the drawing of an agent's own (cirakLive).
(function () {
  'use strict';
  var D = window.cirakDash, doc = document, root = g('live'), svg = g('live-svg'), any = svg || g('al-svg');
  if (!D || !any) { return; }
  var W = {}, A = [], more = 0, extra = 0, key = '', recs = [], lastOk = Date.now(), raf = 0;
  try { W = JSON.parse(g('live-words').textContent); } catch (x) { return; }
  var still = !!(window.matchMedia && window.matchMedia('(prefers-reduced-motion: reduce)').matches);
  var PR = 'var(--primary)', BG = 'var(--bg)', TX = 'var(--text)', MU = 'var(--text-muted)', HL = 'var(--hairline)', AT = 'var(--attention)', ER = 'var(--error)', OP = 'var(--on-primary)';
  var K = { sw: 'stroke-width', fs: 'font-size', fw: 'font-weight', po: 'paint-order', lc: 'stroke-linecap', lj: 'stroke-linejoin', da: 'stroke-dasharray' };
  var NS = any.namespaceURI, SIN = Math.sin, COS = Math.cos, PI = Math.PI;
  function t(k, a) { var s = W[k] || k; return a === undefined ? s : s.replace('{0}', function () { return a; }); }
  function g(id) { return doc.getElementById(id); }
  function n(tag, at, p) {
    var e = doc.createElementNS(NS, tag), k;
    if (tag === 'text') { e.setAttribute('text-anchor', 'middle'); e.setAttribute('aria-hidden', 'true'); }
    for (k in at) { e.setAttribute(K[k] || k, at[k]); }
    if (p) { p.appendChild(e); }
    return e;
  }
  function on(a) { return a.kind === 'works' || a.kind === 'waits'; }
  function pt(r, d) { return [180 + r * SIN(d * PI / 180), 172 - r * COS(d * PI / 180)]; }
  function who(a) { return a.agent.charAt(0).toUpperCase() + a.agent.slice(1); }
  function sw(s, past) {
    var k = s.kind === 'test' && s.failed ? 'test.failed' : s.kind, p = past ? 'past.' : 'step.';
    return s.name && (k === 'read' || k === 'write') ? t(p + k + '.n', s.name) : t(p + k);
  }
  function step(a) { return a.current ? sw(a.current) : ''; }
  function said(a) {
    if (a.kind === 'waits') { return t('state.waiting'); }
    if (a.kind === 'works') { return step(a) || t('state.working'); }
    return a.end ? t('end.' + a.end.kind) : t('state.' + a.state);
  }
  function run(a) { return a.kind === 'works'; }
  var R1 = 'M-6.5 0a6.5 6.5 0 1 0 13 0a6.5 6.5 0 1 0-13 0', DOT = [['M-4.5 0a4.5 4.5 0 1 0 9 0a4.5 4.5 0 1 0-9 0', 'F', '', 0]];
  var G = {
    read: [['M-5-7h6l4 4V7H-5z', 'F', 'B', 1.5], ['M-2.5 0h5M-2.5 3h5', '', 'B', 1.2]], command: [['M-9-6h18v12h-18z', 'F', 'B', 1.5], ['M-5.5-2.5l2.5 2.5-2.5 2.5M0 3h4.5', '', 'B', 1.5]],
    test: [[R1, 'F', 'B', 1.5], ['M-3 0l2.2 2.2L3-2', '', 'B', 1.7]], git: [['M-5 0a5 5 0 1 0 10 0a5 5 0 1 0-10 0', 'B', 'F', 3]], message: [['M-7-6H7V3H0L-4 7V3H-7z', 'F', 'B', 1.5]],
    think: DOT, helper: DOT, net: [['M-7 0q2-5 3.5 0t3.5 0t3.5 0', '', 'F', 2.5]]
  }, bad = [[R1, 'E', 'B', 1.5], ['M-2.5-2.5l5 5M2.5-2.5l-5 5', '', 'B', 1.7]];
  G.write = G.read;
  var IN = { read: 1, test: 1, net: 1, message: 1 }, PER = { read: 1500, write: 1500, command: 1100, test: 1500, git: 2100, message: 1300, think: 1800, helper: 1500, net: 1000 };
  var COL = { F: PR, B: BG, E: ER, '': 'none' };
  function glyph(g, kind, isBad, b) {
    while (g.firstChild) { g.removeChild(g.firstChild); }
    (isBad ? bad : G[kind] || []).forEach(function (q) {
      n('path', { d: q[0], fill: b ? (q[1] && !q[2] ? OP : 'none') : COL[q[1]], stroke: b ? OP : COL[q[2]], sw: b ? '2' : q[3], lc: 'round', lj: 'round' }, g);
    });
  }
  window.cirakLive = Object.freeze({ n: n, pt: pt, mv: mv, glyph: glyph, t: t, said: said, sw: sw, on: on, run: run, keep: keep, still: still });
  if (!root || !svg) { return; }
  var VK = 'cirak-live-view', mode = 'map';
  try { var kept = window.localStorage.getItem(VK); if (kept === 'list') { mode = 'list'; } else if (kept !== null && kept !== 'map') { window.localStorage.removeItem(VK); } } catch (x) { mode = 'map'; }
  function build() {
    while (svg.firstChild) { svg.removeChild(svg.firstChild); }
    var P = [], N = recs.length, full = N > 6, GAP = full ? 10 : 20, st = (360 - GAP * Math.max(1, new Set(recs.map(function (r) { return r.a.project; })).size)) / Math.max(1, N), d = -st - 6, last = null;
    recs.forEach(function (r) {
      if (r.a.project !== last) { if (last !== null) { d += GAP; } last = r.a.project; P.push({ name: last, from: d + 4, to: 0 }); }
      r.d = d + st / 2; P[P.length - 1].to = r.d + st / 2 - 4; d += st;
      r.r = COS(r.d * PI / 180) < -0.5 ? 106 : COS(r.d * PI / 180) > 0.75 ? 110 : 118;
    });
    P.forEach(function (p, j) {
      var a = pt(186, p.from), b = pt(186, p.to), big = p.to - p.from > 180 ? 1 : 0;
      p.on = recs.some(function (r) { return r.a.project === p.name && on(r.a); });
      n('path', { d: 'M' + a[0] + ' ' + a[1] + 'A186 186 0 ' + big + ' 1 ' + b[0] + ' ' + b[1], fill: 'none', stroke: p.on ? PR : HL, sw: '2.5', lc: 'round' }, svg);
      var low = ((p.from + p.to) / 2 % 360 + 360) % 360, lw = low > 95 && low < 265, rr = lw ? 200 : 191, u = pt(rr, lw ? p.to : p.from), v = pt(rr, lw ? p.from : p.to);
      n('path', { id: 'lp' + j, d: 'M' + u[0] + ' ' + u[1] + 'A' + rr + ' ' + rr + ' 0 ' + big + ' ' + (lw ? 0 : 1) + ' ' + v[0] + ' ' + v[1], fill: 'none' }, svg);
      var tx = n('text', { fs: '13', fw: '600', fill: p.on ? TX : MU }, svg), tp = n('textPath', { href: '#lp' + j, startOffset: '50%' }, tx);
      // whole, or cut at its end with an ellipsis
      var fit = Math.max(2, Math.floor((p.to - p.from) * PI / 180 * rr / 7.6));
      tp.textContent = p.name.length > fit ? p.name.slice(0, fit - 1) + '…' : p.name;
    });
    recs.forEach(function (r, j) {
      var xy = pt(r.r, r.d), X = xy[0], Y = xy[1], c = pt(44, r.d), up = COS(r.d * PI / 180) > 0.75, id = 'lc' + j, bx = X + (X < 176 ? -17 : 17), by = up ? Y + 17 : Y - 17;
      r.x = X; r.y = Y;
      r.line = n('line', { x1: c[0], y1: c[1], x2: X, y2: Y, stroke: HL }, svg);
      r.dots = n('g', {}, svg); r.g = n('g', {}, r.dots); r.net = n('path', { fill: 'none', sw: '3', lc: 'round' }, r.dots);
      r.link = n('a', { href: '/', role: 'link' }, svg);
      var cp = n('clipPath', { id: id }, r.link); n('circle', { cx: X, cy: Y, r: 21 }, cp);
      r.face = n('circle', { cx: X, cy: Y, r: 21, fill: 'var(--surface-low)', stroke: HL, sw: '2' }, r.link);
      if (r.a.face) { n('image', { href: r.a.face, x: X - 21, y: Y - 21, width: 42, height: 42, 'clip-path': 'url(#' + id + ')' }, r.link); }
      else { n('text', { x: X, y: Y + 6, fs: '16', fw: '700', fill: TX }, r.link).textContent = r.a.letter || '?'; }
      r.ring = n('circle', { cx: X, cy: Y, r: 25, fill: 'none', stroke: PR, sw: '3', lc: 'round', da: '42 115' }, r.link);
      r.bg = n('circle', { cx: X + 17, cy: Y - 17, r: 9, fill: AT }, r.link);
      r.bang = n('text', { x: X + 17, y: Y - 12.5, fs: '13', fw: '700', fill: 'var(--on-attention)' }, r.link);
      r.sg = n('g', { transform: 'translate(' + bx + ' ' + by + ')' }, r.link); n('circle', { r: 11, fill: PR, stroke: BG, sw: '2' }, r.sg); r.bi = n('g', { transform: 'scale(0.75)' }, r.sg);
      r.nm = n('text', { x: X, y: up ? Y - (full ? 30 : 43) : Y + 39, fs: '14.5', fw: '600', fill: TX, po: 'stroke', stroke: BG, sw: '4' }, svg);
      r.jb = n('text', { x: X, y: up ? Y - 28 : Y + 54, fs: '13.5', fill: MU, po: 'stroke', stroke: BG, sw: '4' }, svg);
    });
    recs.ctr = n('circle', { cx: 180, cy: 172, r: 43, fill: BG, sw: '3' }, svg);
    recs.num = n('text', { x: 180, y: 174, fs: '26', fw: '700', fill: TX }, svg);
    recs.cap = n('text', { x: 180, y: 190, fs: '13', fill: MU }, svg);
  }
  function paint() {
    var k = 0;
    recs.forEach(function (r) {
      var a = r.a, w = run(a), yel = a.kind === 'waits';
      r.line.setAttribute('stroke-width', w ? '2.5' : '1.5');
      r.face.setAttribute('stroke', HL);
      r.ring.setAttribute('visibility', (w && !still) || yel ? 'visible' : 'hidden');
      r.ring.setAttribute('stroke', yel ? AT : PR); r.ring.setAttribute('r', yel ? '24.5' : '25');
      r.ring.setAttribute('stroke-dasharray', yel ? 'none' : '42 115');
      r.link.setAttribute('href', a.href); r.link.setAttribute('opacity', on(a) ? '1' : '0.6');
      r.link.setAttribute('aria-label', [who(a), a.project, said(a)].join(', '));
      r.bang.textContent = yel ? '!' : ''; r.bg.setAttribute('visibility', yel ? 'visible' : 'hidden');
      r.nm.textContent = who(a); r.jb.textContent = (recs.length > 6 ? '' : a.short_job || '').replace(/^(.{14}).{2,}$/, '$1…');
      if (w) { k++; }
    });
    recs.num.textContent = String(k);
    recs.cap.textContent = t('map.work');
    var ml = g('live-more'); ml.hidden = !more; setText(ml, more ? t('map.more.line', more) : '');
    recs.ctr.setAttribute('stroke', k ? PR : HL);
    svg.setAttribute('aria-label', t('map.aria'));
  }
  function frame(now) { recs.forEach(function (r) { mv(r, run(r.a) && r.a.current, now); }); }
  function mv(r, c, now) {
    var kind = c ? c.kind : '', bad = !!(c && c.failed);
    r.net.setAttribute('d', ''); r.g.setAttribute('transform', 'scale(0)'); r.sg.setAttribute('visibility', c ? 'visible' : 'hidden');
    if (!c) { return; }
    if (r.kind !== kind || r.bad !== bad) { r.kind = kind; r.bad = bad; glyph(r.g, kind, bad); glyph(r.bi, kind, bad, 1); }
    var inward = !!IN[kind] !== !!r.o, p0 = pt(46, r.d), p1 = pt(r.r - 27, r.d), age = still ? PER[kind] * 0.5 : now, q = (age / PER[kind]) % 1, e = still ? 0.5 : q, f = inward ? e : 1 - e;
    var x = p0[0] + (p1[0] - p0[0]) * f, y = p0[1] + (p1[1] - p0[1]) * f, z = Math.min(1, Math.min(q, 1 - q) * 6);
    if (!still) { r.ring.setAttribute('transform', 'rotate(' + ((now / 1500 * 360) % 360).toFixed(0) + ' ' + r.x.toFixed(1) + ' ' + r.y.toFixed(1) + ')'); }
    if (kind === 'net') {
      var d = '', u, rad = r.d * PI / 180, ph = still ? 0 : now / 1000 * 9 * (inward ? 1 : -1);
      for (u = 0; u <= 24; u++) { var s = u / 24, wv = SIN(s * PI) * 6 * SIN(s * 13 + ph), pp = pt(46 + (r.r - 73) * s, r.d); d += (u ? 'L' : 'M') + (pp[0] + COS(rad) * wv).toFixed(1) + ' ' + (pp[1] + SIN(rad) * wv).toFixed(1); }
      r.net.setAttribute('d', d); r.net.setAttribute('stroke', PR); return;
    }
    r.g.setAttribute('transform', 'translate(' + x.toFixed(1) + ' ' + y.toFixed(1) + ') scale(' + (kind === 'think' ? 0.5 + z : still ? 1.1 : 0.4 + z * 0.9).toFixed(2) + ')');
  }
  function busy() { return A.some(function (a) { return a.kind === 'works'; }) ? 2000 : 30000; }
  function loop(now) { raf = 0; frame(now); if (!doc.hidden && !still && busy() === 2000) { raf = window.requestAnimationFrame(loop); } }
  function setText(e, v) { if (e.textContent !== v) { e.textContent = v; } }
  function setAttr(e, k, v) { if (e.getAttribute(k) !== v) { e.setAttribute(k, v); } }
  function setCls(e, v) { if (e.className !== v) { e.className = v; } }
  function keep(ul, recs, items, keyOf, make, fill) {
    var dup = {}, ks = items.map(function (it) { var k = keyOf(it); dup[k] = (dup[k] || 0) + 1; return k + '#' + dup[k]; });
    // the rows that left go first: a kept row is never moved
    Object.keys(recs).forEach(function (k) { if (ks.indexOf(k) < 0) { if (recs[k].li.parentNode === ul) { ul.removeChild(recs[k].li); } delete recs[k]; } });
    items.forEach(function (it, i) {
      var r = recs[ks[i]] || (recs[ks[i]] = make()), cur;
      fill(r, it);
      cur = ul.children[i];
      if (cur !== r.li) { ul.insertBefore(r.li, cur || null); }
    });
  }
  function fits(c, p) { return c <= 6 || c * 36 <= 360 - 10 * p; }
  function pick() {
    var ps = [], show = [];
    A.forEach(function (a) { if (ps.indexOf(a.project) < 0) { ps.push(a.project); } });
    var all = fits(A.length, ps.length);
    ps = [];
    var pool = all ? A : A.filter(on);
    if (!pool.length) { pool = A; } // nobody works or waits: the map draws whoever fits, never an empty picture
    pool.forEach(function (a) {
      var q = ps.indexOf(a.project) < 0 ? ps.length + 1 : ps.length;
      if (!fits(show.length + 1, q)) { return; }
      if (q > ps.length) { ps.push(a.project); }
      show.push(a);
    });
    more = A.length - show.length + extra;
    return show.sort(function (a, b) { return ps.indexOf(a.project) - ps.indexOf(b.project); });
  }
  // The rows of "Works" are the server's (first answer, no script needed); the answer adds what the server has not: the step the agent does, in the row's second line, and the strip of its steps under it
  // (one mark for each step of the answer, the last one bright; none where there are no steps, and the row says what the server said).
  function cap(s) { return s.charAt(0).toUpperCase() + s.slice(1); }
  function rows() {
    var hm = g('hm'), by = {};
    if (!hm) { return; }
    A.forEach(function (a) { by[a.href] = a; });
    Array.prototype.forEach.call(hm.querySelectorAll('.hrun a.row'), function (el) {
      var a = by[el.getAttribute('href')], w = el.querySelector('.w'), line = el.querySelector('.w small'), st = el.querySelector('.strip'), c = a && a.kind === 'works' && a.steps ? Math.min(a.steps.length, 12) : 0, s;
      if (!w || !line) { return; }
      s = a && a.kind === 'works' ? step(a) : '';
      if (s) { setText(line, cap(s)); }
      if (!c) { if (st) { w.removeChild(st); } return; }
      if (!st) { st = doc.createElement('span'); st.className = 'strip'; st.setAttribute('aria-hidden', 'true'); w.appendChild(st); }
      while (st.children.length > c) { st.removeChild(st.children[st.children.length - 1]); }
      while (st.children.length < c) { st.appendChild(doc.createElement('i')); }
    });
  }
  function render(m) {
    A = (m && m.agents) || []; extra = (m && m.more) || 0; lastOk = Date.now();
    root.hidden = !A.length;
    rows();
    if (!A.length) { return; }
    var map = wide() || mode === 'map', show = pick(), hm = g('hm');
    if (hm) { hm.setAttribute('data-mode', map ? 'map' : 'list'); }
    svg.setAttribute('display', map ? 'inline' : 'none'); g('live-map').hidden = !map;
    g('live-vm').setAttribute('aria-pressed', map ? 'true' : 'false'); g('live-vl').setAttribute('aria-pressed', map ? 'false' : 'true');
    var k = show.map(function (a) { return a.project + '/' + a.workspace + '/' + a.agent + (a.face || a.letter); }).join('|');
    if (k !== key) { key = k; recs = show.map(function (a) { return { a: a }; }); build(); }
    else { show.forEach(function (a, i) { recs[i].a = a; }); }
    paint(); g('live-age').hidden = true;
    if (!still) { if (!raf && !doc.hidden) { raf = window.requestAnimationFrame(loop); } } else { frame(0); }
    if (cur !== busy()) { go(); }
  }
  function setMode(m) { mode = m; try { window.localStorage.setItem(VK, m); } catch (x) { mode = m; } render({ agents: A, more: extra }); }
  g('live-vm').addEventListener('click', function () { setMode('map'); });
  g('live-vl').addEventListener('click', function () { setMode('list'); });
  function wide() { return !!(window.matchMedia && window.matchMedia('(min-width:1024px)').matches); }
  function age() {
    // ONE-AGENT (#3213): said only after a request that really failed (the core's banner is shown then and only then). A page nobody works on asks every 30 s and an answer that did not change is a 304,
    // which is no render: age by the clock said "24 s ago, the refresh failed" where nothing had failed. While the banner is hidden the last request did not fail, so the time of the last good one is now.
    var bad = g('stale'), e = g('live-age');
    if (bad && !bad.hidden) { e.textContent = t('old', D.rel(new Date(lastOk).toISOString())); e.hidden = false; } else { lastOk = Date.now(); e.hidden = true; }
    setTimeout(age, 5000);
  }
  age();
  doc.addEventListener('visibilitychange', function () { if (!doc.hidden && !raf && !still) { raf = window.requestAnimationFrame(loop); } });
  function go() { var f = !cur; cur = busy(); D.poll({ base: cur, url: '/api/state/live', render: render, now: f }); }
  var cur = 0;
  go();
}());
