(function () {
  'use strict';
  // MRG-2 (ADR-022 A4): the buttons of a request to merge (Merge, Decline) and the merging setting of a project. One POST each, with the console's action header; textContent only. The Bridge
  // checks everything again, and a press of Merge skips none of its rules.
  var d = document, H = { 'Content-Type': 'application/json', 'X-Cirak-Console-Action': '1' };
  var WHY = {
    merge_request_expired: 'That request waited more than 30 minutes and is closed. Chat asks again.',
    merge_request_done: 'That request was already decided.',
    merge_request_unknown: 'The Bridge has no such request any more.',
    merge_project_off: 'Merging from Chat is no longer set to ask for this project.',
    merge_disabled: 'This Bridge cannot merge from the console.',
    merge_allow_later: 'Chat may merge is not offered yet.',
    project_off: 'Switch publishing on for this project first.',
    merge_checks_failed: 'A check does not pass any more. Nothing was merged.',
    merge_checks_pending: 'A check has not finished. Nothing was merged.',
    merge_unknown: 'It is not known whether GitHub merged it: look at the pull request.',
    merge_changed: 'The pull request changed. Nothing was merged.',
    project_unknown: 'The Bridge no longer knows this project.'
  };
  function why(st, b) {
    var r = b && typeof b.reason === 'string' ? b.reason : '';
    if (WHY[r]) { return WHY[r]; }
    if (st === 502 || st === 503) { return 'The console cannot reach the Bridge.'; }
    return 'Not done (' + st + (/^[a-z][a-z0-9_]{0,40}$/.test(r) ? ', ' + r.replace(/_/g, ' ') : '') + ').';
  }
  var busy = false;
  function post(url, payload, out, ok) {
    if (busy) { return; }
    busy = true;
    out.textContent = 'Working...';
    fetch(url, { method: 'POST', headers: H, body: payload, credentials: 'same-origin', redirect: 'error' }).then(function (r) {
      return r.text().then(function (t) { var b = null; try { b = JSON.parse(t); } catch (e) { b = null; } return { ok: r.ok, status: r.status, body: b }; });
    }).then(function (res) {
      if (res.ok) { out.textContent = ok; setTimeout(function () { window.location.reload(); }, 1500); return; }
      out.textContent = why(res.status, res.body);
    }).catch(function () {
      out.textContent = 'The console did not answer.';
    }).then(function () { busy = false; });
  }
  var NAME = /^[a-z0-9][a-z0-9._-]{0,63}$/, bs = d.querySelectorAll('button[data-merge]');
  for (var i = 0; i < bs.length; i++) {
    (function (b) {
      var p = b.getAttribute('data-project') || '', q = b.getAttribute('data-request') || '', a = b.getAttribute('data-merge');
      var out = (b.closest('.need') || d).querySelector('[data-merge-result]'); // the card's own answer line; the Changes tab has one, in its foot
      if (!NAME.test(p) || !/^[0-9a-f]{32}$/.test(q) || (a !== 'merge' && a !== 'decline') || !out) { return; }
      b.hidden = false;
      b.addEventListener('click', function () {
        post('/projects/' + p + '/publish/merge', JSON.stringify({ request: q, action: a }), out, a === 'merge' ? 'Merged.' : 'Declined.');
      });
    }(bs[i]));
  }
  var f = d.getElementById('pub-merge-form'), go = d.getElementById('pub-merge-go'), res = d.getElementById('pub-merge-result');
  var pn = f ? f.getAttribute('data-project') || '' : '';
  if (f && go && res && NAME.test(pn)) {
    go.hidden = false;
    f.addEventListener('submit', function (ev) {
      ev.preventDefault();
      var lv = f.querySelector('input[name="pub-merge"]:checked'), m = d.getElementById('pub-merge-method');
      var body = { on: true, merge: lv && lv.value === 'ask' ? 'ask' : 'off' };
      if (f.getAttribute('data-public') === '1') { body.public_ok = true; }
      if (body.merge === 'ask' && m && /^(squash|merge|rebase)$/.test(m.value)) { body.method = m.value; }
      post('/projects/' + pn + '/publish', JSON.stringify(body), res, body.merge === 'ask' ? 'Chat now asks you before a merge.' : 'Merging from Chat is off.');
    });
  }
}());
