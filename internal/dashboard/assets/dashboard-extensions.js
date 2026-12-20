(function () {
  'use strict';
  // The worker extension page (D85 item 4). One button, one POST, to the console gate only: the gate checks the Origin, the secret, the identity and the
  // custom header, and the Bridge re-reads the observed file and refuses when it is not the one shown (the digest). Nothing here builds a URL from the
  // page except a worker name and a digest that match a closed pattern.
  var b = document.getElementById('ext-approve');
  var out = document.getElementById('ext-result');
  if (!b || !out) { return; }
  var worker = b.getAttribute('data-worker') || '';
  var digest = b.getAttribute('data-digest') || '';
  if (!/^[a-z0-9]{1,8}$/.test(worker) || !/^[0-9a-f]{64}$/.test(digest)) { return; }
  var words = {
    stale: 'The lists changed since this page loaded. Reload the page and review them again.',
    account_extensions_off: 'Account extensions are off for this worker.',
    no_observed_set: 'No refused start has been recorded.',
    nothing_to_approve: 'The approved set already matches.'
  };
  b.hidden = false;
  b.addEventListener('click', function () {
    b.disabled = true;
    out.textContent = 'Approving...';
    fetch('/workers/' + worker + '/extensions/approve', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json', 'X-Cirak-Console-Action': '1' },
      body: JSON.stringify({ digest: digest }),
      credentials: 'same-origin',
      redirect: 'error'
    }).then(function (r) {
      return r.text().then(function (t) { return { ok: r.ok, status: r.status, text: t }; });
    }).then(function (res) {
      var reason = '';
      try { reason = String(JSON.parse(res.text).reason || ''); } catch (e) { reason = ''; }
      if (res.ok) {
        out.textContent = 'Approved. Reloading...';
        window.location.reload();
        return;
      }
      out.textContent = words[reason] || ('Refused (' + res.status + '). Nothing was approved.');
      b.disabled = false;
    }).catch(function () {
      out.textContent = 'The console did not answer. Nothing was approved.';
      b.disabled = false;
    });
  });
}());
