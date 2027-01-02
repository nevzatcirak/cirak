(function(){
var d=document,e,v,k,g,H={hour:'2-digit',minute:'2-digit',hourCycle:'h23'},W={};try{W=JSON.parse(d.getElementById('i18n-words').textContent);}catch(x){}
function L(o){o=o.closest('[lang]').lang;return o&&o!='en'?o:void 0;}
function f(s,o){var t=new Date(s);return isNaN(t)?'':t.toLocaleString(L(o),H);}
function D(s,o){var t=new Date(s),n=new Date(),q=function(z){return new Date(z).setHours(0,0,0,0);},k=Math.round((q(n)-q(t))/864e5);
return isNaN(t)?'':k==0?W.today||'today':k==1?W.yesterday||'yesterday':t.toLocaleDateString(L(o),t.getFullYear()==n.getFullYear()?{day:'numeric',month:'short'}:{day:'numeric',month:'short',year:'numeric'});}
function r(s,o){var x=D(s,o);return x&&x+', '+f(s,o);}
function z(s,o){var n=new Date();return new Date(s).setHours(0,0,0,0)==n.setHours(0,0,0,0)?f(s,o):(D(s,o)+' '+f(s,o));}
function y(s,o){var x=D(s,o);return x&&x[0].toUpperCase()+x.slice(1);}
g=(x,n)=>x.getAttribute(n);
function a(s){return[...d.querySelectorAll(s)];}
a('time[data-loc]').concat(a('[data-at]')).forEach(function(x){k=g(x,'data-loc');v=(k==='dt'?r:k==='day'?y:k==='st'?z:f)(g(x,'datetime')||g(x,'data-at'),x);v&&(x.textContent=v);});
a('[data-utc]').forEach(x=>x.hidden=true);
e=d.querySelector('[data-utc-day]');
v=e&&f(g(e,'data-utc-day'),e);
if(v){e.textContent=g(e,'data-date')+(new Date().getTimezoneOffset()?', '+(W.yourtime||'from {0} to {1} your time').replace(/\{\d\}/g,v):'');}
k=d.querySelector('[data-hist]');e=location.search;try{v=Intl.DateTimeFormat().resolvedOptions().timeZone}catch(x){}
k&&!g(k,'data-tz')&&!e.includes('tz=')&&v&&v!='UTC'&&location.replace(e+(e?'&':'?')+'tz='+encodeURIComponent(v));
})();
