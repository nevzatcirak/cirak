(function () {
  'use strict';
  // STOP-BTN (task #2123): the Start, Stop and Stop anyway buttons of a workspace, on its page and on its row of the list. One POST of {} to the gate; the Bridge checks everything again.
  var bs = document.querySelectorAll('button[data-act]');
  var ID = /^ws_[a-z2-7]{26}$/;
  var W = {
    workspace_host_full: 'Starting it would take the memory of the running workspaces over the host limit. Stop another workspace first.',
    workspace_quota: 'Too many starts in the last hour, or no room on the disk. Try again later.',
    workspace_dormant: 'The workspace is dormant: its container is gone and its files are kept.',
    workspace_not_seeded: 'The workspace is still being filled with its repository. Try again in a minute.',
    workspace_unavailable: 'The daemon did not answer or the workspace did not become healthy. Nothing was changed.',
    workspace_in_use: 'A run Cirak started is in the workspace. Wait for it or interrupt it. Nothing was stopped.',
    workspace_unknown: 'The Bridge no longer knows this workspace.'
  };
  // START-SPACE (task #2505): a refusal for room says which bound and its numbers (the Bridge knows them); only whole numbers are shown, set as text, never as markup.
  function num(x) { return typeof x === 'number' && isFinite(x) && x >= 0 && Math.floor(x) === x; }
  function quotaText(d) {
    if (!d || typeof d !== 'object') { return ''; }
    if (d.quota === 'free' && num(d.free_gib) && num(d.need_gib)) {
      return 'The server has ' + d.free_gib + ' GB free; ' + (d.for_start ? 'starting this' : 'this') + ' needs ' + d.need_gib + ' GB. Free some space, or delete a workspace you no longer need.';
    }
    if (d.quota === 'starts' && num(d.max)) { return d.max + ' starts in the last hour are used up. Try again later.'; }
    if (d.quota === 'count' && num(d.count) && num(d.max)) { return 'The server already has ' + d.count + ' workspaces, the most it may have (' + d.max + '). Delete a workspace you no longer need.'; }
    return '';
  }
  Array.prototype.forEach.call(bs, function (b) {
    var act = b.getAttribute('data-act') || '';
    var id = b.getAttribute('data-ws') || '';
    var name = b.getAttribute('data-name') || id;
    var g = b.parentNode;
    if (!ID.test(id) || !/^(start|stop|stop-anyway)$/.test(act) || !g) { return; }
    var out = g.querySelector('[data-out]');
    var any = g.querySelector('[data-act="stop-anyway"]');
    if (!out) { return; }
    b.addEventListener('click', function () {
      if (act === 'stop') { window.cirakAsk(b, 'Stop ' + name + '? What is in /tmp and every process running in it is lost. Its files, sessions and downloads are kept, and it starts again when an agent is asked to work in it.', 'Stop', name + ' was not stopped.', out, go, 'Keep it running'); return; }
      if (act === 'stop-anyway') { window.cirakAsk(b, name + ' is held by something Cirak cannot account for: a terminal, an editor, or the parts of an older release. Stop it anyway? Whatever is attached is cut off, and /tmp and its processes are lost. Files, sessions and downloads are kept. A run Cirak started is never stopped this way.', 'Stop anyway', name + ' was not stopped.', out, go, 'Keep it running'); return; }
      go();
    });
    function go() {
      b.disabled = true;
      out.textContent = act === 'start' ? 'Starting (up to a minute)...' : 'Stopping...';
      fetch('/workspaces/' + id + '/' + act, {
        method: 'POST',
        headers: { 'Content-Type': 'application/json', 'X-Cirak-Console-Action': '1' },
        body: '{}',
        credentials: 'same-origin',
        redirect: 'error'
      }).then(function (r) {
        return r.text().then(function (t) { return { ok: r.ok, status: r.status, text: t }; });
      }).then(function (res) {
        if (res.ok) { out.textContent = 'Done. Reloading...'; window.location.reload(); return; }
        var w = '';
        var detail = null;
        try { var parsed = JSON.parse(res.text); w = String(parsed.reason || ''); detail = parsed.detail || null; } catch (e) { w = ''; }
        b.disabled = false;
        if (w === 'workspace_busy') {
          var n = parseInt(b.getAttribute('data-running') || '0', 10);
          out.textContent = n > 0 ? 'A session is running in it. Wait for it or interrupt it first. Nothing was stopped.' : 'Something is attached to it that Cirak cannot tell from a person, or its state cannot be read. Nothing was stopped.';
          if (any && n <= 0) { any.hidden = false; }
          return;
        }
        if (!W[w] && (res.status === 502 || res.status === 503)) { out.textContent = 'The console cannot reach the Bridge for this. Nothing was changed.'; return; }
        out.textContent = (w === 'workspace_quota' && quotaText(detail)) || W[w] || ('Not done (' + res.status + (/^[a-z][a-z0-9_]{0,40}$/.test(w) ? ', ' + w : '') + ').');
      }).catch(function () {
        out.textContent = 'The console did not answer. Check the state of the workspace before trying again.';
        b.disabled = false;
      });
    }
  });
}());
