(function () {
  'use strict';
  // CLEAN-UP-REQUEST (#2780): the Remove and No buttons of a request from Chat to clean something up. One POST of `{}` each, with the console's action header; textContent only. The Bridge reads the
  // thing again and runs the removal's own code with its refusals; a press of Remove skips none of them, and a request whose thing changed does nothing.
  var d = document, H = { 'Content-Type': 'application/json', 'X-Cirak-Console-Action': '1' };
  var WHY = {
    cleanup_not_pending: 'That request was already answered, ended or changed. Chat asks again.',
    cleanup_disabled: 'This Bridge cannot remove from the console.',
    workspaces_exist: 'This project still has workspaces. Remove them first.',
    nested_repository: 'The project holds another repository. Nothing was removed.',
    workspace_running: 'It is running. Stop it first, then press Remove.',
    cleanup_unknown: 'The Bridge has no such request any more.'
  };
  var END = {
    done: 'Removed.',
    declined: 'Declined: nothing was removed.',
    changed: 'It changed since Chat asked. Nothing was removed; Chat asks again.',
    failed: 'Not removed.'
  };
  function why(st, b) {
    var r = b && typeof b.reason === 'string' ? b.reason : '';
    if (WHY[r]) { return WHY[r]; }
    if (st === 502 || st === 503) { return 'The console cannot reach the Bridge.'; }
    return 'Not done (' + st + (/^[a-z][a-z0-9_]{0,40}$/.test(r) ? ', ' + r.replace(/_/g, ' ') : '') + ').';
  }
  var busy = false, KINDS = /^(agent|workspace|project)$/, bs = d.querySelectorAll('button[data-cleanup]');
  function say(out, b) {
    var s = b && typeof b.state === 'string' ? b.state : '', w = b && typeof b.word === 'string' ? b.word : '';
    var t = END[s] || 'Done.';
    if (s === 'failed' && w) { t = (WHY[w] || t); }
    out.textContent = t;
  }
  for (var i = 0; i < bs.length; i++) {
    (function (b) {
      var k = b.getAttribute('data-kind') || '', q = b.getAttribute('data-request') || '', a = b.getAttribute('data-cleanup');
      var out = (b.closest('.need') || d).querySelector('[data-cleanup-result]');
      if (!KINDS.test(k) || !/^[0-9a-f]{32}$/.test(q) || (a !== 'yes' && a !== 'no') || !out) { return; }
      b.hidden = false;
      b.addEventListener('click', function () {
        if (busy) { return; }
        busy = true;
        out.textContent = 'Working...';
        fetch('/requests/' + k + '/' + q + '/' + a, { method: 'POST', headers: H, body: '{}', credentials: 'same-origin', redirect: 'error' }).then(function (r) {
          return r.text().then(function (t) { var j = null; try { j = JSON.parse(t); } catch (e) { j = null; } return { ok: r.ok, status: r.status, body: j }; });
        }).then(function (res) {
          if (res.ok) { say(out, res.body); setTimeout(function () { window.location.reload(); }, 2500); return; }
          out.textContent = why(res.status, res.body);
        }).catch(function () {
          out.textContent = 'The console did not answer.';
        }).then(function () { busy = false; });
      });
    }(bs[i]));
  }
}());
