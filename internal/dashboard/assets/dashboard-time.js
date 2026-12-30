(function(){
var d=document,e,v,H={hour:'2-digit',minute:'2-digit',hourCycle:'h23'};
function f(s,o){var t=new Date(s);return isNaN(t)?'':t.toLocaleString(undefined,o||H);}
function D(s){var t=new Date(s),n=new Date(),q=function(z){return new Date(z.getFullYear(),z.getMonth(),z.getDate());},k=Math.round((q(n)-q(t))/864e5);
return isNaN(t)?'':k==0?'today':k==1?'yesterday':t.toLocaleDateString(undefined,t.getFullYear()==n.getFullYear()?{day:'numeric',month:'short'}:{day:'numeric',month:'short',year:'numeric'});}
function r(s){var x=D(s);return x&&x+', '+f(s);}
function y(s){var x=D(s);return x&&x[0].toUpperCase()+x.slice(1);}
function g(x,n){return x.getAttribute(n);}
function a(s){return [].slice.call(d.querySelectorAll(s));}
function b(){a('.hseg-words').forEach(function(t){t.setAttribute('visibility',t.getComputedTextLength()+12>t.parentNode.getBoundingClientRect().width?'hidden':'visible');});}
a('time[data-loc]').concat(a('[data-at]')).forEach(function(x){v=(g(x,'data-loc')==='dt'?r:g(x,'data-loc')==='day'?y:f)(g(x,'datetime')||g(x,'data-at'));if(v){x.textContent=v;}});
a('[data-utc]').forEach(function(x){x.hidden=true;});
e=d.querySelector('[data-utc-day]');
v=e&&f(g(e,'data-utc-day'));
if(v){e.textContent=g(e,'data-date')+(new Date().getTimezoneOffset()?', from '+v+' to '+v+' your time':'');}
b();window.addEventListener('resize',b);d.fonts&&d.fonts.ready.then(b);
})();
