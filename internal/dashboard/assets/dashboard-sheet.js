// Cirak dashboard: the sheet (LAYOUT-1, D248). A link with data-sheet opens the page it points to in a <dialog> when this runs; without it (or when anything fails) the link is the page it always was.
(function () {
  'use strict';
  var doc = document, dlg = null, body = null, head = null, opener = null, wrote = false;
  if (typeof doc.createElement('dialog').showModal !== 'function' || typeof window.DOMParser !== 'function') { return; }
  var skip = /\/(theme|dashboard-sheet)\.js$/;
  function mk(tag, cls, text) { var e = doc.createElement(tag); e.className = cls; e.textContent = text; return e; }
  function clear(e) { while (e.firstChild) { e.removeChild(e.firstChild); } }
  // a write the sheet's page makes (anything but a GET) is marked here; the page behind is then read again, or the link's own back address is opened when it has one
  var plain = window.fetch;
  if (typeof plain === 'function') { window.fetch = function (u, o) { if (dlg && dlg.open && o && o.method && String(o.method).toUpperCase() !== 'GET') { wrote = true; } return plain.apply(this, arguments); }; }
  function back(a) { var b = a && a.getAttribute('data-back'); return b && b.charAt(0) === '/' && b.charAt(1) !== '/' ? b : ''; }
  function shut() { if (dlg && dlg.open) { dlg.close(); } }
  function make(label) {
    var close = mk('button', 'btn btn--plain', '×'), h = mk('h2', '', '');
    dlg = mk('dialog', 'sheet', '');
    head = mk('div', 'sheet-head', ''); body = mk('div', 'sheet-body', '');
    close.type = 'button'; close.setAttribute('aria-label', label);
    close.addEventListener('click', shut);
    head.appendChild(h); head.appendChild(close);
    var inner = mk('div', 'sheet-in', ''); inner.appendChild(head); inner.appendChild(body); dlg.appendChild(inner);
    dlg.addEventListener('click', function (e) { if (e.target === dlg) { shut(); } });
    dlg.addEventListener('close', function () {
      clear(body);
      var opener0 = opener; opener = null;
      if (wrote) { wrote = false; if (back(opener0)) { window.location.assign(back(opener0)); } else { window.location.reload(); } return; }
      if (opener0 && opener0.focus) { opener0.focus(); }
    });
    doc.body.appendChild(dlg);
    var css = doc.createElement('link'); css.rel = 'stylesheet'; css.href = '/dashboard-sheet.css'; doc.head.appendChild(css);
  }
  function show(a, page) {
    var main = page.getElementById('content'), t = main && main.querySelector('h1'), n, i, s;
    if (!main) { throw new Error('no page'); }
    if (!dlg) { make(a.getAttribute('data-sheet') || 'Close'); }
    head.firstChild.textContent = t ? t.textContent : a.textContent;
    clear(body);
    for (n = main.firstChild; n; n = n.nextSibling) {
      if (n.nodeType === 1 && n !== t && n.id !== 'stale' && n.tagName !== 'SCRIPT') { body.appendChild(doc.importNode(n, true)); }
    }
    opener = a; wrote = false; dlg.showModal();
    s = page.querySelectorAll('script[src]');
    for (i = 0; i < s.length; i++) {
      var src = s[i].getAttribute('src');
      if (src && src.charAt(0) === '/' && src.charAt(1) !== '/' && !skip.test(src) && !(window.cirakDash && /\/dashboard\.js$/.test(src))) {
        var sc = doc.createElement('script'); sc.src = src; sc.async = false; body.appendChild(sc);
      }
    }
  }
  doc.addEventListener('click', function (e) {
    var a = e.target && e.target.closest ? e.target.closest('a[data-sheet]') : null;
    if (!a || e.defaultPrevented || e.button || e.metaKey || e.ctrlKey || e.shiftKey || e.altKey) { return; }
    e.preventDefault();
    fetch(a.href, { credentials: 'same-origin', redirect: 'error', headers: { Accept: 'text/html' } }).then(function (r) {
      if (!r.ok) { throw new Error('status'); }
      return r.text();
    }).then(function (t) { show(a, new window.DOMParser().parseFromString(t, 'text/html')); }).catch(function () { window.location.assign(a.href); });
  });
}());
