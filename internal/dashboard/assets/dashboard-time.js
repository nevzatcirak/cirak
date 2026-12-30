(function(){
var d=document,e,v,H={hour:'2-digit',minute:'2-digit',hourCycle:'h23'},D={year:'numeric',month:'2-digit',day:'2-digit'};
for(v in H){D[v]=H[v];}
function f(s,o){var t=new Date(s);return isNaN(t)?'':t.toLocaleString(undefined,o||H);}
function g(x,n){return x.getAttribute(n);}
function a(s){return [].slice.call(d.querySelectorAll(s));}
function b(){a('.hseg-words').forEach(function(t){t.setAttribute('visibility',t.getComputedTextLength()+12>t.parentNode.getBoundingClientRect().width?'hidden':'visible');});}
a('time[data-loc]').concat(a('[data-at]')).forEach(function(x){v=f(g(x,'datetime')||g(x,'data-at'),g(x,'data-loc')==='dt'&&D);if(v){x.textContent=v;}});
a('[data-utc]').forEach(function(x){x.hidden=true;});
e=d.querySelector('[data-utc-day]');
v=e&&f(g(e,'data-utc-day'));
if(v){e.textContent=g(e,'data-date')+(new Date().getTimezoneOffset()?', from '+v+' to '+v+' your time':'');}
b();window.addEventListener('resize',b);d.fonts&&d.fonts.ready.then(b);
})();
