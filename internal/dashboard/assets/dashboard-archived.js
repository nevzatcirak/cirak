(function () {
  'use strict';
  // Delete one archived export (ARCHIVE-DELETE, D214): the person types the archive's id; the Bridge checks it again.
  // The choice "Delete by itself" (ARCHIVE-POLICY): one POST of {"keep_days":0|90|365,"also":0..3} (also: 1 workspaces, 2 projects).
  var ks = document.getElementById('arc-keep');
  var kb = document.getElementById('arc-keep-save');
  var ko = document.getElementById('arc-keep-out');
  var kw = document.getElementById('arc-also-ws');
  var kp = document.getElementById('arc-also-pr');
  if (ks && kb && ko) {
    kb.addEventListener('click', function () {
      var n = ks.value;
      if (n !== '0' && n !== '90' && n !== '365') { return; }
      var also = (kw && kw.checked ? 1 : 0) + (kp && kp.checked ? 2 : 0);
      kb.disabled = true;
      ko.textContent = 'Saving...';
      fetch('/archived/policy', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json', 'X-Cirak-Console-Action': '1' },
        body: '{"keep_days":' + n + ',"also":' + also + '}',
        credentials: 'same-origin',
        redirect: 'error'
      }).then(function (r) {
        ko.textContent = r.ok ? 'Saved.' : 'Not saved (' + r.status + ').';
        kb.disabled = false;
      }).catch(function () { ko.textContent = 'The console did not answer. Nothing was changed.'; kb.disabled = false; });
    });
  }
  var db = document.getElementById('arc-delete');
  var di = document.getElementById('arc-delete-id');
  var out = document.getElementById('arc-delete-out');
  if (!db || !di || !out) { return; }
  var id = db.getAttribute('data-arc') || '';
  if (!/^[0-9a-f]{12}$/.test(id)) { return; }
  var N = ' Nothing was deleted.', words = {
    archive_unknown: 'This archive is not there any more.',
    archive_busy: 'A download is running. Try again in a moment.' + N,
    archive_unverified: 'The files of this archive do not match what was archived, so they were not touched.' + N,
    archive_storage: 'Something could not be removed. Reload and try again.',
    archive_delete_off: 'Deleting from the console is not switched on.' + N
  };
  di.addEventListener('input', function () { db.disabled = di.value !== id; });
  db.addEventListener('click', function () {
    if (di.value !== id) { return; }
    db.disabled = true;
    out.textContent = 'Deleting...';
    fetch('/archived/' + id + '/delete', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json', 'X-Cirak-Console-Action': '1' },
      body: '{"confirm":"' + id + '"}',
      credentials: 'same-origin',
      redirect: 'error'
    }).then(function (r) {
      return r.text().then(function (x) { return { ok: r.ok, status: r.status, text: x }; });
    }).then(function (res) {
      if (res.ok) { window.location.assign('/archived'); return; }
      var reason = '';
      try { reason = String(JSON.parse(res.text).reason || ''); } catch (e) { reason = ''; }
      out.textContent = words[reason] || ('Not deleted (' + res.status + (/^[a-z][a-z0-9_]{0,40}$/.test(reason) ? ', ' + reason : '') + ').');
      db.disabled = di.value !== id;
    }).catch(function () { out.textContent = 'The console did not answer.' + N; db.disabled = di.value !== id; });
  });
}());
