(function () {
  'use strict';
  // CONSOLE-S4: a <time data-loc> shows its datetime in the reader's own zone ("t" the time, "dt" the date and the time). Without this script the server's UTC text stays, and says UTC.
  var ts = document.querySelectorAll('time[data-loc]');
  for (var i = 0; i < ts.length; i++) {
    var d = new Date(ts[i].getAttribute('datetime'));
    if (isNaN(d.getTime())) { continue; }
    ts[i].textContent = d.toLocaleString(undefined, ts[i].getAttribute('data-loc') === 'dt' ? { year: 'numeric', month: '2-digit', day: '2-digit', hour: '2-digit', minute: '2-digit' } : { hour: '2-digit', minute: '2-digit' });
  }
})();
