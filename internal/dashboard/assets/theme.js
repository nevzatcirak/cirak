(function(){var K = 'cirak-theme',d=document,r=d.documentElement,v=null,N={'theme-sys':'','theme-light':'light','theme-dark':'dark'};
try{v=window.localStorage.getItem(K);
if(v!=='dark'&&v!=='light'){if(v!==null)window.localStorage.removeItem(K);v=null;}}catch(e){v=null;}
if(v)r.setAttribute('data-theme',v);
function each(f){Object.keys(N).forEach(function(i){var b=d.getElementById(i);if(b)f(b,N[i]);});}
function show(){var s=d.getElementById('theme-now');if(s)s.textContent=v==='light'?'Light':v==='dark'?'Dark':'Follows your device';
each(function(b,n){b.setAttribute('aria-pressed',String(n===(v||'')));});}
d.addEventListener('DOMContentLoaded',function(){var p=d.getElementById('theme-pick');if(!p)return;p.hidden=false;
each(function(b,n){b.addEventListener('click',function(){v=n||null;
if(v)r.setAttribute('data-theme',v);else r.removeAttribute('data-theme');
try{if(v)window.localStorage.setItem(K,v);else window.localStorage.removeItem(K);}catch(e){}show();});});show();});})();
