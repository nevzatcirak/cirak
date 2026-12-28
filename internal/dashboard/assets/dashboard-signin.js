(function () {
  'use strict';
  // LOGIN-L2b-page (D161): the Sign-in page. One POST each, with the console's action header; textContent only. The gate and the Bridge check everything again. A code typed here is sent once and
  // cleared from its field at once; it is never shown. Test and link answer a one-time ticket, and the browser is sent to the console's own route with it.
  var d = document;
  var H = { 'Content-Type': 'application/json', 'X-Cirak-Console-Action': '1' };
  var WHY = {
    code: 'A code from a shell is needed. Nothing was changed.',
    stepup: 'You are signed in with the provider itself. Turning on or linking needs the GitHub sign-in (or a person at the host) for now.',
    login_no_code: 'That code is wrong, used or older than ten minutes. Ask the host for a new one.',
    login_not_tested: 'The provider has no passed test for these settings. Test it first.',
    login_test_stale: 'The test is older than ten minutes. Test again.',
    login_last_way_in: 'That would leave no way in: the console refuses it.',
    login_link_full: 'The most that can be linked is reached.',
    login_link_known: 'That identity is already one of yours here.',
    login_no_identity: 'That sign-in is not linked (any more).',
    login_state_busy: 'The state is being written. Try again in a moment.',
    login_state_file: 'The Bridge could not read or write the state.',
    no_pending_link: 'There is no link to confirm in this browser. Link first, and confirm in the browser you signed in with.',
    no_provider: 'The provider is not configured.',
    link: 'The link is not available here.',
    json: 'The request was not understood.',
    login_settings_issuer: 'The issuer is not an https address of a public host (no query, fragment, trailing slash, private or loopback address).',
    login_settings_input: 'A value is not valid (client ID, secret or subject).',
    login_settings_no_secret: 'The first settings, and a changed issuer, need a client secret.',
    login_settings_file: 'The Bridge could not write the settings.',
    login_two_sources: 'console.login_providers is set as well: remove it first.',
    no_settings_file: 'console.login_settings_file is not set.'
  };
  function why(st, b) {
    var r = b && typeof b.reason === 'string' ? b.reason : '';
    if (WHY[r]) { return WHY[r]; }
    if (st === 502 || st === 503) { return 'The console cannot reach the Bridge.'; }
    return 'Refused (' + st + (/^[a-z][a-z0-9_]{0,40}$/.test(r) ? ', ' + r : '') + ').';
  }
  var res = d.getElementById('si-result');
  if (!res) { return; }
  var busy = false;
  function post(url, payload, ok) {
    if (busy) { return Promise.resolve(null); }
    busy = true;
    res.textContent = 'Working...';
    return fetch(url, { method: 'POST', headers: H, body: payload, credentials: 'same-origin', redirect: 'error' }).then(function (r) {
      return r.text().then(function (t) { var b = null; try { b = JSON.parse(t); } catch (e) { b = null; } return { ok: r.ok, status: r.status, body: b }; });
    }).then(function (x) {
      busy = false;
      if (x.ok) { if (ok) { res.textContent = ok; } return x; }
      res.textContent = why(x.status, x.body) + ' Nothing was changed.';
      return null;
    }).catch(function () {
      busy = false;
      res.textContent = 'The console did not answer. Nothing was changed.';
      return null;
    });
  }
  function reloadSoon() { setTimeout(function () { window.location.reload(); }, 1500); }
  function go(route) {
    return function (x) {
      var t = x && x.body && typeof x.body.ticket === 'string' ? x.body.ticket : '';
      if (!/^[0-9a-f]{32}$/.test(t)) { if (x) { res.textContent = 'The console gave no ticket. Nothing was changed.'; } return; }
      res.textContent = 'Going to the provider...';
      window.location.assign(route + '?ticket=' + t);
    };
  }
  function show(id) { var e = d.getElementById(id); if (e) { e.hidden = false; } return e; }
  function code(id) {
    var f = d.getElementById(id), v = f ? String(f.value).trim().toLowerCase() : '';
    if (f) { f.value = ''; }
    if (!/^[0-9a-f]{20}$/.test(v)) { res.textContent = 'The code is 20 characters, 0 to 9 and a to f. Nothing was changed.'; return ''; }
    return v;
  }
  var f = d.getElementById('si-form');
  if (f && show('si-go')) {
    f.addEventListener('submit', function (ev) {
      ev.preventDefault();
      var step = f.getAttribute('data-step');
      if (step === 'test') { post('/login/test', '{}', '').then(go('/login/oidc/test')); return; }
      if (step === 'off') { post('/login/off', '{}', 'The sign-in is off.').then(function (x) { if (x) { reloadSoon(); } }); return; }
      if (step === 'on') {
        var c = code('si-code');
        if (c) { post('/login/on', JSON.stringify({ code: c }), 'The sign-in is on.').then(function (x) { if (x) { reloadSoon(); } }); }
      }
    });
  }
  var lf = d.getElementById('si-link-form');
  if (lf && show('si-link-go')) {
    lf.addEventListener('submit', function (ev) {
      ev.preventDefault();
      var c = code('si-link-code');
      if (c) { post('/login/link', JSON.stringify({ code: c }), '').then(go('/login/oidc/link')); }
    });
  }
  var cf = d.getElementById('si-confirm-form');
  if (cf && show('si-confirm-go')) {
    cf.addEventListener('submit', function (ev) {
      ev.preventDefault();
      post('/login/link/confirm', '{}', 'The sign-in is linked. The provider needs a new test.').then(function (x) { if (x) { reloadSoon(); } });
    });
  }
  var sf = d.getElementById('si-settings-form');
  if (sf && show('si-set-go')) {
    sf.addEventListener('submit', function (ev) {
      ev.preventDefault();
      function v(id) { var e = d.getElementById(id); return e ? String(e.value).trim() : ''; }
      function clear(id) { var e = d.getElementById(id); if (e) { e.value = ''; } }
      var c = v('si-set-code').toLowerCase(), b = { issuer: v('si-issuer'), client_id: v('si-client'), client_secret: d.getElementById('si-secret').value, sub: v('si-sub'), name: v('si-name'), code: c };
      clear('si-set-code'); clear('si-secret');
      if (!/^[0-9a-f]{20}$/.test(c)) { res.textContent = 'The code is 20 characters, 0 to 9 and a to f. Nothing was changed.'; return; }
      post('/login/settings', JSON.stringify(b), 'Saved. The provider is draft. Restart the console to read the new settings, then test the provider.').then(function (x) { if (x) { b = null; } });
    });
  }
  var armed = null;
  for (var i = 0; i < 3; i++) {
    var ub = d.getElementById('si-unlink-' + i);
    if (!ub) { break; }
    (function (b) {
      var h = b.getAttribute('data-hash') || '';
      if (!/^[0-9a-f]{12}$/.test(h)) { return; }
      b.hidden = false;
      b.addEventListener('click', function () {
        if (armed !== b) {
          if (armed) { armed.textContent = 'Unlink'; }
          armed = b;
          b.textContent = 'Click again to unlink it';
          return;
        }
        armed = null;
        post('/login/unlink/' + h, '{}', 'It is unlinked. The provider needs a new test, and every sign-in made through it has ended.').then(function (x) { if (x) { reloadSoon(); } });
      });
    }(ub));
  }
}());
