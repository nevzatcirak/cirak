// PROJECT-REMOVE (D219 (8)): one POST of `{}` to the project's own route; textContent only; the Bridge checks again.
(function () {
  'use strict';
  var d = document, f = d.getElementById('pr-form'), out = d.getElementById('pr-result'), go = d.getElementById('pr-go');
  if (!f || !out || !go) { return; }
  var project = f.getAttribute('data-project') || '';
  if (!/^[a-z0-9][a-z0-9._-]{0,63}$/.test(project)) { return; }
  var busy = false;
  var KEPT = " Cirak's own copy could not be removed and stays; it is in the archive too.";
  var STAMP = /^[0-9]{8}T[0-9]{6}Z$/;
  function refusal(status, body) {
    var r = body && typeof body.reason === 'string' ? body.reason : '';
    if (r === 'workspaces_exist') {
      var n = [];
      if (body && Array.isArray(body.names)) {
        for (var i = 0; i < body.names.length && n.length < 20; i++) { if (typeof body.names[i] === 'string' && /^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$/.test(body.names[i])) { n.push(body.names[i]); } }
      }
      return 'The project still has workspaces' + (n.length ? ' (' + n.join(', ') + ')' : '') + '. Archive or remove them first. A failed workspace counts too: it may hold a folder.';
    }
    if (r === 'project_unknown') { return 'The Bridge no longer knows this project.'; }
    if (r === 'project_busy') { return 'The project is being cloned or removed. Try again in a moment.'; }
    if (r === 'remove_disabled') { return 'Removing a project is not switched on for this Bridge.'; }
    if (r === 'workspaces_unread') { return 'The workspaces of the project could not be read just now.'; }
    if (r === 'archive_unavailable') { return 'There is nowhere to archive the copy of the project (workspace.artifact_dir is not set).'; }
    if (r === 'archive_too_big') { return 'The copy of the project is too big to archive.'; }
    if (r === 'nested_repository') {
      var q = [];
      if (body && Array.isArray(body.paths)) {
        for (var j = 0; j < body.paths.length && q.length < 20; j++) { if (typeof body.paths[j] === 'string' && /^[A-Za-z0-9._\/+@=, ~-]{1,200}$/.test(body.paths[j])) { q.push(body.paths[j]); } }
      }
      return 'The project has a repository inside it' + (q.length ? ' (' + q.join(', ') + ')' : '') + ', which the copy does not keep. Move or delete it, then try again.';
    }
    if (r === 'archive_failed') { return 'The copy of the project could not be archived.'; }
    if (status === 502 || status === 503) { return 'The console cannot reach the Bridge.'; }
    return 'Refused (' + status + (/^[a-z][a-z0-9_]{0,40}$/.test(r) ? ', ' + r : '') + ').';
  }
  go.hidden = false;
  f.addEventListener('submit', function (ev) {
    ev.preventDefault();
    if (busy) { return; }
    busy = go.disabled = true;
    out.textContent = 'Removing...';
    fetch('/projects/' + project + '/remove', { method: 'POST', headers: { 'Content-Type': 'application/json', 'X-Cirak-Console-Action': '1' },
      body: '{}', credentials: 'same-origin', redirect: 'error' }).then(function (r) {
      return r.text().then(function (t) { return { ok: r.ok, status: r.status, text: t }; });
    }).then(function (res) {
      var body = null;
      try { body = JSON.parse(res.text); } catch (e) { body = null; }
      if (res.ok) {
        var k = body && body.clone_kept === 'clone_kept_failed' ? KEPT : '';
        var a = body && typeof body.archive === 'string' && STAMP.test(body.archive) ? ' Its copy is archived (' + body.archive + ').' : '';
        out.textContent = 'The project is off the list.' + a + k;
        go.hidden = true;
        var c = d.getElementById('pr-cancel'); if (c) { c.hidden = true; } // it led to a page that is gone
        var back = d.getElementById('pr-back'); if (back) { back.hidden = false; }
        return;
      }
      out.textContent = refusal(res.status, body) + ' Nothing was removed.';
      busy = go.disabled = false;
    }).catch(function () {
      out.textContent = 'The console did not answer. Archiving a big copy takes time: reload the page to see whether the project is gone.';
      busy = go.disabled = false;
    });
  });
}());
