// Cirak transcript follow-live script (ADR-041 T5, D34): rows as text, one polite region, no focus move, holds while away.
(function () {
  'use strict';
  var D = window.cirakDash, doc = document;
  if (!D) { return; }
  var box = D.byId('tr-live'), list = D.byId('tr-live-items'), runs = D.byId('tr-live-runs'), say = D.byId('tr-live-say');
  if (!box || !list || !runs || !say) { return; }
  var shape = /^[A-Za-z0-9][\w-]{0,127}:\d{1,9}$/;
  var tail = box.getAttribute('data-tail') || '', after = box.getAttribute('data-after') || '', held = [], on = true;
  if (!/^\/api\/state\/session\/claudecode\/[\w.:-]{1,128}\/transcript\/tail$/.test(tail) || !shape.test(after)) { return; }
  D.show(box);
  function stop(t) { on = false; held = []; say.textContent = t; }
  function away() {
    for (var n = doc.activeElement; n && n !== doc.body; n = n.parentNode) { if (n === D.app) { return true; } }
    return window.scrollY + window.innerHeight < doc.documentElement.scrollHeight - 40;
  }
  function add(p, c) { p.appendChild(c); return c; }
  function sp(li) { add(li, doc.createTextNode(' ')); }
  function link(li, h, t) {
    if (!/^\/session\/claudecode\/[\w.:\/-]+$/.test(h || '')) { return; }
    sp(li);
    add(li, D.el('a', t)).setAttribute('href', h);
  }
  function row(x) {
    var li = D.el('li', null, x.k === 'p' ? 'tr-prose' : 'tr-tool');
    if (x.k === 'p') { add(li, D.el('pre', x.t, 'msg-text')); return li; }
    if (x.k !== 't') { return D.el('li', x.t, 'tr-note label'); }
    add(li, D.el('span', x.n, 'badge'));
    if (x.p) { sp(li); add(li, D.el('code', x.p)); }
    if (x.i && x.o) { link(li, x.i, 'show input'); link(li, x.o, 'show output'); }
    return li;
  }
  function newRun(r) {
    var s = add(runs, D.el('section', null, 'card tr-run')), p;
    add(s, D.el('h2', 'Run ' + r.n));
    add(s, D.el('p', r.state, 'label'));
    p = add(s, D.el('div', null, 'tr-prompt'));
    add(p, D.el('p', 'Prompt, ' + r.source, 'label'));
    add(p, D.el('pre', r.prompt, 'msg-text'));
    list = add(s, D.el('ol', null, 'tr-items'));
  }
  function flush() {
    if (!on || !held.length) { return; }
    var n = held.filter(function (x) { return !x.run; }).length, w = n + (n === 1 ? ' new entry' : ' new entries');
    if (away()) { say.textContent = w + '; scroll to the end to see ' + (n === 1 ? 'it.' : 'them.'); return; }
    held.forEach(function (x) { if (x.run) { newRun(x.run); } else { add(list, row(x)); } });
    held = [];
    say.textContent = w + '.';
  }
  D.poll({ base: 2000, url: function () { return on ? tail + '?after=' + after : ''; }, render: function (m) {
    if (!on) { return; }
    if (m.reset || !shape.test(m.cursor || '')) { stop('The transcript changed; reload the page to see it.'); return; }
    after = m.cursor;
    if (m.run) { held.push({ run: m.run }); }
    if (m.skip) { held.push({ k: 'l', t: 'Some entries were not shown; reload the page to see them all.' }); }
    (m.items || []).forEach(function (x) { held.push(x); });
    if (held.length > 400) { stop('Too many new entries; reload the page to see them.'); return; }
    flush();
  } });
  window.addEventListener('scroll', flush);
})();
