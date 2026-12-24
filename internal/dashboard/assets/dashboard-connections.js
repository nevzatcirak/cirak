(function () {
  'use strict';
  // ADR-038 A4 CN6 (D107)
  function $(id) { return document.getElementById(id); }
  var sets = document.querySelectorAll('button[data-setkey]');
  for (var i = 0; i < sets.length; i++) {
    (function (b) {
      var n = b.getAttribute('data-setkey') || '', sn = $('pf-sname'), sv = $('pf-svalue');
      if (!/^[a-z0-9_]{1,32}$/.test(n) || !sn || !sv) { return; }
      b.hidden = false;
      b.addEventListener('click', function () { sn.value = n; sv.focus(); });
    }(sets[i]));
  }
  var f = $('pf-addprov'), msg = $('pf-apmsg'), ta = $('pf-ocbody');
  var prof = f ? f.getAttribute('data-profile') || '' : '', ver = f ? +f.getAttribute('data-version') : 0;
  if (!f || !msg || !ta || !/^[a-z0-9-]{1,32}$/.test(prof)) { return; }
  var have = (f.getAttribute('data-secrets') || '').split(' '), go = $('pf-ap-go'), busy = false;
  var off = 'Changes from the console are off in this deployment.', why = { same_user: off, owner_unknown: off, stale: 'This profile changed meanwhile. Reload the page.' };
  function own(o, k) { return Object.prototype.hasOwnProperty.call(o, k); }
  function sub(o, k) { var v = own(o, k) ? o[k] : {}; return v && typeof v === 'object' && !Array.isArray(v) ? v : null; }
  function post(url, body) {
    return fetch(url, { method: 'POST', headers: { 'Content-Type': 'application/json', 'X-Cirak-Console-Action': '1' }, body: JSON.stringify(body), credentials: 'same-origin', redirect: 'error' }).then(function (r) {
      return r.text().then(function (t) {
        var j = {};
        try { j = JSON.parse(t) || {}; } catch (e) { j = {}; }
        return { ok: r.ok, v: j.version, why: own(why, j.reason) ? why[j.reason] : 'Refused (' + r.status + ').' };
      });
    });
  }
  f.hidden = false;
  f.addEventListener('submit', function (ev) {
    ev.preventDefault();
    if (busy) { return; }
    var k = $('pf-apkey'), v = String(k.value || ''), p = $('pf-apname').value, x = $('pf-apexp').value;
    k.value = '';
    if (p === 'custom') { p = $('pf-apcustom').value; }
    var j, bad = !/^[a-z0-9][a-z0-9-]{0,23}$/.test(p) ? 'The provider id is 1 to 24 of a-z, 0-9 and -.' : !/^[\x21-\x7e]{1,1024}$/.test(v) ? 'A key is 1 to 1024 printable characters without spaces.' : x !== '' && !/^\d{4}-\d{2}-\d{2}$/.test(x) ? 'The date is not valid.' : '';
    try { j = JSON.parse(ta.defaultValue.trim() || '{}'); } catch (e) { j = 0; }
    j = sub({ j: j }, 'j');
    var pr = j && sub(j, 'provider'), pv = pr && sub(pr, p), op = pv && sub(pv, 'options');
    if (!bad && !op) { bad = 'The body above could not be read.'; }
    if (bad) { msg.textContent = bad + ' Nothing was saved. Type the key again.'; return; }
    var sn = p.replace(/-/g, '_') + '_key', s = { action: have.indexOf(sn) >= 0 ? 'replace' : 'set', value: v }, ak = own(op, 'apiKey') && op.apiKey && op.apiKey.secret;
    v = '';
    if (s.action === 'replace' && ak !== sn) { msg.textContent = 'A secret named ' + sn + ' already exists and this provider does not use it. Nothing was saved. Replace it in the Secrets card.'; return; }
    if (x !== '') { s.expires = x; }
    busy = true;
    go.disabled = true;
    msg.textContent = 'Saving...';
    post('/profiles/' + prof + '/secrets/' + sn, s).then(function (a) {
      s = null;
      if (!a.ok || !(a.v >= 1)) { msg.textContent = a.why + ' Nothing was saved.'; return; }
      if (a.v !== ver + 1) { msg.textContent = 'Key stored; this profile changed meanwhile. Reload the page and add the reference.'; return; }
      op.apiKey = { secret: sn };
      pv.options = op;
      pr[p] = pv;
      j.provider = pr;
      return post('/profiles/' + prof + '/opencode', { version: a.v, body: j }).then(function (b) {
        if (b.ok) { msg.textContent = 'Saved.'; window.location.reload(); return; }
        msg.textContent = 'Key stored, not yet used by the body: ' + b.why;
      });
    }).catch(function () {
      msg.textContent = 'No answer. Check the Secrets card before trying again.';
    }).then(function () {
      busy = false;
      go.disabled = false;
    });
  });
}());
