(function () {
  'use strict';
  // Clear downloads (A12), Remove (A14)
  var ID = /^ws_[a-z2-7]{26}$/;
  function post(id, verb, out, btn, ok, words, none, cmd) {
    var body = verb === 'remove' ? '{"confirm":"' + id + '"}' : '{}';
    btn.disabled = true;
    fetch('/workspaces/' + id + '/' + verb, {
      method: 'POST',
      headers: { 'Content-Type': 'application/json', 'X-Cirak-Console-Action': '1' },
      body: body,
      credentials: 'same-origin',
      redirect: 'error'
    }).then(function (r) {
      return r.text().then(function (t) { return { ok: r.ok, status: r.status, text: t }; });
    }).then(function (res) {
      if (res.ok) { out.textContent = ok; if (verb === 'remove') { window.location.assign('/workspaces'); } else { window.location.reload(); } return; }
      var reason = '';
      try { reason = String(JSON.parse(res.text).reason || ''); } catch (e) { reason = ''; }
      if (!words[reason] && (res.status === 502 || res.status === 503) && (verb !== 'remove' || !reason)) {
        out.textContent = 'The console cannot reach the Bridge. Nothing was ' + (verb === 'remove' ? 'removed' : 'cleared') + '. On the host, as the service user: ' + cmd + ' ' + id + ' --ticket <ticket>';
        btn.disabled = verb === 'remove';
        return;
      }
      out.textContent = words[reason] || ('Not ' + (verb === 'remove' ? 'removed' : 'cleared') + ' (' + res.status + (/^[a-z][a-z0-9_]{0,40}$/.test(reason) ? ', ' + reason : '') + ').');
      btn.disabled = verb === 'remove';
    }).catch(function () { out.textContent = none; btn.disabled = verb === 'remove'; });
  }
  var b = document.getElementById('ws-clear');
  var out = document.getElementById('ws-clear-out');
  if (b && out) {
    var id = b.getAttribute('data-ws') || '';
    var name = b.getAttribute('data-name') || id;
    var size = b.getAttribute('data-size') || '';
    if (ID.test(id)) {
      var words = {
        workspace_busy: 'The workspace is running or busy. Stop it first; nothing was cleared.',
        workspace_storage: 'Something in the cache could not be removed; the rest was. Try once more.',
        wrapper_old: 'The parts volume is too old to clear a cache. The operator rebuilds it.',
        workspace_ownership: 'The folders of this workspace are not owned as Cirak expects. Nothing was cleared.',
        workspace_unknown: 'The Bridge no longer knows this workspace.'
      };
      b.addEventListener('click', function () {
        if (!window.confirm('Clear the downloads of ' + name + ' (' + size + ')? Its tools download them again on their next run. Nothing else of the workspace is removed.')) { return; }
        out.textContent = 'Clearing...';
        post(id, 'clear-cache', out, b, 'Cleared. Reloading...', words, 'The console did not answer. Nothing was cleared.', 'cirak workspace cache clear');
      });
    }
  }
  var rb = document.getElementById('ws-remove');
  var ri = document.getElementById('ws-remove-id');
  var ro = document.getElementById('ws-remove-out');
  if (rb && ri && ro) {
    var rid = rb.getAttribute('data-ws') || '';
    if (ID.test(rid)) {
      var N = ' Nothing was removed.', rw = {
        workspace_busy: 'In use or not stopped.' + N,
        workspace_has_stashes: 'It has stashes: apply or drop them.' + N,
        workspace_export_over_bound: 'The export would be over its bound.' + N,
        workspace_delete_off: 'Removal is not turned on.' + N,
        workspace_storage: 'Something could not be removed. Try again.',
        export_failed: 'No export could be made.' + N,
        export_failed_repository: 'No export could be made: its repository could not be read.' + N,
        export_failed_files: 'No export could be made: its files could not be read.' + N,
        export_failed_transcripts: 'No export could be made: its transcripts could not be read.' + N,
        export_failed_writing: 'No export could be made: it could not be written.' + N,
        archive_failed: 'Sessions did not archive.' + N,
        record_failed: 'The record was not written.' + N
      };
      ri.addEventListener('input', function () { rb.disabled = ri.value !== rid; });
      rb.addEventListener('click', function () {
        if (ri.value !== rid) { return; }
        ro.textContent = 'Removing: the export comes first...';
        post(rid, 'remove', ro, rb, 'Removed.', rw, 'No answer. The removal may still be running: wait, then reload.', 'cirak workspace delete');
      });
    }
  }
}());
