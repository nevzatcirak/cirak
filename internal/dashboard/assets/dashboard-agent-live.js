// Cirak dashboard: the agent's own live map (LIVE-3, D245), drawn with the drawing of dashboard-live.js (cirakLive). Polls /api/state/live through the core; DOM calls only.
(function () {
  'use strict';
  var D = window.cirakDash, L = window.cirakLive, doc = document, root = g('agent-live'), svg = g('al-svg');
  if (!D || !L || !root || !svg) { return; }
  var href = root.getAttribute('data-href'), t = L.t, n = L.n, pt = L.pt, a = null, S = [], mid = null, fk = '', raf = 0, cur = 0, FR = {};
  var PR = 'var(--primary)', BG = 'var(--bg)', TX = 'var(--text)', MU = 'var(--text-muted)', HL = 'var(--hairline)', AT = 'var(--attention)', ER = 'var(--error)';
  // the stations clockwise from the top, each with the kind whose sign it wears; a step goes to the station of its kind (files: read and write)
  var ST = [['message', 'message'], ['think', 'think'], ['files', 'read'], ['command', 'command'], ['test', 'test'], ['git', 'git'], ['net', 'net'], ['helper', 'helper']];
  function g(id) { return doc.getElementById(id) || { hidden: true, textContent: '', nowhere: true }; } // the page of one line (V6-2b) has no count and no list of latest steps
  function of(k) { return k === 'read' || k === 'write' ? 'files' : k; }
  function count(s) { var c = a.counts || {}; return s === 'files' ? (c.read || 0) + (c.write || 0) : c[s] || 0; }
  function build() {
    ST.forEach(function (q, i) {
      var d = i * 45, xy = pt(140, d), X = xy[0], Y = xy[1], up = Math.cos(d * Math.PI / 180) > 0.3, c = pt(44, d);
      var r = { k: q[0], d: d, r: 140, o: 1, x: 180, y: 172, sg: n('g', {}), bi: n('g', {}) }; // o: the agent is in the middle, so "towards the agent" runs inwards
      r.line = n('line', { x1: c[0], y1: c[1], x2: X, y2: Y, stroke: HL, sw: '1.5' }, svg);
      r.dots = n('g', {}, svg); r.g = n('g', {}, r.dots); r.net = n('path', { fill: 'none', sw: '3', lc: 'round' }, r.dots);
      r.red = n('circle', { cx: X, cy: Y, r: 26, fill: 'none', stroke: ER, sw: '3', visibility: 'hidden' }, svg);
      r.st = n('circle', { cx: X, cy: Y, r: 22, fill: 'var(--surface-low)', stroke: HL, sw: '2' }, svg);
      L.glyph(n('g', { transform: 'translate(' + X + ' ' + Y + ') scale(1.2)' }, svg), q[1], false);
      r.nm = n('text', { x: X, y: up ? Y - 43 : Y + 39, fs: '14.5', fw: '600', fill: TX, po: 'stroke', stroke: BG, sw: '4' }, svg);
      r.nm.textContent = t('st.' + q[0]);
      r.n = n('text', { x: X, y: up ? Y - 28 : Y + 54, fs: '13.5', fill: MU, po: 'stroke', stroke: BG, sw: '4' }, svg);
      r.st.setAttribute('role', 'button'); r.st.setAttribute('tabindex', '0'); r.st.setAttribute('aria-label', t('st.' + q[0]));
      r.st.addEventListener('click', pick(r.k)); r.st.addEventListener('keydown', function (e) { if (e.key === 'Enter' || e.key === ' ') { e.preventDefault(); pick(q[0])(); } });
      S.push(r);
    });
    mid = n('g', {}, svg);
  }
  // a station filters the list of steps under the map: the same station again shows them all
  function pick(k) { return function () { want = want === k ? '' : k; if (LI) { shown(); } }; }
  // the steps list of the page (V6-2, V6-2b): a station filters it; the steps of the live answer that the list has not come on top while the list is out of the reader's sight, else they wait behind "N new steps" and nothing moves
  var LI = doc.getElementById('as-list'), NW = doc.getElementById('as-new'), want = '', held = [], CAP = 30;
  function shown() { Array.prototype.forEach.call(LI.children, function (li) { li.hidden = !!want && li.getAttribute('data-st') !== want; }); }
  var LG = (doc.documentElement && doc.documentElement.lang) || undefined; // the hour is written in the page's language, as the time script writes the server's rows
  function hm(at) { var t = new Date(at); return isNaN(t) ? '' : t.toLocaleTimeString(LG, { hour: '2-digit', minute: '2-digit', hourCycle: 'h23' }); }
  // the day headings are the reader's own days (the server's are UTC's, for a page with no script): rebuilt from the hours' own datetime, for the rows of the page and the ones that come
  function days() {
    var now = new Date(), prev = '', kids = Array.prototype.slice.call(LI.children);
    kids.forEach(function (li) { if (li.className === 'as-day') { LI.removeChild(li); } });
    kids.forEach(function (li) {
      var tm = li.firstChild, d = tm && tm.getAttribute ? new Date(tm.getAttribute('datetime')) : null, k, name = '', h;
      if (!d || isNaN(d) || li.className === 'as-day') { return; }
      k = Math.round((new Date(now.getFullYear(), now.getMonth(), now.getDate()) - new Date(d.getFullYear(), d.getMonth(), d.getDate())) / 864e5);
      if (k === 1) { name = LI.getAttribute('data-yday'); } else if (k > 1 || k < 0) { name = d.toLocaleDateString(LG, { day: 'numeric', month: 'short', year: d.getFullYear() === now.getFullYear() ? undefined : 'numeric' }); }
      if (name !== prev) { prev = name; if (name) { h = D.el('li', name, 'as-day'); LI.insertBefore(h, li); } }
    });
  }
  function key(at, k) { return Date.parse(at) + '|' + k; }
  function put(list) {
    list.slice().reverse().forEach(function (s) {
      var li = D.el('li'), m = D.el('div'), tm = D.el('time', '', 'label');
      li.setAttribute('data-st', of(s.kind)); li.setAttribute('data-key', key(s.at, of(s.kind))); if (s.failed) { li.className = 'bad'; }
      tm.textContent = hm(s.at); tm.setAttribute('datetime', s.at); m.className = 'as-m'; m.appendChild(D.el('span', L.sw(s, true), 'as-t'));
      li.appendChild(tm); li.appendChild(m); LI.insertBefore(li, LI.firstChild);
    });
    Array.prototype.slice.call(LI.children).forEach(function (li) { if (li.className === 'as-day') { LI.removeChild(li); } });
    while (LI.children.length > CAP) { LI.removeChild(LI.lastChild); } // 30 steps are kept; the headings are made anew below
    days(); held = []; NW.hidden = true; shown();
  }
  function reading() { var r = LI.getBoundingClientRect(); return r.top < (window.innerHeight || 0); }
  function steps() {
    if (!LI || !a) { return; }
    var n = Date.parse(LI.getAttribute('data-newest') || '1970-01-01T00:00:00Z'), mine = {}, seen = {}, fresh = [];
    Array.prototype.forEach.call(LI.children, function (li) { var k = li.getAttribute('data-key'); if (k) { mine[k] = (mine[k] || 0) + 1; } });
    (a.steps || []).forEach(function (s) { // a step of the same second and kind as one the list has is that one: counted, not added again
      if (Date.parse(s.at) < n) { return; }
      var k = key(s.at, of(s.kind)); seen[k] = (seen[k] || 0) + 1;
      if (seen[k] > (mine[k] || 0)) { fresh.push(s); }
    });
    if (!fresh.length) { held = []; NW.hidden = true; return; }
    if (!reading()) { put(fresh); return; }
    held = fresh; NW.textContent = fresh.length === 1 ? NW.getAttribute('data-new1') : NW.getAttribute('data-new').replace('{0}', fresh.length); NW.hidden = false;
  }
  if (LI) { NW.addEventListener('click', function () { put(held); LI.scrollIntoView(); }); days(); }
  function face() {
    var k = a.face ? 'i' + a.face : 'l' + (a.letter || '?');
    if (k === fk) { return; }
    fk = k;
    while (mid.firstChild) { mid.removeChild(mid.firstChild); }
    var cp = n('clipPath', { id: 'al-clip' }, mid);
    n('circle', { cx: 180, cy: 172, r: 40 }, cp);
    n('circle', { cx: 180, cy: 172, r: 40, fill: 'var(--surface-low)', stroke: HL, sw: '2' }, mid);
    if (a.face) { n('image', { href: a.face, x: 140, y: 132, width: 80, height: 80, 'clip-path': 'url(#al-clip)' }, mid); }
    else { n('text', { x: 180, y: 182, fs: '28', fw: '700', fill: TX }, mid).textContent = a.letter || '?'; }
    mid.ring = n('circle', { cx: 180, cy: 172, r: 45, fill: 'none', stroke: PR, sw: '3', lc: 'round', da: '70 213' }, mid);
    mid.bg = n('circle', { cx: 210, cy: 142, r: 11, fill: AT }, mid);
    mid.bang = n('text', { x: 210, y: 147, fs: '15', fw: '700', fill: 'var(--on-attention)' }, mid);
    S.forEach(function (r) { r.ring = mid.ring; });
  }
  // the counters in one line of words: this run while it works, the last run's with its end afterwards (the red of the tests is a line of its own)
  function words(on) {
    var p = [];
    S.forEach(function (r) { var c = count(r.k); if (c) { p.push(t('st.' + r.k) + ' ' + c); } });
    var s = p.join(', '), e = !on && a.end ? t('end.' + a.end.kind) + (s ? ' · ' + s : '') : s;
    return e ? t(on ? 'count.now' : 'count.last', e) : '';
  }
  function makeStep() {
    var r = { li: D.el('li'), tm: D.el('time', '', 'label'), sp: D.el('span', '', '') };
    r.li.appendChild(r.tm); r.li.appendChild(r.sp); return r;
  }
  function paint() {
    var on = L.on(a), w = L.run(a), yel = a.kind === 'waits', c = w && a.current, line = words(on);
    root.hidden = !on && !line && !a.tests_failed;
    g('al-red').hidden = !a.tests_failed; g('al-red').textContent = a.tests_failed ? t('tests.red') : '';
    g('al-map').hidden = !on; g('al-now').hidden = !on; g('al-latest').hidden = !on || !a.steps.length;
    g('al-count').textContent = line;
    g('al-now').textContent = L.said(a) + (a.since && w ? ' · ' + D.rel(a.since) : '');
    mid.ring.setAttribute('visibility', (w && !L.still) || yel ? 'visible' : 'hidden');
    mid.ring.setAttribute('stroke', yel ? AT : PR); mid.ring.setAttribute('stroke-dasharray', yel ? 'none' : '70 213');
    mid.bg.setAttribute('visibility', yel ? 'visible' : 'hidden'); mid.bang.textContent = yel ? '!' : '';
    S.forEach(function (r) {
      var here = !!c && of(c.kind) === r.k, k = count(r.k);
      r.n.textContent = k ? String(k) : '';
      r.st.setAttribute('stroke', here ? PR : HL); r.line.setAttribute('stroke', here ? PR : HL);
      r.red.setAttribute('visibility', r.k === 'test' && a.tests_failed ? 'visible' : 'hidden');
    });
    if (!g('al-feed').nowhere) { L.keep(g('al-feed'), FR, a.steps.slice(0, 9), function (s) { return s.at + '|' + s.kind + '|' + (s.name || ''); }, makeStep, function (r, s) {
      r.li.className = s.failed ? 'live-bad' : ''; r.tm.textContent = D.rel(s.at); r.sp.textContent = ' ' + L.sw(s, true);
    }); }
  }
  function frame(now) {
    var c = a && L.run(a) && a.current;
    S.forEach(function (r) { L.mv(r, c && of(c.kind) === r.k ? c : null, now); });
  }
  function loop(now) { raf = 0; frame(now); if (!doc.hidden && !L.still && a && L.run(a)) { raf = window.requestAnimationFrame(loop); } }
  function busy() { return a && a.kind === 'works' ? 2000 : 30000; }
  function render(m) {
    a = null;
    ((m && m.agents) || []).forEach(function (x) { if (x.href === href) { a = x; } });
    if (a) {
      if (!S.length) { build(); }
      face(); paint();
      if (L.still) { frame(0); } else if (!raf && !doc.hidden) { raf = window.requestAnimationFrame(loop); }
    } else { root.hidden = true; }
    steps();
    if (cur !== busy()) { go(); }
  }
  doc.addEventListener('visibilitychange', function () { if (!doc.hidden && !raf && !L.still && a) { raf = window.requestAnimationFrame(loop); } });
  function go() { var f = !cur; cur = busy(); D.poll({ base: cur, url: '/api/state/live', render: render, now: f }); }
  go();
}());
