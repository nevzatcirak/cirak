(function () {
  'use strict';
  // LIMITS-FORM/LIMITS-2 (ADR-022 A2 5.1): the limits form of one project: one POST of five whole numbers; the Bridge checks them again.
  var f = document.getElementById('pl-form');
  var out = document.getElementById('pl-result');
  var go = document.getElementById('pl-go');
  if (!f || !out || !go) { return; }
  var project = f.getAttribute('data-project') || '';
  if (!/^[a-z0-9][a-z0-9._-]{0,63}$/.test(project)) { return; }
  var fields = ['memory_mib', 'cpus', 'pids', 'disk_gib', 'max_runs'];
  var names = { memory_mib: 'memory', cpus: 'CPUs', pids: 'processes', disk_gib: 'disk', max_runs: 'agents at once' };
  var units = { memory_mib: ' MiB', disk_gib: ' GiB' };
  var busy = false;
  go.hidden = false;
  function num(n) { return typeof n === 'number' && n >= 0 && n < 1e10 ? String(Math.floor(n)) : ''; }
  function refusal(status, body) {
    var r = body && typeof body.reason === 'string' ? body.reason : '';
    var fld = body && names[body.field] ? body.field : '';
    if (r === 'over_ceiling' && fld && num(body.limit)) { return 'The ' + names[fld] + ' is over the ceiling of ' + num(body.limit) + (units[fld] || '') + '.'; }
    if (r === 'below_floor' && fld && num(body.limit)) { return 'The ' + names[fld] + ' must be at least ' + num(body.limit) + (units[fld] || '') + ' for a workspace to work.'; }
    if (r === 'host_full' && num(body.limit) && num(body.need)) { return 'The running workspaces would need ' + num(body.need) + ' MiB of memory together and the host allows ' + num(body.limit) + ' MiB. Lower the memory or stop a workspace.'; }
    if (r === 'no_template') { return 'No template is set (workspace.default_template), so the values cannot be checked.'; }
    if (r === 'limits_disabled') { return 'This Bridge runs no workspaces.'; }
    if (r === 'project_unknown') { return 'The Bridge no longer knows this project.'; }
    if (r === 'field' || r === 'range' || r === 'body' || r === 'json' || r === 'bad_value') { return 'Every value is a whole number from 0 up to its ceiling.'; }
    if (status === 502 || status === 503) { return 'The console cannot reach the Bridge for this.'; }
    return 'Refused (' + status + (/^[a-z][a-z0-9_]{0,40}$/.test(r) ? ', ' + r : '') + ').';
  }
  function saved(a) {
    var t = 'Saved.', n = a ? [num(a.now), num(a.waiting), num(a.failed)] : [];
    if (n[0] > 0) { t += ' Running workspaces changed now: ' + n[0] + '.'; }
    if (n[1] > 0) { t += ' Waiting for a stop and start (lower memory): ' + n[1] + '.'; }
    if (n[2] > 0) { t += ' Not changed now: ' + n[2] + ' (tried again at its start).'; }
    return t;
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
      var body = null;
      try { body = JSON.parse(res.text); } catch (e) { body = null; }
      if (res.ok) { out.textContent = saved(body && body.applied); setTimeout(function () { window.location.reload(); }, 1500); return; }
      out.textContent = refusal(res.status, body) + ' Nothing was saved.';
    }).catch(function () {
      out.textContent = 'The console did not answer. Nothing was saved.';
    }).then(function () {
      busy = false;
      go.disabled = false;
    });
  });
}());
