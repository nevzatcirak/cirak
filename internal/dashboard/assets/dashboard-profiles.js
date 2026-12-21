(function () {
  'use strict';
  // The harness profile page (ADR-038 A2 HP1). Two forms and the delete buttons, each ONE POST to the console gate only. A secret value is read from its
  // password field into the request body once and the field is emptied at once; it is never put in a URL, a data attribute, a log or the page text. The
  // names are checked against the closed patterns before any URL is built.
  var fields = document.getElementById('pf-fields');
  var secret = document.getElementById('pf-secret');
  if (!fields || !secret) { return; }
  var profile = fields.getAttribute('data-profile') || '';
  if (!/^[a-z0-9-]{1,32}$/.test(profile)) { return; }
  var words = {
    stale: 'The profile changed since this page loaded. Reload the page and try again.',
    exists: 'That secret already exists. Use Replace.',
    no_such_secret: 'That secret does not exist. Use Set.',
    too_many: 'Too many secrets or profiles.',
    value: 'The value must be 1 to 1024 printable characters without a space.',
    expiry: 'The expiry must be a future date within ten years.',
    field: 'A field is too long or has a character that is not allowed.',
    secret_name: 'The secret name is 1 to 32 characters of a-z, 0-9 and _.',
    same_user: 'Changes are off in this deployment.', owner_unknown: 'Changes are off in this deployment.'
  };
  function post(path, body, out, done) {
    out.textContent = 'Saving...';
    fetch(path, {
      method: 'POST',
      headers: { 'Content-Type': 'application/json', 'X-Cirak-Console-Action': '1' },
      body: JSON.stringify(body),
      credentials: 'same-origin',
      redirect: 'error'
    }).then(function (r) {
      return r.text().then(function (t) { return { ok: r.ok, status: r.status, text: t }; });
    }).then(function (res) {
      var reason = '';
      try { reason = String(JSON.parse(res.text).reason || ''); } catch (e) { reason = ''; }
      if (res.ok) { out.textContent = 'Saved. Reloading...'; window.location.reload(); return; }
      out.textContent = words[reason] || ('Refused (' + res.status + '). Nothing was changed.');
      done();
    }).catch(function () {
      out.textContent = 'The console did not answer. Nothing was changed.';
      done();
    });
  }
  var fOut = document.getElementById('pf-fields-result');
  var sOut = document.getElementById('pf-secret-result');
  var save = document.getElementById('pf-save');
  fields.addEventListener('submit', function (ev) {
    ev.preventDefault();
    var version = parseInt(fields.getAttribute('data-version') || '', 10);
    if (!(version >= 1)) { return; }
    save.disabled = true;
    post('/profiles/' + profile, {
      version: version,
      description: document.getElementById('pf-description').value,
      model: document.getElementById('pf-model').value,
      git_name: document.getElementById('pf-git-name').value,
      git_email: document.getElementById('pf-git-email').value
    }, fOut, function () { save.disabled = false; });
  });
  function secretAction(action) {
    var nameEl = document.getElementById('pf-sname');
    var valueEl = document.getElementById('pf-svalue');
    var expEl = document.getElementById('pf-sexpires');
    var name = nameEl.value;
    if (!/^[a-z0-9_]{1,32}$/.test(name)) { sOut.textContent = words.secret_name; return; }
    var body = { action: action, value: valueEl.value };
    if (expEl.value) { body.expires = expEl.value; }
    valueEl.value = '';
    post('/profiles/' + profile + '/secrets/' + name, body, sOut, function () {});
  }
  secret.addEventListener('submit', function (ev) { ev.preventDefault(); secretAction('set'); });
  var rep = document.getElementById('pf-replace');
  if (rep) { rep.addEventListener('click', function () { secretAction('replace'); }); }
  var dels = document.querySelectorAll('.pf-del');
  for (var i = 0; i < dels.length; i++) {
    (function (b) {
      var name = b.getAttribute('data-secret') || '';
      if (!/^[a-z0-9_]{1,32}$/.test(name)) { return; }
      b.hidden = false;
      b.addEventListener('click', function () {
        b.disabled = true;
        post('/profiles/' + profile + '/secrets/' + name, { action: 'delete' }, sOut, function () { b.disabled = false; });
      });
    })(dels[i]);
  }
}());
