// Runs before first paint (classic script, no module): theme without a flash. Also the skip link.
try{var t=localStorage.getItem('mb:theme');if(t&&t!=='auto')document.documentElement.dataset.theme=t;var a=localStorage.getItem('mb:accent');if(a)document.documentElement.style.setProperty('--accent',a);var f=parseInt(localStorage.getItem('mb:fs'));if(f>0)document.documentElement.style.setProperty('--fs',f+'px');var d=localStorage.getItem('mb:density');if(d)document.documentElement.dataset.density=d}catch(e){}
try{var u=JSON.parse(localStorage.getItem('mb:custom')||'{}');for(var n in u)if(/^--[\w-]+$/.test(n))document.documentElement.style.setProperty(n,u[n])}catch(e){}
try{var f=JSON.parse(localStorage.getItem('mb:fontcss')||'null');if(f){var st=document.documentElement.style;if(f.ui)st.setProperty('--font-ui',f.ui);if(f.mono)st.setProperty('--font-mono',f.mono);if(f.lig)st.setProperty('--lig',f.lig);if(f.lh)st.setProperty('--lh',f.lh)}}catch(e){}
try{var l=JSON.parse(localStorage.getItem('mb:look')||'{}');for(var k in l)if(k!=='id')document.documentElement.dataset[k]=l[k]}catch(e){}
// What the first page needs is asked for now; lib/api.js picks it up.
window.mbEarly={};
(function(){var p=location.pathname,get=function(u){var r=mbEarly[u]=fetch('/api'+u);r.catch(function(){})};try{if(p==='/')p=localStorage.getItem('mb:last')||p}catch(e){}
get('/session');
var c=/^\/c\/([^/]+)/.exec(p);if(c)get('/channels/'+c[1]+'/posts?cached=1');
if(p==='/'||/^\/[cl]\//.test(p))document.documentElement.dataset.starts='conversation'})();
document.addEventListener('click',function(e){var l=e.target.closest&&e.target.closest('a.skip');if(l){e.preventDefault();document.getElementById('view').focus()}});
