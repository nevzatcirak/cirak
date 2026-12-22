(function () {
  'use strict';
  // ADR-038 A2 HP1, D94: the profile forms. One POST per change, to the gate, which checks every value again.
  // A secret value is read from its field, the field is cleared at once, and the value travels only in the request body.
  var out = document.getElementById('pf-result');
  if (!out) { return; }
  var name = /^[a-z0-9-]{1,32}$/;
  var words = {
    stale: 'This profile changed since the page loaded. Reload the page, check the values and try again.',
    exists: 'A secret of this name was set meanwhile. Reload the page and replace it instead.',
    no_such_secret: 'That secret is gone. Reload the page.',
    not_found: 'This profile is gone. Reload the page.',
    too_many: 'The store holds the most profiles it can.',
    name: 'The profile name is 1 to 32 of a-z, 0-9 and -.',
    secret_name: 'The secret name is 1 to 32 of a-z, 0-9 and _.',
    field: 'A field is not valid: the description and the git name are plain text, the model and the email have their usual shape.',
    value: 'A secret value is 1 to 1024 printable characters without spaces.',
    expiry: 'The expiry date is not valid.',
    same_user: 'Changes from the console are off in this deployment.',
    owner_unknown: 'Changes from the console are off in this deployment.',
    path: 'Profile changes are not configured on this console.'
  };
  var busy = false;
  function val(id) { var e = document.getElementById(id); return e ? String(e.value || '') : ''; }
  function say(t, cleared) { out.textContent = t + ' Nothing was saved.' + (cleared ? ' The value was cleared: type it again.' : ''); }
  function send(url, body, b, cleared) {
    if (busy) { return; }
    busy = true;
    if (b) { b.disabled = true; }
    out.textContent = 'Saving...';
    var text = JSON.stringify(body);
    body = null;
    fetch(url, {
      method: 'POST',
      headers: { 'Content-Type': 'application/json', 'X-Cirak-Console-Action': '1' },
      body: text,
      credentials: 'same-origin',
      redirect: 'error'
    }).then(function (r) {
      return r.text().then(function (t) { return { ok: r.ok, status: r.status, text: t }; });
    }).then(function (res) {
      if (res.ok) { out.textContent = 'Saved. Reloading...'; window.location.reload(); return; }
      var reason = '';
      try { reason = String(JSON.parse(res.text).reason || ''); } catch (e) { reason = ''; }
      say(words[reason] || ('Refused (' + res.status + ').'), cleared);
    }).catch(function () {
      say('The console did not answer.', cleared);
    }).then(function () {
      busy = false;
      if (b) { b.disabled = false; }
    });
    text = '';
  }
  function fieldsForm(id) {
    var f = document.getElementById(id);
    if (!f) { return; }
    var ver = Number(f.getAttribute('data-version'));
    var fixed = f.getAttribute('data-profile');
    if (!(ver >= 0) || Math.floor(ver) !== ver || (fixed !== null && !name.test(fixed))) { return; }
    var b = document.getElementById(id + '-go');
    if (b) { b.hidden = false; }
    f.addEventListener('submit', function (ev) {
      ev.preventDefault();
      var p = fixed === null ? val('pf-name') : fixed;
      if (!name.test(p)) { say(words.name); return; }
      send('/profiles/' + p, { version: ver, description: val('pf-description'), model: val('pf-model'), git_name: val('pf-git-name'), git_email: val('pf-git-email') }, b);
    });
  }
  fieldsForm('pf-fields');
  fieldsForm('pf-create');
  var s = document.getElementById('pf-secret');
  var prof = s ? s.getAttribute('data-profile') || '' : '';
  if (!s || !name.test(prof)) { return; }
  var have = (s.getAttribute('data-secrets') || '').split(' ');
  var sb = document.getElementById('pf-secret-go');
  if (sb) { sb.hidden = false; }
  s.addEventListener('submit', function (ev) {
    ev.preventDefault();
    var field = document.getElementById('pf-svalue');
    var v = field ? String(field.value || '') : '';
    if (field) { field.value = ''; }
    var n = val('pf-sname'), exp = val('pf-sexp');
    if (!/^[a-z0-9_]{1,32}$/.test(n) || /[0-9a-f]{16}/.test(n)) { say(words.secret_name, true); return; }
    if (!/^[\x21-\x7e]{1,1024}$/.test(v)) { say(words.value, true); return; }
    if (exp !== '' && !/^\d{4}-\d{2}-\d{2}$/.test(exp)) { say(words.expiry, true); return; }
    var body = { action: have.indexOf(n) >= 0 ? 'replace' : 'set', value: v };
    v = '';
    if (exp !== '') { body.expires = exp; }
    send('/profiles/' + prof + '/secrets/' + n, body, sb, true);
  });
  var dels = document.querySelectorAll('button[data-delete]');
  for (var i = 0; i < dels.length; i++) {
    (function (b) {
      var n = b.getAttribute('data-delete') || '';
      if (!/^[a-z0-9_]{1,32}$/.test(n)) { return; }
      b.hidden = false;
      b.addEventListener('click', function () {
        if (!window.confirm('Delete the secret ' + n + ' of profile ' + prof + '?')) { return; }
        send('/profiles/' + prof + '/secrets/' + n, { action: 'delete' }, b);
      });
    }(dels[i]));
  }
}());
