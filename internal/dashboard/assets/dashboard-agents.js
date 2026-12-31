(function () {
  'use strict';
  // ARCHIVE-PAGES (#2722, D213): G-Archive and G-Cleanup. Nothing is typed: the page is the second yes. Its rows are archived one after another, each with ONE POST of {"confirm":agent}
  // (AGENT-ARCHIVE-BTN's call; the Bridge checks everything again). A refused one says why beside its name and the next goes on; no answer stops the rest. The words are the page's (data-words).
  var ID = /^ws_[a-z2-7]{26}$/, AG = /^[a-z][a-z0-9-]{0,15}$/, WD = /^workspace_[a-z0-9_]{1,40}$/;
  var go = document.querySelector('button[data-arch-go]'), list = document.querySelector('[data-arch-list]');
  if (!go || !list) { return; }
  var W = {};
  try { W = JSON.parse(list.getAttribute('data-words') || '{}') || {}; } catch (e) { W = {}; }
  function w(k) { return typeof W[k] === 'string' ? W[k] : k; }
  var rows = [];
  Array.prototype.forEach.call(list.querySelectorAll('[data-arch-row]'), function (li) {
    var id = li.getAttribute('data-ws') || '', ag = li.getAttribute('data-agent') || '', out = li.querySelector('[data-arch-out]');
    if (ID.test(id) && AG.test(ag) && out) { rows.push({ id: id, ag: ag, out: out, tick: li.querySelector('[data-arch-tick]') }); }
  });
  if (!rows.length) { return; }
  // FIX-2847 (D235): the yes covers exactly the ticked rows; a row without a box (G-Archive's one agent) is always one of them.
  function picked() { return rows.filter(function (r) { return !r.tick || r.tick.checked; }); }
  function count() {
    var n = picked().length;
    go.disabled = !n;
    go.textContent = n === 1 ? w('go1') : n ? w('goN').replace('{n}', n) : w('go0');
  }
  rows.forEach(function (r) { if (r.tick) { r.tick.addEventListener('change', count); } });
  var end = document.querySelector('[data-arch-end]');
  function one(i) {
    if (i >= rows.length) { if (end) { end.textContent = w('end'); } return; }
    var r = rows[i];
    r.out.textContent = w('working');
    fetch('/workspaces/' + r.id + '/agents/' + r.ag + '/archive', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json', 'X-Cirak-Console-Action': '1' },
      body: JSON.stringify({ confirm: r.ag }),
      credentials: 'same-origin',
      redirect: 'error'
    }).then(function (res) {
      return res.text().then(function (t) { return { ok: res.ok, status: res.status, text: t }; });
    }).then(function (res) {
      if (res.ok) {
        r.out.textContent = w('done');
      } else {
        var k = '';
        try { k = String(JSON.parse(res.text).reason || ''); } catch (e) { k = ''; }
        if (WD.test(k) && typeof W[k] === 'string') { r.out.textContent = W[k]; }
        else if (res.status === 502 || res.status === 503) { r.out.textContent = w('bridge'); }
        else { r.out.textContent = w('no') + ' (' + res.status + (WD.test(k) ? ', ' + k : '') + ')'; }
      }
      one(i + 1);
    }, function () { r.out.textContent = w('quiet'); });
  }
  go.addEventListener('click', function () {
    if (go.disabled || !picked().length) { return; }
    go.disabled = true;
    rows.forEach(function (r) { if (r.tick) { r.tick.disabled = true; } });
    rows = picked();
    one(0);
  });
}());
