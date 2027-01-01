(function(){
var d=document,e,v,k,g,H={hour:'2-digit',minute:'2-digit',hourCycle:'h23'},W={};try{W=JSON.parse(d.getElementById('i18n-words').textContent);}catch(x){}
function L(o){o=o.closest('[lang]').lang;return o&&o!='en'?o:void 0;}
function f(s,o){var t=new Date(s);return isNaN(t)?'':t.toLocaleString(L(o),H);}
function D(s,o){var t=new Date(s),n=new Date(),q=function(z){return new Date(z).setHours(0,0,0,0);},k=Math.round((q(n)-q(t))/864e5);
return isNaN(t)?'':k==0?W.today||'today':k==1?W.yesterday||'yesterday':t.toLocaleDateString(L(o),t.getFullYear()==n.getFullYear()?{day:'numeric',month:'short'}:{day:'numeric',month:'short',year:'numeric'});}
function r(s,o){var x=D(s,o);return x&&x+', '+f(s,o);}
function y(s,o){var x=D(s,o);return x&&x[0].toUpperCase()+x.slice(1);}
g=(x,n)=>x.getAttribute(n);
function a(s){return[...d.querySelectorAll(s)];}
function b(){a('.hseg-words').forEach(t=>t.setAttribute('visibility',t.getComputedTextLength()+12>t.parentNode.getBoundingClientRect().width?'hidden':'visible'));}
a('time[data-loc]').concat(a('[data-at]')).forEach(function(x){k=g(x,'data-loc');v=(k==='dt'?r:k==='day'?y:f)(g(x,'datetime')||g(x,'data-at'),x);v&&(x.textContent=v);});
a('[data-utc]').forEach(x=>x.hidden=true);
e=d.querySelector('[data-utc-day]');
v=e&&f(g(e,'data-utc-day'),e);
if(v){e.textContent=g(e,'data-date')+(new Date().getTimezoneOffset()?', '+(W.yourtime||'from {0} to {1} your time').replace(/\{\d\}/g,v):'');}
b();window.addEventListener('resize',b);d.fonts&&d.fonts.ready.then(b);
})();
