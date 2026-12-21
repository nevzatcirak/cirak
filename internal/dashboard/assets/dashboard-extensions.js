(function () {
  'use strict';
  // D85 item 4, D91: one POST to the gate per page; every value is checked again there.
  var b = document.getElementById('ext-approve') || document.getElementById('wk-add');
  var out = document.getElementById('ext-result') || document.getElementById('wk-result');
  if (!b || !out) { return; }
  var words = {
    stale: 'The lists changed since this page loaded. Reload the page and review them again.',
    account_extensions_off: 'Account extensions are off for this worker.',
    no_observed_set: 'No refused start has been recorded.',
    nothing_to_approve: 'The approved set already matches.'
  };
  var did = b.id === 'wk-add' ? 'added' : 'approved';
  function send(url, body, done) {
    b.disabled = true;
    out.textContent = 'Working...';
    fetch(url, {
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
      if (res.ok) { done(); return; }
      out.textContent = words[reason] || ('Refused (' + res.status + '). Nothing was ' + did + '.');
      b.disabled = false;
    }).catch(function () {
      out.textContent = 'The console did not answer. Nothing was ' + did + '.';
      b.disabled = false;
    });
  }
  if (b.id === 'wk-add') {
    var f = function (id) { return (document.getElementById(id) || {}).value || ''; };
    b.hidden = false;
    b.addEventListener('click', function () {
      var name = f('wk-name'), repo = f('wk-repo'), from = f('wk-from');
      if (!/^[a-z0-9]{1,8}$/.test(name) || !/^[^\/]{1,39}\/[^\/]{1,100}$/.test(repo)) { out.textContent = 'Bad name or repo.'; return; }
      var body = { name: name, repo: repo };
      if (from) { body.gh_from = from; }
      send('/workers/add', body, function () { window.location.pathname = '/workers/add/' + name; });
    });
    return;
  }
  var worker = b.getAttribute('data-worker') || '';
  var digest = b.getAttribute('data-digest') || '';
  if (!/^[a-z0-9]{1,8}$/.test(worker) || !/^[0-9a-f]{64}$/.test(digest)) { return; }
  b.hidden = false;
  b.addEventListener('click', function () {
    send('/workers/' + worker + '/extensions/approve', { digest: digest }, function () {
      out.textContent = 'Approved. Reloading...';
      window.location.reload();
    });
  });
}());
