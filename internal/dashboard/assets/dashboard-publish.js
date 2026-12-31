(function () {
  'use strict';
  // PUB-3: the publishing forms. One POST each, textContent only; the Bridge checks again; the token field is cleared once sent.
  var d = document;
  var H = { 'Content-Type': 'application/json', 'X-Cirak-Console-Action': '1' };
  // LANG-2a-2: a page that is not English carries its words as JSON in #pub-words; the English here is the catalogue's (a test holds it)
  var W = {};
  try { W = JSON.parse(d.getElementById('pub-words').textContent); } catch (e) { W = {}; }
  function w(k, en, n) { var s = W[k] || en || k; return n === undefined ? s : s.replace('{0}', n); }
  var WHY = {
    same_user_unstated: '',
    classic_token: '',
    bad_token: '',
    bad_expiry: '',
    no_store: 'This Bridge has no place to keep the key.',
    publish_disabled: 'Publishing is not switched on for this Bridge.',
    project_unknown: 'The Bridge no longer knows this project.',
    not_recorded: 'The Bridge has no record of that branch.',
    busy: 'A publication of this project is running. Try again in a moment.',
    store: 'The Bridge could not write it. If a link or a folder is where the key\'s file belongs, remove it on the host first.'
  };
  for (var r0 in WHY) { WHY[r0] = w(r0, WHY[r0], 'github_pat_'); }
  function why(st, b) {
    var r = b && typeof b.reason === 'string' ? b.reason : '';
    if (WHY[r]) { return WHY[r]; }
    if (st === 502 || st === 503) { return w('unreach', 'The console cannot reach the Bridge.'); }
    return w('refused', 'Refused ({0}).', st + (/^[a-z][a-z0-9_]{0,40}$/.test(r) ? ', ' + r : ''));
  }
  var NC = w('nochange', 'Nothing was changed.'), NA = w('noanswer', 'The console did not answer. Nothing was changed.'), ON = w('on');
  var busy = false;
  // the one request site: a POST with a body, or (no body) a plain read of a page
  function call(url, payload) {
    return fetch(url, payload === null ? { credentials: 'same-origin', redirect: 'error' } : { method: 'POST', headers: H, body: payload, credentials: 'same-origin', redirect: 'error' });
  }
  function post(url, payload, out, ok, nx, undo) {
    if (busy) { return; }
    busy = true;
    out.textContent = w('working', 'Working...');
    call(url, payload).then(function (r) {
      return r.text().then(function (t) { var b = null; try { b = JSON.parse(t); } catch (e) { b = null; } return { ok: r.ok, status: r.status, body: b }; });
    }).then(function (res) {
      if (res.ok) { out.textContent = ok; if (nx) { show('pub-back'); } else { setTimeout(function () { window.location.reload(); }, 1500); } return; }
      out.textContent = why(res.status, res.body) + ' ' + NC;
      if (undo) { undo(); }
    }).catch(function () {
      out.textContent = NA;
    }).then(function () { busy = false; });
  }
  function show(id) { var e = d.getElementById(id); if (e) { e.hidden = false; } return e; }
  var res = d.getElementById('pub-result'), tf = d.getElementById('pub-token-form'), of = d.getElementById('pub-op-form');
  if (res && tf && d.getElementById('pub-token') && d.getElementById('pub-expires')) {
    var tu = function () { return tf.getAttribute('action') === '/clone-key' ? '/clone-key' : '/publish/token'; };
    var tn = tf.getAttribute('data-next');
    show('pub-token-go');
    tf.addEventListener('submit', function (ev) {
      ev.preventDefault();
      var tok = d.getElementById('pub-token'), ex = d.getElementById('pub-expires'), v = String(tok.value).trim(), e = String(ex.value).trim();
      if (!/^github_pat_[A-Za-z0-9_]{20,289}$/.test(v)) { res.textContent = WHY.bad_token + ' ' + NC; return; }
      if (!/^[0-9]{4}-[0-9]{2}-[0-9]{2}$/.test(e)) { res.textContent = WHY.bad_expiry + ' ' + NC; return; }
      var body = JSON.stringify({ action: 'set', value: v, expires: e });
      tok.value = '';
      post(tu(), body, res, w('keysaved'), tn);
    });
    var cl = show('pub-token-clear');
    if (cl) { cl.addEventListener('click', function () { post(tu(), '{"action":"clear"}', res, w('keyremoved'), tn); }); }
  }
  if (res && of && d.getElementById('pub-op-go')) {
    var ox = of.getAttribute('data-next');
    show('pub-op-go');
    of.addEventListener('submit', function (ev) {
      ev.preventDefault();
      if (of.getAttribute('data-on') === '1') { post('/publish/switch', '{"on":false}', res, w('off'), ox); return; }
      var a = d.getElementById('pub-one-repo'), b = d.getElementById('pub-ruleset');
      if (a || b) {
        if (!a || !b || !a.checked || !b.checked) { res.textContent = w('tick'); return; }
        post('/publish/switch', '{"on":true,"one_repository":true,"main_ruleset":true}', res, ON, ox);
        return;
      }
      post('/publish/switch', '{"on":true}', res, ON, ox);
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
        post('/projects/' + n + '/publish', on ? '{"on":true}' : '{"on":false}', res, on ? w('mayon', '', n) : w('mayoff', '', n), null, function () { c.checked = !on; });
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
          if (t.indexOf('data-pubyes="' + n + '"') < 0) { res.textContent = w('stale'); undo(); return; }
          post('/projects/' + n + '/publish', on ? '{"on":true,"public_ok":true}' : '{"on":true}', res, on ? w('yeson', '', n) : w('yesoff', '', n), null, undo);
        }).catch(function () { res.textContent = NA; undo(); });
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
