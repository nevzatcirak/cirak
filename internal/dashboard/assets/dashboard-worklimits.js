(function () {
  'use strict';
  // LIMITS-IN-CONSOLE (D228): how long agents work. One form, one POST of whole numbers; the Bridge checks them again. The words are the form's own (data-*), written with textContent only.
  var d = document, f = d.getElementById('wl-form'), out = d.getElementById('wl-result');
  if (!f || !out) { return; }
  var a = f.dataset, act = f.getAttribute('action') || '', b = f.querySelector('button[type=submit]'), busy = false;
  if (!/^\/(work-limits|projects\/[a-z0-9][a-z0-9._-]{0,63}\/limits)$/.test(act)) { return; }
  if (b) { b.hidden = false; }
  function end(t) { out.textContent = t; busy = false; if (b) { b.disabled = false; } }
  f.addEventListener('submit', function (ev) {
    ev.preventDefault();
    if (busy) { return; }
    var parts = [], els = f.querySelectorAll('input[name]');
    for (var i = 0; i < els.length; i++) {
      var v = String(els[i].value).trim();
      if (!/^[a-z_]{1,20}$/.test(els[i].name) || (v !== '' && !/^[0-9]{1,9}$/.test(v))) { out.textContent = a.bad; return; }
      parts.push('"' + els[i].name + '":' + (v === '' ? 0 : Number(v)));
    }
    busy = true;
    if (b) { b.disabled = true; }
    out.textContent = a.saving;
    fetch(act, { method: 'POST', headers: { 'Content-Type': 'application/json', 'X-Cirak-Console-Action': '1' },
      body: '{' + parts.join(',') + '}', credentials: 'same-origin', redirect: 'error' }).then(function (r) {
      if (r.ok) { out.textContent = a.saved; setTimeout(function () { window.location.reload(); }, 1200); return; }
      end((r.status === 502 || r.status === 503 ? a.down : a.refused) + ' ' + a.none);
    }).catch(function () { end(a.down + ' ' + a.none); });
  });
}());
