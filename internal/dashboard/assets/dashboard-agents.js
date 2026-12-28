(function () {
  'use strict';
  // AGENT-ARCHIVE-BTN (ADR-022 A2 6): archive one agent of a stopped workspace. The person types the agent's name; ONE POST of {"confirm":name}; the Bridge checks everything again.
  var ID = /^ws_[a-z2-7]{26}$/, AG = /^[a-z][a-z0-9-]{0,15}$/;
  var N = ' Nothing was removed.';
  var W = {
    workspace_not_stopped: 'The workspace is running: stop it first.' + N,
    workspace_busy: 'The workspace is busy (a start, or another archive).' + N,
    workspace_agent_running: 'The agent is working now.' + N,
    workspace_agent_archiving: 'The agent is being archived already.',
    workspace_agent_changed: 'Its files changed after the export, which is kept. Archive it again.' + N,
    workspace_agent_nested_repo: 'A repository inside it would not be kept: move that work out first.' + N,
    workspace_has_stashes: 'Its repository has stashes: apply or drop them.' + N,
    workspace_receipt: 'The export was more than 30 minutes old. Archive it again.' + N,
    workspace_export_over_bound: 'The export would be over its bound.' + N,
    workspace_export_unverified: 'The export could not be verified.' + N,
    workspace_agent_layout: 'A workspace made before agents keeps its one agent.' + N,
    workspace_agent_unknown: 'The workspace has no agent of that name.',
    workspace_delete_off: 'Archiving is not switched on (workspace.artifact_dir).' + N,
    workspace_export_off: 'Archiving is not switched on (workspace.artifact_dir).' + N,
    workspace_storage: 'Something could not be removed; the export is kept. Try again.',
    workspace_unknown: 'The Bridge no longer knows this workspace.'
  };
  var bs = document.querySelectorAll('button[data-arch]');
  Array.prototype.forEach.call(bs, function (b) {
    var id = b.getAttribute('data-ws') || '';
    var ag = b.getAttribute('data-agent') || '';
    var box = b.parentNode;
    if (!ID.test(id) || !AG.test(ag) || !box) { return; }
    var inp = box.querySelector('[data-arch-in]');
    var out = box.querySelector('[data-arch-out]');
    if (!inp || !out) { return; }
    inp.addEventListener('input', function () { b.disabled = inp.value !== ag; });
    b.addEventListener('click', function () {
      if (inp.value !== ag) { return; }
      b.disabled = true;
      inp.disabled = true;
      out.textContent = 'Archiving ' + ag + ': the export comes first (it may take minutes)...';
      fetch('/workspaces/' + id + '/agents/' + ag + '/archive', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json', 'X-Cirak-Console-Action': '1' },
        body: JSON.stringify({ confirm: ag }),
        credentials: 'same-origin',
        redirect: 'error'
      }).then(function (r) {
        return r.text().then(function (t) { return { ok: r.ok, status: r.status, text: t }; });
      }).then(function (res) {
        if (res.ok) {
          out.textContent = 'Archived. Its export is on the Bridge host, in the artifact directory (workspace.artifact_dir), under ' + id + '/ and the time of the export (UTC). Reload the page to see the agents.';
          return;
        }
        var w = '';
        try { w = String(JSON.parse(res.text).reason || ''); } catch (e) { w = ''; }
        inp.disabled = false;
        b.disabled = inp.value !== ag;
        if (!W[w] && (res.status === 502 || res.status === 503)) { out.textContent = 'The console cannot reach the Bridge.' + N; return; }
        out.textContent = W[w] || ('Not archived (' + res.status + (/^[a-z][a-z0-9_]{0,40}$/.test(w) ? ', ' + w : '') + ').');
      }).catch(function () {
        out.textContent = 'No answer. The archive may still be running: wait, then reload the page.';
      });
    });
  });
}());
