(function(){
var d=document,e,v,H={hour:'2-digit',minute:'2-digit',hourCycle:'h23'},W={};try{W=JSON.parse(d.getElementById('i18n-words').textContent);}catch(x){}
function m(n,z){return W[n]||z;}function L(x){x=x.closest('[lang]').lang;return x&&x!='en'?x:void 0;}
function f(s,o,x){var t=new Date(s);return isNaN(t)?'':t.toLocaleString(L(x),o||H);}
function r(s,o,x){var t=new Date(s),n=new Date(),q=function(z){return new Date(z.getFullYear(),z.getMonth(),z.getDate());},k=Math.round((q(n)-q(t))/864e5);
return isNaN(t)?'':(k==0?m('time.today','today'):k==1?m('time.yesterday','yesterday'):t.toLocaleDateString(L(x),t.getFullYear()==n.getFullYear()?{day:'numeric',month:'short'}:{day:'numeric',month:'short',year:'numeric'}))+', '+f(s,0,x);}
function g(x,n){return x.getAttribute(n);}
function a(s){return [].slice.call(d.querySelectorAll(s));}
function b(){a('.hseg-words').forEach(function(t){t.setAttribute('visibility',t.getComputedTextLength()+12>t.parentNode.getBoundingClientRect().width?'hidden':'visible');});}
a('time[data-loc]').concat(a('[data-at]')).forEach(function(x){v=(g(x,'data-loc')==='dt'?r:f)(g(x,'datetime')||g(x,'data-at'),0,x);if(v){x.textContent=v;}});
a('[data-utc]').forEach(function(x){x.hidden=true;});
e=d.querySelector('[data-utc-day]');
v=e&&f(g(e,'data-utc-day'),0,e);
if(v){e.textContent=g(e,'data-date')+(new Date().getTimezoneOffset()?', '+m('time.yourtime','from {0} to {1} your time').replace(/\{\d\}/g,v):'');}
b();window.addEventListener('resize',b);d.fonts&&d.fonts.ready.then(b);
})();
