// SETTINGS-S5 (task #2941, D200, D202): the Change of one setting of the free class. One POST of {"key","value"} with the console's action header, the value of the setting's kind; textContent
// only; the words are the page's own (its language). The Bridge decides and checks everything again; one change waits for the next start at a time.
(function () {
  'use strict';
  var d = document, wl = d.getElementById('sk-words'), W = null;
  if (!wl) { return; }
  try { W = JSON.parse(wl.getAttribute('data-words') || ''); } catch (e) { W = null; }
  if (!W || typeof W !== 'object') { return; }
  function w(k) { return typeof W[k] === 'string' ? W[k] : ''; }
  var KEY = /^[a-z][a-z0-9_]{0,40}(\.[a-z][a-z0-9_]{0,40}){0,3}$/, WORD = /^[a-z][a-z0-9_]{0,40}$/, busy = false;
  function valueOf(kind, raw) {
    if (kind === 'bool') { return raw === '1' ? true : raw === '0' ? false : null; }
    if (kind === 'int') { var t = raw.trim(); return /^-?(0|[1-9][0-9]{0,14})$/.test(t) ? Number(t) : null; }
    if (kind === 'text') { return raw.trim(); }
    if (kind === 'list') {
      var out = [];
      raw.split('\n').forEach(function (s) { s = s.trim(); if (s) { out.push(s); } });
      return out;
    }
    return null;
  }
  function said(status, body) {
    var r = body && typeof body.reason === 'string' ? body.reason : '';
    if (WORD.test(r) && w('r.' + r)) { return w('r.' + r); }
    if (status === 502 || status === 504) { return w('unreachable'); }
    return w('refused').replace('{0}', String(status) + (WORD.test(r) ? ', ' + r : ''));
  }
  var forms = d.querySelectorAll('form.skform');
  Array.prototype.forEach.call(forms, function (f) {
    var key = f.getAttribute('data-key') || '', kind = f.getAttribute('data-kind') || '';
    var v = f.querySelector('[name="v"]'), go = f.querySelector('button'), out = d.getElementById(String(f.id).replace(/-form$/, '') + '-out');
    if (!KEY.test(key) || !v || !go || !out) { return; }
    f.addEventListener('submit', function (ev) {
      ev.preventDefault();
      if (busy) { return; }
      var val = valueOf(kind, String(v.value));
      if (val === null) { out.textContent = w('r.invalid_value') + w('nothing'); return; }
      busy = go.disabled = true;
      out.textContent = w('saving');
      fetch('/settings/change', { method: 'POST', headers: { 'Content-Type': 'application/json', 'X-Cirak-Console-Action': '1' },
        body: JSON.stringify({ key: key, value: val }), credentials: 'same-origin', redirect: 'error' }).then(function (r) {
        return r.text().then(function (t) { return { ok: r.ok, status: r.status, text: t }; });
      }).then(function (res) {
        if (res.ok) { out.textContent = w('saved'); return; } // the change waits for the next start: no other is sent from this page
        var body = null;
        try { body = JSON.parse(res.text); } catch (e) { body = null; }
        out.textContent = said(res.status, body) + w('nothing');
        busy = go.disabled = false;
      }).catch(function () {
        out.textContent = w('network');
        busy = go.disabled = false;
      });
    });
  });
}());
