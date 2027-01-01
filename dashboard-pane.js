// Cirak dashboard: Settings beside its list (LAYOUT-1, D248). On a wide screen a link with data-pane shows the page it points to in #pane, the list staying at the left; on a phone, without this script, or when anything fails, the link is the page it always was.
(function () {
  'use strict';
  var doc = document, pane = doc.getElementById('pane'), wide = window.matchMedia ? window.matchMedia('(min-width: 64rem)') : null, cur = null;
  if (!pane || !wide || typeof window.DOMParser !== 'function') { return; }
  var skip = /\/(theme|dashboard-pane)\.js$/;
  function clear(e) { while (e.firstChild) { e.removeChild(e.firstChild); } }
  function show(a, page) {
    var main = page.getElementById('content'), n, i, s, src, sc;
    if (!main) { throw new Error('no page'); }
    clear(pane);
    for (n = main.firstChild; n; n = n.nextSibling) {
      if (n.nodeType === 1 && n.id !== 'stale' && n.tagName !== 'SCRIPT') { pane.appendChild(doc.importNode(n, true)); }
    }
    if (cur) { cur.removeAttribute('aria-current'); }
    cur = a; a.setAttribute('aria-current', 'page'); pane.hidden = false;
    s = page.querySelectorAll('script[src]');
    for (i = 0; i < s.length; i++) {
      src = s[i].getAttribute('src');
      if (src && src.charAt(0) === '/' && src.charAt(1) !== '/' && !skip.test(src) && !(window.cirakDash && /\/dashboard\.js$/.test(src))) {
        sc = doc.createElement('script'); sc.src = src; sc.async = false; pane.appendChild(sc);
      }
    }
  }
  function open(a, auto) {
    fetch(a.href, { credentials: 'same-origin', redirect: 'error', headers: { Accept: 'text/html' } }).then(function (r) {
      if (!r.ok) { throw new Error('status'); }
      return r.text();
    }).then(function (t) { show(a, new window.DOMParser().parseFromString(t, 'text/html')); }).catch(function () { if (!auto) { window.location.assign(a.href); } });
  }
  doc.addEventListener('click', function (e) {
    var a = e.target && e.target.closest ? e.target.closest('a[data-pane]') : null;
    if (!a || !wide.matches || e.defaultPrevented || e.button || e.metaKey || e.ctrlKey || e.shiftKey || e.altKey) { return; }
    e.preventDefault();
    open(a, false);
  });
  // LAYOUT-5 (D254): on a wide screen nobody has chosen yet, the first setting is open beside the list (a failure leaves the page as it is)
  var first = doc.querySelector('a[data-pane]');
  if (first && wide.matches && !cur) { open(first, true); }
}());
