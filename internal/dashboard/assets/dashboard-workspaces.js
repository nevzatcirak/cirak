(function () {
  'use strict';
  // WS-CLEAN-2 (ADR-038 A12 section 4, A6 section 7, D112): the Clear downloads button of a stopped workspace. One POST to the gate, body {}; the Bridge checks everything again.
  var b = document.getElementById('ws-clear');
  var out = document.getElementById('ws-clear-out');
  if (!b || !out) { return; }
  var id = b.getAttribute('data-ws') || '';
  var name = b.getAttribute('data-name') || id;
  var size = b.getAttribute('data-size') || '';
  if (!/^ws_[a-z2-7]{26}$/.test(id)) { return; }
  var words = {
    workspace_busy: 'The workspace is running or busy. Stop it first; nothing was cleared.',
    workspace_storage: 'Something in the cache could not be removed; the rest was. Try once more.',
    wrapper_old: 'The parts volume is too old to clear a cache. The operator rebuilds it.',
    workspace_ownership: 'The folders of this workspace are not owned as Cirak expects. Nothing was cleared.',
    workspace_unknown: 'The Bridge no longer knows this workspace.'
  };
  b.addEventListener('click', function () {
    if (!window.confirm('Clear the downloads of ' + name + ' (' + size + ')? Its tools download them again on their next run. Nothing else of the workspace is removed.')) { return; }
    b.disabled = true;
    out.textContent = 'Clearing...';
    fetch('/workspaces/' + id + '/clear-cache', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json', 'X-Cirak-Console-Action': '1' },
      body: '{}',
      credentials: 'same-origin',
      redirect: 'error'
    }).then(function (r) {
      return r.text().then(function (t) { return { ok: r.ok, status: r.status, text: t }; });
    }).then(function (res) {
      if (res.ok) { out.textContent = 'Cleared. Reloading...'; window.location.reload(); return; }
      var reason = '';
      try { reason = String(JSON.parse(res.text).reason || ''); } catch (e) { reason = ''; }
      if (!words[reason] && (res.status === 502 || res.status === 503)) {
        // the gate cannot reach the Bridge's workspaces socket (configured but not opened by this Bridge): nothing was cleared, the command still works
        out.textContent = 'The console cannot reach the Bridge for this. Nothing was cleared. On the host, as the service user: cirak workspace cache clear ' + id + ' --ticket <ticket>';
        b.disabled = false;
        return;
      }
      out.textContent = words[reason] || ('Not cleared (' + res.status + (/^[a-z][a-z0-9_]{0,40}$/.test(reason) ? ', ' + reason : '') + ').');
      b.disabled = false;
    }).catch(function () {
      out.textContent = 'The console did not answer. Nothing was cleared.';
      b.disabled = false;
    });
  });
}());
