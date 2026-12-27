(function () {
  'use strict';
  // ADR-022 A2 5.1: six whole numbers; the Bridge checks them again.
  var d = document, f = d.getElementById('pl-form'), out = d.getElementById('pl-result'), go = d.getElementById('pl-go');
  if (!f || !out || !go) { return; }
  var project = f.getAttribute('data-project') || '';
  if (!/^[a-z0-9][a-z0-9._-]{0,63}$/.test(project)) { return; }
  var fields = ['memory_mib', 'cpus', 'pids', 'disk_gib', 'max_runs', 'max_workspaces'];
  var names = { memory_mib: 'memory', cpus: 'CPUs', pids: 'processes', disk_gib: 'disk', max_runs: 'agents at once', max_workspaces: 'workspaces' };
  var units = { memory_mib: ' MiB', disk_gib: ' GiB' };
  var busy = false;
  go.hidden = false;
  function num(n) { return typeof n === 'number' && n >= 0 && n < 1e10 ? String(Math.floor(n)) : ''; }
  function refusal(status, body) {
    var r = body && typeof body.reason === 'string' ? body.reason : '', fld = body && names[body.field] ? body.field : '';
    if (r === 'over_ceiling' && fld && num(body.limit)) { return 'The ' + names[fld] + ' is over the ceiling of ' + num(body.limit) + (units[fld] || '') + '.'; }
    if (r === 'below_floor' && fld && num(body.limit)) { return 'The ' + names[fld] + ' must be at least ' + num(body.limit) + (units[fld] || '') + ' for a workspace to work.'; }
    if (r === 'host_full' && num(body.limit) && num(body.need)) { return 'The running workspaces would need ' + num(body.need) + ' MiB of memory together and the host allows ' + num(body.limit) + ' MiB. Lower it or stop a workspace.'; }
    if (r === 'disk_full' && num(body.limit) && num(body.need)) { return 'The workspaces would have ' + num(body.need) + ' GiB of disk; the host allows ' + num(body.limit) + ' GiB. Lower it or delete a workspace.'; }
    if (r === 'no_template') { return 'No template is set (workspace.default_template).'; }
    if (r === 'limits_disabled') { return 'This Bridge runs no workspaces.'; }
    if (r === 'project_unknown') { return 'The Bridge no longer knows this project.'; }
    if (/^(field|range|body|json|bad_value)$/.test(r)) { return 'Every value is a whole number up to its ceiling.'; }
    if (status === 502 || status === 503) { return 'The console cannot reach the Bridge.'; }
    return 'Refused (' + status + (/^[a-z][a-z0-9_]{0,40}$/.test(r) ? ', ' + r : '') + ').';
  }
  function saved(a) {
    var t = 'Saved.', n = a ? [num(a.now), num(a.waiting), num(a.failed)] : [];
    if (n[0] > 0) { t += ' Running workspaces changed now: ' + n[0] + '.'; }
    if (n[1] > 0) { t += ' Waiting for a stop and start (lower memory): ' + n[1] + '.'; }
    if (n[2] > 0) { t += ' Not changed now: ' + n[2] + ' (tried at start).'; }
    return t;
  }
  f.addEventListener('submit', function (ev) {
    ev.preventDefault();
    if (busy) { return; }
    var parts = [];
    for (var i = 0; i < fields.length; i++) {
      var e = f.elements[fields[i]];
      var raw = e ? String(e.value).trim() : '';
      if (raw !== '' && !/^[0-9]{1,9}$/.test(raw)) { out.textContent = 'Whole numbers or empty only. Nothing was saved.'; return; }
      parts.push('"' + fields[i] + '":' + (raw === '' ? 0 : Number(raw)));
    }
    busy = go.disabled = true;
    out.textContent = 'Saving...';
    fetch('/projects/' + project + '/limits', { method: 'POST', headers: { 'Content-Type': 'application/json', 'X-Cirak-Console-Action': '1' },
      body: '{' + parts.join(',') + '}', credentials: 'same-origin', redirect: 'error' }).then(function (r) {
      return r.text().then(function (t) { return { ok: r.ok, status: r.status, text: t }; });
    }).then(function (res) {
      var body = null;
      try { body = JSON.parse(res.text); } catch (e) { body = null; }
      if (res.ok) { out.textContent = saved(body && body.applied); setTimeout(function () { window.location.reload(); }, 1500); return; }
      out.textContent = refusal(res.status, body) + ' Nothing was saved.';
    }).catch(function () {
      out.textContent = 'The console did not answer. Nothing was saved.';
    }).then(function () {
      busy = go.disabled = false;
    });
  });
}());
