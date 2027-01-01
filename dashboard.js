// Cirak dashboard core script (ADR-023 A1.6, D34): loaded on every page, then the page scripts (window.cirakDash). GET only; server values
// go in through textContent or setAttribute; nothing is evaluated. Every page works without it.
(function () {
  'use strict';
  var doc = document;
  var app = doc.getElementById('content');
  if (!app) { return; }

  function byId(id) { return doc.getElementById(id); }
  function el(tag, text, cls) {
    var e = doc.createElement(tag);
    if (cls) { e.className = cls; }
    if (text !== undefined && text !== null) { e.textContent = String(text); }
    return e;
  }
  function clear(e) { while (e.firstChild) { e.removeChild(e.firstChild); } }
  function show(e) { if (e) { e.hidden = false; if (e.removeAttribute) { e.removeAttribute('hidden'); } } }

  var W = {}; try { W = JSON.parse(document.getElementById('i18n-words').textContent); } catch (x) {}
  function rel(iso) {
    var s = Math.max(0, (Date.now() - Date.parse(iso)) / 1e3), u = s < 60 ? 's' : s < 3600 ? 'min' : s < 864e2 ? 'h' : 'd';
    return isNaN(s) ? '-' : (W['ago.' + u] || '{0} ' + u + ' ago').replace('{0}', s / {s: 1, min: 60, h: 36e2, d: 864e2}[u] | 0);
  }
  function chipClass(tone) { return /^(ok|info|secondary|error|warn|outline)$/.test(tone) ? 'chip chip--' + tone : 'chip'; }

  // JS-6: <details data-narrow="W"> (the menu, a session's more) is open above W, closed under it.
  var mq = {};
  function fit(root) {
    if (typeof window.matchMedia !== 'function') { return; }
    var ds = (root || doc).querySelectorAll('details[data-narrow]');
    for (var i = 0; i < ds.length; i++) {
      var w = ds[i].getAttribute('data-narrow');
      if (!mq[w]) {
        mq[w] = window.matchMedia('(max-width: ' + w + ')');
        if (mq[w].addEventListener) { mq[w].addEventListener('change', function () { fit(); }); }
      }
      ds[i].open = !mq[w].matches;
    }
  }
  fit();

  var archived = /(^|[?&])archived=1(&|$)/.test(window.location.search);
  var query = {};
  window.location.search.replace(/^\?/, '').split('&').forEach(function (pair) {
    var i = pair.indexOf('=');
    if (i < 1) { return; }
    try { query[decodeURIComponent(pair.slice(0, i))] = decodeURIComponent(pair.slice(i + 1).replace(/\+/g, ' ')); } catch (e) { /* a malformed escape is ignored */ }
  });
  function allowed(select, value) {
    if (!select || !select.options) { return ''; }
    for (var i = 0; i < select.options.length; i++) { if (select.options[i].value === value) { return value; } }
    return '';
  }
  function filterRows(rows, needle, state, harness) {
    for (var i = 0; i < rows.length; i++) {
      var r = rows[i];
      r.hidden = (needle !== '' && r.textContent.toLowerCase().indexOf(needle) < 0) ||
        (state !== '' && r.getAttribute('data-state') !== state) ||
        (harness !== '' && r.getAttribute('data-harness') !== harness);
    }
  }
  // A2.8: the liveness badges; textContent/setAttribute only.
  function renderLive(node, l) {
    clear(node);
    if (!l) { node.appendChild(el('span', 'No report yet', 'label')); return; }
    (l.badges || []).forEach(function (b) {
      var c = el('span', b.label, chipClass(b.tone));
      if (b.title) { c.setAttribute('title', b.title); }
      node.appendChild(c);
      node.appendChild(doc.createTextNode(' '));
    });
    if (l.text) { node.appendChild(el('span', l.text, 'label')); }
  }

  // rc.6, D68: the address bar keeps what the server accepted; serverStates equals stateFilterWords (filter.go, tested).
  var serverStates = ['idle', 'running', 'waiting', 'waiting_for_permission', 'waiting_for_input', 'active', 'unknown', 'stalled'];
  var serverRepo = /^[0-9a-f]{12}$/.test(query.repo || '') ? query.repo : '';
  var serverState = serverStates.indexOf(query.state || '') >= 0 ? query.state : '';
  function writeUrl(q, state, harness) {
    var parts = [];
    if (archived) { parts.push('archived=1'); }
    if (serverRepo) { parts.push('repo=' + serverRepo); }
    if (q) { parts.push('q=' + encodeURIComponent(q)); }
    if (!state) { state = serverState; }
    if (state) { parts.push('state=' + encodeURIComponent(state)); }
    if (harness) { parts.push('harness=' + encodeURIComponent(harness)); }
    if (window.history && typeof window.history.replaceState === 'function') {
      window.history.replaceState(null, '', window.location.pathname + (parts.length ? '?' + parts.join('&') : ''));
    }
  }

  var tickTimer = null;
  function refreshTimes() {
    var ts = app.querySelectorAll('time');
    for (var i = 0; i < ts.length; i++) {
      var iso = ts[i].getAttribute('datetime');
      if (iso && ts[i].getAttribute('data-abs') === null) { ts[i].textContent = rel(iso); }
    }
  }
  function tick() {
    tickTimer = null;
    refreshTimes();
    if (!doc.hidden) { tickTimer = setTimeout(tick, 30000); }
  }

  // JS-3, A1.7: poll, pause while hidden, back off. A page script starts it with cirakDash.poll(config).
  var cfg = null, base = 0, url = null;
  var etag = null, fresh = null, timer = null, ctl = null, failures = 0, retryMs = 0, lastOk = Date.now();

  function delay() {
    if (failures === 0) { return base; }
    return Math.min(Math.max(base, retryMs) * Math.pow(2, failures - 1), 60000);
  }
  function stale(on) {
    var b = byId('stale');
    if (!b) { return; }
    if (!on) {
      b.textContent = '';
      b.hidden = true;
      if (b.setAttribute) { b.setAttribute('hidden', ''); }
      return;
    }
    b.textContent = 'Showing the data from ' + new Date(lastOk).toISOString().slice(11, 19) + 'Z; the last refresh failed';
    show(b);
  }
  function schedule(ms) {
    if (timer !== null) { clearTimeout(timer); timer = null; }
    if (doc.hidden || !url) { return; }
    timer = setTimeout(poll, ms);
  }
  function fail(r) {
    failures++;
    var ra = r && r.headers ? parseInt(r.headers.get('Retry-After'), 10) : NaN;
    retryMs = isNaN(ra) || ra < 0 ? 0 : Math.min(ra, 3600) * 1000;
    stale(true);
    schedule(delay());
  }
  function ok() {
    failures = 0;
    retryMs = 0;
    lastOk = Date.now();
    stale(false);
    schedule(base);
  }
  function poll() {
    timer = null;
    var u = typeof url === 'function' ? url() : url; // ADR-041 T5
    if (doc.hidden || ctl || !u) { return; }
    var mine = new AbortController();
    ctl = mine;
    function done() { if (ctl === mine) { ctl = null; } }
    var headers = { 'Accept': 'application/json' };
    if (etag) { headers['If-None-Match'] = etag; }
    fetch(u, { method: 'GET', headers: headers, credentials: 'same-origin', cache: 'no-store', signal: mine.signal }).then(function (r) {
      if (r.status === 304) { done(); ok(); return null; }
      if (!r.ok) { done(); fail(r); return null; }
      fresh = r.headers.get('ETag');
      return r.json().then(function (m) { done(); return m; });
    }).then(function (m) {
      if (!m) { return; }
      cfg.render(m);
      etag = fresh; // only after a successful render
      ok();
    }).catch(function (e) {
      done();
      if (e && e.name === 'AbortError') { return; } // hidden: not a failure
      fail(null);
    });
  }
  function startPoll(c) {
    cfg = c;
    base = c.base;
    url = c.url;
    var st = byId('status'), t = st ? st.querySelector('time') : null;
    if (t && t.getAttribute('datetime') && !isNaN(Date.parse(t.getAttribute('datetime')))) {
      lastOk = Date.parse(t.getAttribute('datetime'));
    }
    schedule(c.now ? 0 : base);
  }
  doc.addEventListener('visibilitychange', function () {
    if (doc.hidden) {
      if (timer !== null) { clearTimeout(timer); timer = null; }
      if (tickTimer !== null) { clearTimeout(tickTimer); tickTimer = null; }
      if (ctl) { ctl.abort(); ctl = null; }
      return;
    }
    refreshTimes();
    if (tickTimer === null) { tickTimer = setTimeout(tick, 30000); }
    if (timer !== null) { clearTimeout(timer); timer = null; }
    poll();
  });
  window.addEventListener('pagehide', function () {
    if (timer !== null) { clearTimeout(timer); timer = null; }
    if (tickTimer !== null) { clearTimeout(tickTimer); tickTimer = null; }
    if (ctl) { ctl.abort(); ctl = null; }
  });
  window.addEventListener('pageshow', function (e) {
    if (!e || !e.persisted || doc.hidden) { return; }
    refreshTimes();
    if (tickTimer === null) { tickTimer = setTimeout(tick, 30000); }
    poll();
  });
  if (!doc.hidden) { tickTimer = setTimeout(tick, 30000); }

  var copyBtn = byId('copy');
  var copyLbl = copyBtn && copyBtn.textContent;
  if (copyBtn && window.navigator && window.navigator.clipboard && window.navigator.clipboard.writeText) {
    show(copyBtn);
    copyBtn.addEventListener('click', function () {
      window.navigator.clipboard.writeText(copyBtn.getAttribute('data-copy') || '').then(
        function () { copyBtn.textContent = 'Copied'; },
        function () { copyBtn.textContent = 'Copy failed'; });
      setTimeout(function () { copyBtn.textContent = copyLbl; }, 2000);
    });
  }

  window.cirakDash = Object.freeze({
    app: app, byId: byId, el: el, clear: clear, show: show, rel: rel, chipClass: chipClass,
    archived: archived, query: query, allowed: allowed, filterRows: filterRows, writeUrl: writeUrl, poll: startPoll,
    renderLive: renderLive, fit: fit
  });
})();
