(function(){var K = 'cirak-theme',d=document,r=d.documentElement,v=null;
try{v=window.localStorage.getItem(K);
if(v!=='dark'&&v!=='light'){if(v!==null){window.localStorage.removeItem(K);}v=null;}}catch(e){v=null;}
if(v){r.setAttribute('data-theme',v);}
d.addEventListener('DOMContentLoaded',function(){
var m=d.getElementById('menu'),q=window.matchMedia&&window.matchMedia('(max-width:60rem)'),f=function(){m.open=!q.matches;};
if(m&&q){f();q.addEventListener('change',f);}
['theme','theme-row'].forEach(function(i){var b=d.getElementById(i);if(!b){return;}
b.hidden=false;b.removeAttribute('hidden');
b.addEventListener('click',function(){var c=r.getAttribute('data-theme')||(window.matchMedia&&window.matchMedia('(prefers-color-scheme: light)').matches?'light':'dark'),n=c==='light'?'dark':'light';
r.setAttribute('data-theme',n);try{window.localStorage.setItem(K,n);}catch(e){}});});});})();
