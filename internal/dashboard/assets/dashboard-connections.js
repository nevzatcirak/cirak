(function () {
  'use strict';
  // ADR-038 A4 CN6 (D107): provider keys of a profile page. Set the key points the secret form at a name; Add a provider makes two requests (the secret, then the body).
  // A key is read from its field, the field is cleared at once, and the value travels only in the request body.
  var sets = document.querySelectorAll('button[data-setkey]');
  for (var i = 0; i < sets.length; i++) {
    (function (b) {
      var n = b.getAttribute('data-setkey') || '', sn = document.getElementById('pf-sname'), sv = document.getElementById('pf-svalue');
      if (!/^[a-z0-9_]{1,32}$/.test(n) || !sn || !sv) { return; }
      b.hidden = false;
      b.addEventListener('click', function () { sn.value = n; sv.focus(); });
    }(sets[i]));
  }
  var f = document.getElementById('pf-addprov'), msg = document.getElementById('pf-apmsg'), ta = document.getElementById('pf-ocbody');
  var prof = f ? f.getAttribute('data-profile') || '' : '';
  if (!f || !msg || !ta || !/^[a-z0-9-]{1,32}$/.test(prof)) { return; }
  var have = (f.getAttribute('data-secrets') || '').split(' '), go = document.getElementById('pf-ap-go'), busy = false;
  var off = 'Changes from the console are off in this deployment.';
  var why = { same_user: off, owner_unknown: off, stale: 'This profile changed meanwhile. Reload the page.' };
  function post(url, body) {
    return fetch(url, { method: 'POST', headers: { 'Content-Type': 'application/json', 'X-Cirak-Console-Action': '1' }, body: JSON.stringify(body), credentials: 'same-origin', redirect: 'error' }).then(function (r) {
      return r.text().then(function (t) {
        var j = {};
        try { j = JSON.parse(t) || {}; } catch (e) { j = {}; }
        return { ok: r.ok, v: j.version, why: why[j.reason] || 'Refused (' + r.status + ').' };
      });
    });
  }
  f.hidden = false;
  f.addEventListener('submit', function (ev) {
    ev.preventDefault();
    if (busy) { return; }
    var k = document.getElementById('pf-apkey'), v = String(k.value || ''), p = document.getElementById('pf-apname').value, x = document.getElementById('pf-apexp').value;
    k.value = '';
    if (p === 'custom') { p = document.getElementById('pf-apcustom').value; }
    var bad = !/^[a-z0-9][a-z0-9-]{0,23}$/.test(p) ? 'The provider id is 1 to 24 of a-z, 0-9 and -.' : !/^[\x21-\x7e]{1,1024}$/.test(v) ? 'A key is 1 to 1024 printable characters without spaces.' : x !== '' && !/^\d{4}-\d{2}-\d{2}$/.test(x) ? 'The date is not valid.' : '';
    if (bad) { msg.textContent = bad + ' Nothing was saved. The key was cleared: type it again.'; return; }
    var sn = p.replace(/-/g, '_') + '_key', s = { action: have.indexOf(sn) >= 0 ? 'replace' : 'set', value: v };
    v = '';
    if (x !== '') { s.expires = x; }
    busy = true;
    go.disabled = true;
    msg.textContent = 'Saving...';
    post('/profiles/' + prof + '/secrets/' + sn, s).then(function (a) {
      s = null;
      if (!a.ok || !(a.v >= 1)) { msg.textContent = a.why + ' Nothing was saved.'; return; }
      var j = null;
      try { j = JSON.parse(ta.defaultValue.trim() || 'null') || {}; } catch (e) { j = []; }
      if (typeof j !== 'object' || Array.isArray(j)) { msg.textContent = 'Key stored, not yet used by the body: the body could not be read.'; return; }
      j.provider = j.provider || {};
      j.provider[p] = j.provider[p] || {};
      j.provider[p].options = j.provider[p].options || {};
      j.provider[p].options.apiKey = { secret: sn };
      return post('/profiles/' + prof + '/opencode', { version: a.v, body: j }).then(function (b) {
        if (b.ok) { msg.textContent = 'Saved. Reloading...'; window.location.reload(); return; }
        msg.textContent = 'Key stored, not yet used by the body: ' + b.why + ' Add the reference to the body above.';
      });
    }).catch(function () {
      msg.textContent = 'The console did not answer. Check the Secrets card before trying again.';
    }).then(function () {
      busy = false;
      go.disabled = false;
    });
  });
}());
