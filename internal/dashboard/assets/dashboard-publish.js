(function () {
  'use strict';
  // PUB-3 (ADR-022 A3 section 14): the publishing card of the project pages. One POST each, with the console's action header; textContent only. The Bridge checks everything again, and the
  // token's value is cleared from the field as soon as it is sent.
  var d = document;
  var H = { 'Content-Type': 'application/json', 'X-Cirak-Console-Action': '1' };
  var WHY = {
    same_user_unstated: 'Both statements are needed here.',
    classic_token: 'That is a classic token: it reaches every repository of its owner. Make a fine-grained token and choose your projects.',
    bad_token: 'That is not a fine-grained token (it starts with github_pat_).',
    bad_expiry: 'The expiry must be a date after today and within a year, as YYYY-MM-DD.',
    no_store: 'This Bridge has no place to keep the key.',
    publish_disabled: 'Publishing is not switched on for this Bridge.',
    project_unknown: 'The Bridge no longer knows this project.',
    not_recorded: 'The Bridge has no record of that branch.',
    busy: 'A publication of this project is running. Try again in a moment.',
    store: 'The Bridge could not write it. If a link or a folder is where the key\'s file belongs, remove it on the host first.'
  };
  function why(st, b) {
    var r = b && typeof b.reason === 'string' ? b.reason : '';
    if (WHY[r]) { return WHY[r]; }
    if (st === 502 || st === 503) { return 'The console cannot reach the Bridge.'; }
    return 'Refused (' + st + (/^[a-z][a-z0-9_]{0,40}$/.test(r) ? ', ' + r : '') + ').';
  }
  var busy = false;
  // the one request site: a POST with a body, or (no body) a plain read of a page
  function call(url, payload) {
    return fetch(url, payload === null ? { credentials: 'same-origin', redirect: 'error' } : { method: 'POST', headers: H, body: payload, credentials: 'same-origin', redirect: 'error' });
  }
  function post(url, payload, out, ok, nx, undo) {
    if (busy) { return; }
    busy = true;
    out.textContent = 'Working...';
    call(url, payload).then(function (r) {
      return r.text().then(function (t) { var b = null; try { b = JSON.parse(t); } catch (e) { b = null; } return { ok: r.ok, status: r.status, body: b }; });
    }).then(function (res) {
      if (res.ok) { out.textContent = ok; if (nx) { show('pub-back'); } else { setTimeout(function () { window.location.reload(); }, 1500); } return; }
      out.textContent = why(res.status, res.body) + ' Nothing was changed.';
      if (undo) { undo(); }
    }).catch(function () {
      out.textContent = 'The console did not answer. Nothing was changed.';
    }).then(function () { busy = false; });
  }
  function show(id) { var e = d.getElementById(id); if (e) { e.hidden = false; } return e; }
  var res = d.getElementById('pub-result'), tf = d.getElementById('pub-token-form'), of = d.getElementById('pub-op-form');
  if (res && tf && d.getElementById('pub-token') && d.getElementById('pub-expires')) {
    show('pub-token-go');
    tf.addEventListener('submit', function (ev) {
      ev.preventDefault();
      var tok = d.getElementById('pub-token'), ex = d.getElementById('pub-expires'), v = String(tok.value).trim(), e = String(ex.value).trim();
      if (!/^github_pat_[A-Za-z0-9_]{20,289}$/.test(v)) { res.textContent = WHY.bad_token + ' Nothing was changed.'; return; }
      if (!/^[0-9]{4}-[0-9]{2}-[0-9]{2}$/.test(e)) { res.textContent = WHY.bad_expiry + ' Nothing was changed.'; return; }
      var body = JSON.stringify({ action: 'set', value: v, expires: e });
      tok.value = '';
      post(tf.getAttribute('action') === '/clone-key' ? '/clone-key' : '/publish/token', body, res, 'The key is saved. It is not shown again.', tf.getAttribute('data-next'));
    });
    var cl = show('pub-token-clear');
    if (cl) { cl.addEventListener('click', function () { post(tf.getAttribute('action') === '/clone-key' ? '/clone-key' : '/publish/token', '{"action":"clear"}', res, 'The key is removed.', tf.getAttribute('data-next')); }); }
  }
  if (res && of && d.getElementById('pub-op-go')) {
    show('pub-op-go');
    of.addEventListener('submit', function (ev) {
      ev.preventDefault();
      if (of.getAttribute('data-on') === '1') { post('/publish/switch', '{"on":false}', res, 'Publishing is off.', of.getAttribute('data-next')); return; }
      var a = d.getElementById('pub-one-repo'), b = d.getElementById('pub-ruleset');
      if (a || b) {
        if (!a || !b || !a.checked || !b.checked) { res.textContent = 'Tick both statements first. Nothing was changed.'; return; }
        post('/publish/switch', '{"on":true,"one_repository":true,"main_ruleset":true}', res, 'Publishing is on.', of.getAttribute('data-next'));
        return;
      }
      post('/publish/switch', '{"on":true}', res, 'Publishing is on.', of.getAttribute('data-next'));
    });
  }
  var pr = d.getElementById('pub-proj-result'), pf = d.getElementById('pub-proj-form');
  var pn = pf ? pf.getAttribute('data-project') || '' : '';
  if (pr && pf && d.getElementById('pub-proj-go') && /^[a-z0-9][a-z0-9._-]{0,63}$/.test(pn)) {
    show('pub-proj-go');
    pf.addEventListener('submit', function (ev) {
      ev.preventDefault();
      var url = '/projects/' + pn + '/publish', c = d.getElementById('pub-public');
      if (pf.getAttribute('data-on') === '1') { post(url, '{"on":false}', pr, 'Publishing is off for this project.'); return; }
      post(url, c && c.checked ? '{"on":true,"public_ok":true}' : '{"on":true}', pr, 'Publishing is on for this project.', pf.getAttribute('data-next'));
    });
  }
  for (var k = 0; res && k < 200; k++) {
    var sw = d.getElementById('pub-sw-' + k);
    if (!sw) { break; }
    (function (c) {
      var n = c.getAttribute('data-pubsw') || '';
      if (!/^[a-z0-9][a-z0-9._-]{0,63}$/.test(n)) { return; }
      c.addEventListener('change', function () {
        var on = !!c.checked;
        post('/projects/' + n + '/publish', on ? '{"on":true}' : '{"on":false}', res, on ? 'Agents may publish ' + n + '.' : 'Agents may not publish ' + n + '.', null, function () { c.checked = !on; });
      });
    }(sw));
  }
  for (var y = 0; res && y < 200; y++) {
    var yc = d.getElementById('pub-yes-' + y);
    if (!yc) { break; }
    (function (c) {
      var n = c.getAttribute('data-pubyes') || '';
      if (!/^[a-z0-9][a-z0-9._-]{0,63}$/.test(n)) { return; }
      c.addEventListener('change', function () {
        var on = !!c.checked, undo = function () { c.checked = !on; };
        // a yes is only ever sent for a project that is on NOW: a stale tab must not switch it on again
        call('/settings/publishing/public', null).then(function (r) { return r.text(); }).then(function (t) {
          if (t.indexOf('data-pubyes="' + n + '"') < 0) { res.textContent = 'This project is off now. Nothing was changed.'; undo(); return; }
          post('/projects/' + n + '/publish', on ? '{"on":true,"public_ok":true}' : '{"on":true}', res, on ? 'Agents may publish ' + n + ', public or not.' : 'The yes for ' + n + ' is taken back.', null, undo);
        }).catch(function () { res.textContent = 'The console did not answer. Nothing was changed.'; undo(); });
      });
    }(yc));
  }
  var armed = null;
  for (var i = 0; pr && /^[a-z0-9][a-z0-9._-]{0,63}$/.test(pn) && i < 20; i++) {
    var fb = d.getElementById('pub-forget-' + i);
    if (!fb) { break; }
    (function (b) {
      var ws = b.getAttribute('data-ws') || '', ag = b.getAttribute('data-agent') || '';
      if (!/^[a-z][a-z0-9-]{0,31}$/.test(ws) || !/^[a-z][a-z0-9-]{0,15}$/.test(ag)) { return; }
      b.hidden = false;
      b.addEventListener('click', function () {
        if (armed !== b) {
          if (armed) { armed.textContent = 'Forget this branch'; }
          armed = b;
          b.textContent = 'Click again: the Bridge forgets it made cirak/' + ws + '/' + ag;
          return;
        }
        armed = null;
        post('/projects/' + pn + '/publish/forget', JSON.stringify({ workspace: ws, agent: ag }), pr, 'The Bridge no longer calls that branch its own. The branch on GitHub is untouched.');
      });
    }(fb));
  }
}());
