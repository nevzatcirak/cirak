(function () {
  'use strict';
  // ADR-038 A2 HP1, D94: the profile forms. One POST per change, to the gate, which checks every value again.
  // A secret value is read from its field, the field is cleared at once, and the value travels only in the request body.
  var R = document.getElementById('pf-result'), out = R;
  if (!R) { return; }
  var name = /^[a-z0-9-]{1,32}$/;
  var words = {
    stale: 'This profile changed since the page loaded. Reload the page, check the values and try again.',
    exists: 'A secret of this name was set meanwhile. Reload the page and replace it instead.',
    no_such_secret: 'A secret named here is not held by this profile. Reload the page.',
    not_found: 'This profile is gone. Reload the page.',
    too_many: 'The store holds the most profiles it can.',
    name: 'The profile name is 1 to 32 of a-z, 0-9 and -.',
    secret_name: 'The secret name is 1 to 32 of a-z, 0-9 and _.',
    field: 'A field is not valid: the description and the git name are plain text, the model and the email have their usual shape.',
    value: 'A secret value is 1 to 1024 printable characters without spaces.',
    expiry: 'The expiry date is not valid.',
    same_user: 'Changes from the console are off in this deployment.',
    owner_unknown: 'Changes from the console are off in this deployment.',
    path: 'Profile changes are not configured on this console.',
    connect_busy: 'Another profile is connecting GitHub right now.',
    json: 'The body is not accepted: it must be the closed shape (model, small_model, provider with name, options and models, agent with description, model, prompt and temperature), with every key a reference to a secret of this profile. Permission, tool and mode keys, and any other key, are refused.'
  };
  var busy = false;
  function val(id) { var e = document.getElementById(id); return e ? String(e.value || '') : ''; }
  function say(t, cleared) { out.textContent = t + ' Nothing was saved.' + (cleared ? ' The value was cleared: type it again.' : ''); }
  function send(url, body, b, cleared) {
    if (busy) { return; }
    busy = true;
    if (b) { b.disabled = true; }
    out.textContent = 'Saving...';
    var text = typeof body === 'string' ? body : JSON.stringify(body);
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
      if ((!reason || reason === 'opencode_invalid') && res.status === 400 && out !== R) { reason = 'json'; }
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
      out = R;
      var p = fixed === null ? val('pf-name') : fixed;
      if (!name.test(p)) { say(words.name); return; }
      send('/profiles/' + p, { version: ver, description: val('pf-description'), model: val('pf-model'), git_name: val('pf-git-name'), git_email: val('pf-git-email') }, b);
    });
  }
  fieldsForm('pf-fields');
  fieldsForm('pf-create');
  var oc = document.getElementById('pf-oc'), ta = document.getElementById('pf-ocbody'), om = document.getElementById('pf-ocmsg');
  if (oc && ta && om && name.test(oc.getAttribute('data-profile') || '') && Number(oc.getAttribute('data-version')) >= 0 && Math.floor(Number(oc.getAttribute('data-version'))) === Number(oc.getAttribute('data-version'))) {
    var op = oc.getAttribute('data-profile'), ov = Number(oc.getAttribute('data-version'));
    ['pf-oc-go', 'pf-occlear', 'pf-ocins'].forEach(function (id) { var e = document.getElementById(id); if (e) { e.hidden = false; } });
    var lit = function (v) {
      var r = 0;
      if (v !== null && typeof v === 'object') {
        Object.keys(v).forEach(function (k) {
          var x = v[k];
          if (k === 'apiKey' && (x === null || typeof x !== 'object' || Array.isArray(x))) { v[k] = { secret: '' }; r = 2; }
          else if (k === 'secret' && /^claude_(oauth_token|credentials)$/.test(x)) { r = Math.max(r, 1); }
          else { r = Math.max(r, lit(x)); }
        });
      }
      return r;
    };
    var put = function (text) {
      out = om;
      send('/profiles/' + op + '/opencode', '{"version":' + ov + ',"body":' + text + '}', document.getElementById('pf-oc-go'));
    };
    oc.addEventListener('submit', function (ev) {
      ev.preventDefault();
      out = om;
      var t = ta.value.trim(), j = null;
      if (t !== '') { try { j = JSON.parse(t); } catch (e) { say('The body is not valid JSON.'); return; } }
      if (j !== null && (typeof j !== 'object' || Array.isArray(j))) { ta.value = ''; say('The body must be one JSON object of the closed shape.'); return; }
      var w = lit(j);
      if (w === 2) {
        ta.value = JSON.stringify(j, null, 2);
        say('A provider key is never typed here: it was removed from the field. Set the key as a secret below and refer to it as {"secret":"name"}.');
        return;
      }
      if (w === 1) { say('A key cannot refer to a secret that holds a harness login.'); return; }
      put(j === null ? 'null' : JSON.stringify(j));
    });
    var cl = document.getElementById('pf-occlear');
    if (cl) { cl.addEventListener('click', function () { out = om; if (window.confirm('Clear the OpenCode body of profile ' + op + '?')) { put('null'); } }); }
    var ins = document.getElementById('pf-ocins'), pick = document.getElementById('pf-ocref');
    if (ins && pick) {
      ins.addEventListener('click', function () {
        ta.setRangeText('{"secret":"' + pick.value + '"}', ta.selectionStart, ta.selectionEnd, 'end');
      });
    }
  }
  var gc = document.getElementById('pf-connect'), gp = gc ? gc.getAttribute('data-profile') || '' : '';
  if (name.test(gp)) {
    ['go', 'cancel'].forEach(function (k) {
      var b = document.getElementById('pf-gh-' + k);
      if (!b) { return; }
      b.hidden = false;
      b.addEventListener('click', function () { out = R; send('/profiles/' + gp + '/connect/github' + (k === 'go' ? '' : '/cancel'), '{}', b); });
    });
    if (gc.hasAttribute('data-waiting')) { window.setTimeout(function () { window.location.reload(); }, 5000); }
  }
  var s = document.getElementById('pf-secret');
  var prof = s ? s.getAttribute('data-profile') || '' : '';
  if (!s || !name.test(prof)) { return; }
  var have = (s.getAttribute('data-secrets') || '').split(' ');
  var sb = document.getElementById('pf-secret-go');
  if (sb) { sb.hidden = false; }
  s.addEventListener('submit', function (ev) {
    ev.preventDefault();
    out = R;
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
        out = R;
        if (!window.confirm('Delete the secret ' + n + ' of profile ' + prof + '?')) { return; }
        send('/profiles/' + prof + '/secrets/' + n, { action: 'delete' }, b);
      });
    }(dels[i]));
  }
}());
