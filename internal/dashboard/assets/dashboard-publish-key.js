(function () {
  'use strict';
  // PROJECT-KEY (#2717, D211): the key one project publishes with, on the page of that project: the choice (the common key or its own), the own key and its removal. One POST each, textContent
  // only. The Bridge checks everything again; the key's value is cleared from the field as soon as it is sent.
  var d = document, f = d.getElementById('pub-key-form'), out = d.getElementById('pub-key-result');
  var pn = f ? f.getAttribute('data-project') || '' : '';
  if (!f || !out || !/^[a-z0-9][a-z0-9._-]{0,63}$/.test(pn)) { return; }
  var H = { 'Content-Type': 'application/json', 'X-Cirak-Console-Action': '1' }, busy = false, N = ' Nothing was changed.';
  var WHY = {
    classic_token: 'That is a classic token: it reaches every repository of its owner. Make a fine-grained token for this one repository.',
    bad_token: 'That is not a fine-grained token (it starts with github_pat_).',
    bad_expiry: 'The expiry must be a date after today and within a year, as YYYY-MM-DD.',
    no_remote: 'This project has no repository the key could be for.',
    no_store: 'This Bridge has no place to keep the key.',
    project_unknown: 'The Bridge no longer knows this project.',
    publish_disabled: 'Publishing is not switched on for this Bridge.',
    key_exposed: 'An agent here runs as the same user as the Bridge and could read the key. The operator has to accept that first (publish.accept_same_user).',
    project_key_disabled: 'A key of its own is not switched on for this Bridge.',
    store: 'The Bridge could not write it. If a link or a folder is where the key\'s file belongs, remove it on the host first.'
  };
  function post(body, ok, undo) {
    if (busy) { return; }
    busy = true;
    out.textContent = 'Working...';
    fetch('/projects/' + pn + '/publish/key', { method: 'POST', headers: H, body: body, credentials: 'same-origin', redirect: 'error' }).then(function (r) {
      return r.text().then(function (t) { var b = null; try { b = JSON.parse(t); } catch (e) { b = null; } return { ok: r.ok, status: r.status, body: b }; });
    }).then(function (res) {
      if (res.ok) { out.textContent = ok; setTimeout(function () { window.location.reload(); }, 1200); return; }
      var r = res.body && typeof res.body.reason === 'string' ? res.body.reason : '';
      out.textContent = (WHY[r] || ('Refused (' + res.status + (/^[a-z][a-z0-9_]{0,40}$/.test(r) ? ', ' + r : '') + ').')) + N;
      if (undo) { undo(); }
    }).catch(function () { out.textContent = 'The console did not answer.' + N; if (undo) { undo(); } }).then(function () { busy = false; });
  }
  [['pub-key-common', 'common', 'This project uses the common key.'], ['pub-key-own', 'own', 'This project uses a key of its own.']].forEach(function (c) {
    var r = d.getElementById(c[0]);
    if (!r) { return; }
    r.addEventListener('change', function () {
      if (!r.checked) { return; }
      post('{"action":"' + c[1] + '"}', c[2], function () { r.checked = false; });
    });
  });
  var go = d.getElementById('pub-key-go'), cl = d.getElementById('pub-key-clear'), v = d.getElementById('pub-key-value'), e = d.getElementById('pub-key-expires');
  if (go && v && e) {
    go.hidden = false;
    f.addEventListener('submit', function (ev) {
      ev.preventDefault();
      var t = String(v.value).trim(), x = String(e.value).trim();
      if (!/^github_pat_[A-Za-z0-9_]{20,289}$/.test(t)) { out.textContent = WHY.bad_token + N; return; }
      if (!/^[0-9]{4}-[0-9]{2}-[0-9]{2}$/.test(x)) { out.textContent = WHY.bad_expiry + N; return; }
      var body = JSON.stringify({ action: 'set', value: t, expires: x });
      v.value = '';
      post(body, 'The key is saved. It is not shown again.');
    });
  }
  if (cl) {
    cl.hidden = false;
    cl.addEventListener('click', function () { post('{"action":"clear"}', 'The key is removed.'); });
  }
}());
