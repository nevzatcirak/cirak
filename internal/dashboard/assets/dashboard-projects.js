(function () {
  'use strict';
  // LIMITS-FORM (ADR-022 A2 5.1): one POST of six whole numbers to the gate; the Bridge checks them again.
  var f = document.getElementById('pl-form');
  var out = document.getElementById('pl-result');
  var go = document.getElementById('pl-go');
  if (!f || !out || !go) { return; }
  var project = f.getAttribute('data-project') || '';
  if (!/^[a-z0-9][a-z0-9._-]{0,63}$/.test(project)) { return; }
  var fields = ['memory_mib', 'cpus', 'pids', 'disk_gib', 'max_runs', 'max_workspaces'];
  var names = { memory_mib: 'memory', cpus: 'CPUs', pids: 'processes', disk_gib: 'disk', max_runs: 'agents at once', max_workspaces: 'workspaces' };
  var units = { memory_mib: ' MiB', disk_gib: ' GiB' };
  var busy = false;
  go.hidden = false;
  function num(n) { return typeof n === 'number' && isFinite(n) ? String(Math.floor(n)) : ''; }
  function refusal(status, body) {
    var r = body && typeof body.reason === 'string' ? body.reason : '';
    var fld = body && names[body.field] ? body.field : '';
    if (r === 'over_ceiling' && fld && num(body.limit)) { return 'The ' + names[fld] + ' is over the template\'s ceiling of ' + num(body.limit) + (units[fld] || '') + '.'; }
    if (r === 'below_floor' && fld && num(body.limit)) { return 'The ' + names[fld] + ' must be at least ' + num(body.limit) + (units[fld] || '') + ' for a workspace to work (or empty for the template\'s value).'; }
    if (r === 'host_full' && num(body.limit) && num(body.need)) { return 'The running workspaces would need ' + num(body.need) + ' MiB of memory together and the host allows ' + num(body.limit) + ' MiB. Lower the memory or stop a workspace. A new value reaches only a workspace made afterwards.'; }
    if (r === 'disk_full' && num(body.limit) && num(body.need)) { return 'The workspaces would have ' + num(body.need) + ' GiB of disk; the host allows ' + num(body.limit) + ' GiB. Lower it or delete a workspace.'; }
    if (r === 'no_template') { return 'No template is set for new projects (workspace.default_template), so the values cannot be checked.'; }
    if (r === 'limits_disabled') { return 'This Bridge does not run workspaces, so there are no limits to set.'; }
    if (r === 'project_unknown') { return 'The Bridge no longer knows this project. Reload the page.'; }
    if (r === 'field' || r === 'range' || r === 'body' || r === 'json' || r === 'bad_value') { return 'Every value is a whole number from 0 up to its ceiling.'; }
    if (status === 502 || status === 503) { return 'The console cannot reach the Bridge for this.'; }
    return 'Refused (' + status + (/^[a-z][a-z0-9_]{0,40}$/.test(r) ? ', ' + r : '') + ').';
  }
  f.addEventListener('submit', function (ev) {
    ev.preventDefault();
    if (busy) { return; }
    var parts = [];
    for (var i = 0; i < fields.length; i++) {
      var e = f.elements[fields[i]];
      var raw = e ? String(e.value).trim() : '';
      if (raw !== '' && !/^[0-9]{1,9}$/.test(raw)) { out.textContent = 'Every value is a whole number or empty. Nothing was saved.'; return; }
      parts.push('"' + fields[i] + '":' + (raw === '' ? 0 : Number(raw)));
    }
    busy = true;
    go.disabled = true;
    out.textContent = 'Saving...';
    fetch('/projects/' + project + '/limits', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json', 'X-Cirak-Console-Action': '1' },
      body: '{' + parts.join(',') + '}',
      credentials: 'same-origin',
      redirect: 'error'
    }).then(function (r) {
      return r.text().then(function (t) { return { ok: r.ok, status: r.status, text: t }; });
    }).then(function (res) {
      if (res.ok) { out.textContent = 'Saved. Reloading...'; window.location.reload(); return; }
      var body = null;
      try { body = JSON.parse(res.text); } catch (e) { body = null; }
      out.textContent = refusal(res.status, body) + ' Nothing was saved.';
    }).catch(function () {
      out.textContent = 'The console did not answer. Nothing was saved.';
    }).then(function () {
      busy = false;
      go.disabled = false;
    });
  });
}());
