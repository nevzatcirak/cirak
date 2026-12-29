(function () {
'use strict';
// CONSOLE-S4, FIT-6: times in the reader's zone, 24 h (no script: UTC). Zone known: "UTC" goes, the UTC day (D182) says its start.
var d = document, i, e, v, H = { hour: '2-digit', minute: '2-digit', hourCycle: 'h23' }, D = { year: 'numeric', month: '2-digit', day: '2-digit' };
for (v in H) { D[v] = H[v]; }
function f(s, o) { var t = new Date(s); return isNaN(t) ? '' : t.toLocaleString(undefined, o || H); }
function g(x, n) { return x.getAttribute(n); }
function a(s) { return [].slice.call(d.querySelectorAll(s)); }
e = a('time[data-loc]').concat(a('[data-at]'));
for (i = 0; i < e.length; i++) {
v = f(g(e[i], 'datetime') || g(e[i], 'data-at'), g(e[i], 'data-loc') === 'dt' && D);
if (v) { e[i].textContent = v; }
}
a('[data-utc]').forEach(function (x) { x.hidden = true; });
e = d.querySelector('[data-utc-day]');
v = e && f(g(e, 'data-utc-day'));
if (v) { e.textContent = g(e, 'data-date') + (new Date().getTimezoneOffset() ? ', from ' + v + ' to ' + v + ' your time' : ''); }
})();
