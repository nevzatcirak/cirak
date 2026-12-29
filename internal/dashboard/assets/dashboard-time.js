(function () {
  'use strict';
  // CONSOLE-S4: a <time data-loc> shows its datetime in the reader's own zone ("t" the time, "dt" the date and the time). Without this script the server's UTC text stays, and says UTC.
  // CONSOLE-FIT-5: the History's "by the UTC day" is said only to a reader whose own zone is not UTC (the day is the UTC day, D182).
  var u = document.querySelector('[data-utc-day]');
  if (u && new Date().getTimezoneOffset() === 0) { u.hidden = true; }
  var ts = document.querySelectorAll('time[data-loc]');
  for (var i = 0; i < ts.length; i++) {
    var d = new Date(ts[i].getAttribute('datetime'));
    if (isNaN(d.getTime())) { continue; }
    ts[i].textContent = d.toLocaleString(undefined, ts[i].getAttribute('data-loc') === 'dt' ? { year: 'numeric', month: '2-digit', day: '2-digit', hour: '2-digit', minute: '2-digit' } : { hour: '2-digit', minute: '2-digit' });
  }
})();
