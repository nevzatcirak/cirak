(function () {
  'use strict';
  // CONFIRM-IN-PAGE (task #2751, D219 (7)): the question of a button that needs one stands in the page, beside the button, never in a browser window: a browser may block that
  // window, and the button then does nothing without a word. window.cirakAsk(btn, q, yes, said, out, go, no): the button is hidden while the question stands; yes (the button's label) runs go(); the
  // other answer (no, "Keep it" by default) or Escape closes the question, brings the button back, focuses it and says `said` in the element `out`. Focus starts on the safe answer. Text only.
  var d = document;
  window.cirakAsk = function (btn, q0, yes, said, out, go, no) {
    var host = btn.parentNode;
    if (!host) { return; }
    var q = d.createElement('div'), p = d.createElement('p'), y = d.createElement('button'), n = d.createElement('button');
    function close(cancelled) {
      if (q.parentNode) { q.parentNode.removeChild(q); }
      btn.hidden = false;
      if (cancelled && out) { out.textContent = said; }
      btn.focus();
    }
    q.className = 'ask';
    q.setAttribute('role', 'group');
    q.setAttribute('aria-label', q0);
    p.textContent = q0;
    y.type = n.type = 'button';
    y.className = 'btn btn--primary';
    n.className = 'btn';
    y.textContent = yes;
    n.textContent = no || 'Keep it';
    y.addEventListener('click', function () { close(false); go(); });
    n.addEventListener('click', function () { close(true); });
    q.addEventListener('keydown', function (e) { if (e && e.key === 'Escape') { close(true); } });
    q.appendChild(p);
    q.appendChild(y);
    q.appendChild(n);
    host.insertBefore(q, btn.nextSibling);
    btn.hidden = true;
    n.focus();
  };
}());
