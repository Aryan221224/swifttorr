"use strict";
const $=s=>document.querySelector(s),$$=s=>[...document.querySelectorAll(s)];
const store={get:(k,d)=>{try{const v=localStorage.getItem(k);return v===null?d:v}catch(e){return d}},set:(k,v)=>{try{localStorage.setItem(k,v)}catch(e){}},del:k=>{try{localStorage.removeItem(k)}catch(e){}}};
// the token arrives in the URL fragment, which is never sent to the server
let TOKEN=store.get("swt","");
{const m=location.hash.match(/t=([0-9a-f]+)/);if(m){TOKEN=m[1];store.set("swt",TOKEN);history.replaceState(null,"",location.pathname)}}
async function api(path,opt={}){
  const o={method:opt.body!==undefined?"POST":(opt.method||"GET"),headers:{"X-Token":TOKEN}};
  if(opt.body instanceof ArrayBuffer||opt.body instanceof Uint8Array||opt.body instanceof Blob){o.body=opt.body;o.headers["Content-Type"]="application/x-bittorrent"}
  else if(opt.body!==undefined){o.body=JSON.stringify(opt.body);o.headers["Content-Type"]="application/json"}
  let r;try{r=await fetch(path,o)}catch(e){throw new Error("SwiftTorr's engine isn't answering. Close the app and open it again.")}
  let j=null;try{j=await r.json()}catch(e){}
  if(!r.ok)throw new Error((j&&j.error)||("HTTP "+r.status));return j}
const post=(p,body)=>api(p,body===undefined?{method:"POST"}:{body});
const sys=(what,x)=>post("/api/m/do",{what,...x});
const enc=encodeURIComponent;
const esc=s=>String(s??"").replace(/[&<>"']/g,c=>({"&":"&amp;","<":"&lt;",">":"&gt;",'"':"&quot;","'":"&#39;"}[c]));
const fmtB=n=>{n=+n||0;if(n<1024)return n.toFixed(0)+" B";const u=["KB","MB","GB","TB"];let i=-1;do{n/=1024;i++}while(n>=1024&&i<3);return n.toFixed(n<10?2:1)+" "+u[i]};
const fmtT=s=>{if(!s||s<0)return"";if(s>864000)return"";const h=Math.floor(s/3600),m=Math.floor(s%3600/60);return h?h+"h "+m+"m":m?m+"m "+Math.floor(s%60)+"s":Math.floor(s)+"s"};
const fmtDur=s=>{if(!s)return"";const h=Math.floor(s/3600),m=Math.floor(s%3600/60),x=s%60;return(h?h+":"+String(m).padStart(2,"0"):m)+":"+String(x).padStart(2,"0")};
const fmtClock=ms=>fmtDur(Math.max(1,Math.floor(ms/1000)));
const fmtNum=n=>n>=1e6?(n/1e6).toFixed(n>=1e7?0:1)+"M":n>=1e3?(n/1e3).toFixed(n>=1e4?0:1)+"K":String(n);
const fmtDay=t=>new Date(t*1000).toLocaleDateString();
const plural=(n,w)=>n+" "+w+(n===1?"":"s");
const ago=t=>{if(!t)return"never";const s=Math.max(0,Date.now()/1000-t);return s<90?"just now":s<5400?Math.round(s/60)+" min ago":s<129600?Math.round(s/3600)+" h ago":Math.round(s/86400)+" days ago"};
const I={
 play:'<path class="f" d="M8 5v14l11-7z"/>',dl:'<path d="M12 4v11M7 10.5l5 5 5-5M5 20h14"/>',more:'<circle class="f" cx="12" cy="5.5" r="1.7"/><circle class="f" cx="12" cy="12" r="1.7"/><circle class="f" cx="12" cy="18.5" r="1.7"/>',
 save:'<path d="M6.5 4h11v16L12 15.8 6.5 20z"/>',saved:'<path d="M6.5 4h11v16L12 15.8 6.5 20z" fill="currentColor"/>',ok:'<path d="M5 12.5l4.5 4.5L19 7.5"/>',x:'<path d="M7 7l10 10M17 7L7 17"/>',
 search:'<circle cx="11" cy="11" r="6.5"/><path d="M16 16l4.5 4.5"/>',lib:'<path d="M5 4.5h5v15H5zM10 4.5h4v15h-4zM14.6 6l3.6-1 3.3 14-3.6 1z"/>',down:'<path d="M12 4v11M7 10.5l5 5 5-5M5 20h14"/>',
 set:'<circle cx="12" cy="12" r="3"/><path d="M12 3v2.4M12 18.6V21M3 12h2.4M18.6 12H21M5.6 5.6l1.7 1.7M16.7 16.7l1.7 1.7M5.6 18.4l1.7-1.7M16.7 7.3l1.7-1.7"/>',
 pause:'<path d="M9 6v12M15 6v12" stroke-width="2.6"/>',copy:'<rect x="8.5" y="8.5" width="11" height="11" rx="2.5"/><path d="M15.5 8.5V6.5a2 2 0 0 0-2-2h-7a2 2 0 0 0-2 2v7a2 2 0 0 0 2 2h2"/>',
 share:'<circle cx="17.5" cy="5.5" r="2.5"/><circle cx="6.5" cy="12" r="2.5"/><circle cx="17.5" cy="18.5" r="2.5"/><path d="M8.8 10.7l6.4-3.9M8.8 13.3l6.4 3.9"/>',
 folder:'<path d="M3.5 7a2 2 0 0 1 2-2h4l2 2.4h7a2 2 0 0 1 2 2V17a2 2 0 0 1-2 2h-13a2 2 0 0 1-2-2z"/>',file:'<path d="M6.5 3.5h7l4 4v13h-11zM13.5 3.5v4h4"/>',film:'<rect x="3.5" y="5" width="17" height="14" rx="2.5"/><path class="f" d="M10 9v6l5-3z"/>',
 trash:'<path d="M4 7h16M9 7V4.5h6V7M6.5 7l1 13h9l1-13"/>',edit:'<path d="M5 19l1-4L16.5 4.5l3 3L9 18z"/>',open:'<path d="M13 4.5h6.5V11M19 5l-8 8M10 5.5H6.5a2 2 0 0 0-2 2v10a2 2 0 0 0 2 2h10a2 2 0 0 0 2-2V14"/>',
 mask:'<path d="M3 10c2-1.6 5.2-2.5 9-2.5s7 .9 9 2.5"/><circle cx="8" cy="15" r="2.6"/><circle cx="16" cy="15" r="2.6"/><path d="M10.6 14.6c.9-.5 1.9-.5 2.8 0"/>',
 clock:'<circle cx="12" cy="12" r="8.5"/><path d="M12 7.5V12l3 2"/>',bell:'<path d="M6 16.5V11a6 6 0 0 1 12 0v5.5l1.5 1.5h-15zM10 20.5h4"/>',wifi:'<path d="M3.5 9.5a13 13 0 0 1 17 0M6.5 13a8.5 8.5 0 0 1 11 0M9.5 16.3a4 4 0 0 1 5 0"/><circle class="f" cx="12" cy="19" r="1.2"/>',
 bolt:'<path d="M13 3L5.5 13.5H12L11 21l7.5-10.5H12z"/>',list:'<path d="M8.5 7h11M8.5 12h11M8.5 17h11M4.5 7h.01M4.5 12h.01M4.5 17h.01"/>',sort:'<path d="M7 5v14M3.8 15.8L7 19l3.2-3.2M17 19V5M13.8 8.2L17 5l3.2 3.2"/>',
 re:'<path d="M19 12a7 7 0 1 1-2.2-5.1M19 4v4.5h-4.5"/>',shield:'<path d="M12 3.5l7 2.6V12c0 4.3-2.9 7.2-7 8.6-4.1-1.4-7-4.3-7-8.6V6.1z"/>',info:'<circle cx="12" cy="12" r="8.5"/><path d="M12 11v5M12 7.8h.01"/>',plus:'<path d="M12 5v14M5 12h14"/>',
 tv:'<rect x="3" y="5" width="18" height="12" rx="2.5"/><path d="M8.5 20.5h7"/>',power:'<path d="M12 3.5V12M7 6.5a7.5 7.5 0 1 0 10 0"/>',link:'<path d="M10 14a4 4 0 0 0 5.7 0l3-3a4 4 0 0 0-5.7-5.7l-1 1M14 10a4 4 0 0 0-5.7 0l-3 3a4 4 0 0 0 5.7 5.7l1-1"/>',
 chev:'<path d="M9.5 5.5L16 12l-6.5 6.5"/>',adult:'<circle cx="12" cy="12" r="8.5"/><path d="M8.2 9.8L9.6 9v6M14.2 12a1.6 1.6 0 1 0 0-3.2 1.6 1.6 0 0 0 0 3.2zM14.2 15.4a1.7 1.7 0 1 0 0-3.4 1.7 1.7 0 0 0 0 3.4z" stroke-width="1.5"/>',
 music:'<path d="M9 17.5V6l10-2v11.5"/><circle cx="6.7" cy="17.5" r="2.3"/><circle cx="16.7" cy="15.5" r="2.3"/>'};
const ic=(n,s)=>`<svg viewBox="0 0 24 24"${s?` style="${s}"`:""}>${I[n]}</svg>`;

// ---- toasts, sheets, dialogs ----
function toast(t,bad,act){const d=document.createElement("div");d.textContent=t;if(bad)d.className="bad";
  if(act){const b=document.createElement("button");b.textContent=act[0];b.onclick=()=>{d.remove();act[1]()};d.append(b)}
  const box=$("#toast");while(box.children.length>1)box.firstChild.remove();box.append(d);setTimeout(()=>d.remove(),act&&bad?10000:act||bad?6000:3200)}
const oops=e=>toast(e.message,true);
let sheetCancel=null;
function openSheet(html,onCancel){sheetCancel=onCancel||null;$("#sheet").innerHTML=html;$("#sheet").scrollTop=0;$("#scrim").classList.add("on")}
function closeSheet(cancel){if(!$("#scrim").classList.contains("on"))return false;$("#scrim").classList.remove("on");const f=sheetCancel;sheetCancel=null;if(cancel&&f)f();return true}
$("#scrim").onclick=e=>{if(e.target.id==="scrim")closeSheet(true)};
// items: [label, action, {icon, sub, bad, on}] or null for a line
function menu(title,items){items=items.filter(x=>x!==false&&x!==undefined);
  openSheet((title?`<h3>${esc(title)}</h3>`:"")+items.map((it,i)=>it===null?'<div class="sep"></div>':
    `<button class="opt${it[2]&&it[2].bad?" bad":""}" data-i="${i}">${it[2]&&it[2].icon?ic(it[2].icon):""}<span>${esc(it[0])}${it[2]&&it[2].sub?`<small>${esc(it[2].sub)}</small>`:""}</span>${it[2]&&it[2].on?`<span class="ck" style="flex:none">${ic("ok")}</span>`:""}</button>`).join(""));
  $("#sheet").onclick=e=>{const b=e.target.closest(".opt");if(!b)return;closeSheet();items[+b.dataset.i][1]()}}
function pick(title,opts,cur,cb){menu(title,opts.map(([v,l,sub])=>[l,()=>cb(v),{on:String(v)===String(cur),sub}]))}
let dlgDone=null;
function dialog(html,done){dlgDone=done;$("#dlg").innerHTML=html;$("#dwrap").classList.add("on");
  $("#dlg").onclick=e=>{const b=e.target.closest("[data-v]");if(b)endDialog(b.dataset.v)}}
function endDialog(v){if(!$("#dwrap").classList.contains("on"))return false;const inp=$("#dlg .inp"),val=inp?inp.value:"";if(document.activeElement)document.activeElement.blur();$("#dwrap").classList.remove("on");const f=dlgDone;dlgDone=null;if(f)f(v,val);return true}
$("#dwrap").onclick=e=>{if(e.target.id==="dwrap"&&!$("#dlg .busy"))endDialog("")};
const ask=(title,text,yes,bad)=>new Promise(res=>dialog(`<h3>${esc(title)}</h3><p>${esc(text)}</p><div class="btns"><button class="btn" data-v="">Cancel</button><button class="btn ${bad?"bad":"pri"}" data-v="1">${esc(yes)}</button></div>`,v=>res(v==="1")));
function prompt2(title,text,value,yes,type){return new Promise(res=>{
  dialog(`<h3>${esc(title)}</h3>${text?`<p>${esc(text)}</p>`:""}<input class="inp" ${type==="num"?'inputmode="numeric" pattern="[0-9]*"':'autocapitalize="off" autocomplete="off" spellcheck="false"'}><div class="btns"><button class="btn" data-v="">Cancel</button><button class="btn pri" data-v="1">${esc(yes||"Save")}</button></div>`,(v,val)=>res(v==="1"?val:null));
  const i=$("#dlg .inp");i.value=value;i.onkeydown=e=>{if(e.key==="Enter")endDialog("1")};i.focus();
  if(type==="num")i.select();else{const d=value.lastIndexOf(".");i.setSelectionRange(0,d>0&&value.length-d<6?d:value.length)}})}
const copy=async(text,msg)=>{try{await sys("copy",{text});toast(msg||"Copied")}catch(e){oops(e)}};
// keep DOM nodes across refreshes, so a tap is never lost to a redraw
function patch(box,list,key,html,upd){const have=new Map([...box.children].map(n=>[n.dataset.k,n]));let prev=null;
  for(const x of list){const k=String(key(x));let n=have.get(k);if(n)have.delete(k);else{const t=document.createElement("template");t.innerHTML=html(x).trim();n=t.content.firstChild;n.dataset.k=k}
    const want=prev?prev.nextSibling:box.firstChild;if(want!==n)box.insertBefore(n,want);prev=n;upd&&upd(n,x)}
  for(const n of have.values())n.remove()}
const setT=(n,t)=>{if(n.textContent!==t)n.textContent=t},setH=(n,h)=>{if(n._h!==h){n._h=h;n.innerHTML=h}};
// long press
function onHold(box,sel,fn){let tm=0,x=0,y=0,el=null;const stop=()=>{clearTimeout(tm);tm=0};
  box.addEventListener("pointerdown",e=>{el=e.target.closest(sel);box._held=false;if(!el||e.target.closest(".ib,.btn,.ck2"))return;x=e.clientX;y=e.clientY;stop();tm=setTimeout(()=>{tm=0;box._held=true;fn(el)},480)});
  box.addEventListener("pointermove",e=>{if(tm&&Math.hypot(e.clientX-x,e.clientY-y)>12)stop()});
  for(const v of["pointerup","pointercancel","scroll"])box.addEventListener(v,stop,{passive:true});
  box.addEventListener("contextmenu",e=>e.preventDefault());
  box.addEventListener("click",e=>{if(box._held){box._held=false;e.stopImmediatePropagation();e.preventDefault()}},true)}

// ---- state ----
let S={torrents:[],settings:{},down:0,up:0,free:0},WEB=[],INFO={},online=true;
const adultOn=()=>!!S.settings.adult,safeOn=()=>!(adultOn()&&S.settings.noSafeSearch),privOn=()=>!!S.settings.private;
let busy=false,ticks=0;
// once a second while something moves on the screen, every third second when nothing does
const live=()=>tab==="dl"||tor||S.down>0||S.up>0||mine().some(t=>t.state==="downloading"||t.state==="metadata");
async function poll(auto){if(busy||document.hidden||(auto===1&&!live()&&++ticks%3))return;busy=true;
  try{S=await api("/api/state");if(!online){online=true;$("#lost").style.display="none"}
    document.body.classList.toggle("private",privOn());drawTypes();drawRecent();for(const h of[...sel])if(!S.torrents.some(t=>t.hash===h))sel.delete(h);drawDl();if(tor)drawTor()}
  catch(e){online=false;$("#lost").textContent=e.message;$("#lost").style.display="block"}
  busy=false}
async function pollWeb(){if(document.hidden)return;try{WEB=(await api("/api/web/downloads")).downloads||[];drawWeb()}catch(e){}}

// ---- tabs, pages, back ----
let tab="search";
const TABS=[["search","Search","search"],["lib","Library","lib"],["dl","Downloads","down"],["set","Settings","set"]];
$("#tabs").innerHTML=TABS.map(([k,l,i])=>`<button data-t="${k}" class="${k==="search"?"on":""}"><i>${ic(i)}</i>${l}<u id="n-${k}"></u></button>`).join("");
$("#tabs").onclick=e=>{const b=e.target.closest("button");if(b){if(tab===b.dataset.t){const s=$("#s-"+tab);if(tab==="search"&&s.scrollTop<10)$("#sq").focus();else s.scrollTo({top:0,behavior:"smooth"})}show(b.dataset.t)}};
function show(t){closePages();if(sel.size||picking)endPick();tab=t;$$(".scr").forEach(x=>x.classList.toggle("on",x.id==="s-"+t));$$("#tabs button").forEach(b=>b.classList.toggle("on",b.dataset.t===t));
  if(t==="lib")loadLib();if(t==="set")buildSettings();if(t==="dl"){drawDl();pollWeb();loadFolder()}if(t==="search")loadWatches()}
const pages=[];
function openPage(id){const p=$("#"+id);if(!pages.includes(id))pages.push(id);p.style.zIndex=20+pages.length;p.classList.add("on");p.querySelector(".pbody").scrollTop=0}
function closePage(){const id=pages.pop();if(!id)return false;$("#"+id).classList.remove("on");if(id==="p-tor")tor=null;if(id==="p-in"){inPath.pop();if(inPath.length){openPage(id);loadIn()}}return true}
function closePages(){inPath=[];while(pages.length)closePage()}
$$("[data-back]").forEach(b=>b.onclick=()=>closePage());
window.onBack=()=>{if(endDialog(""))return true;if(closeSheet(true))return true;if(closePage())return true;if(picking){endPick();return true}
  if(tab!=="search"){show("search");return true}
  if(!$("#s-search").classList.contains("idle")){clearSearch();return true}return false};
addEventListener("keydown",e=>{if(e.key==="Escape")window.onBack()});

// ---- what a title says about the file ----
function quality(t){t=t.toLowerCase();
  if(/2160p|\b4k\b/.test(t))return["4k","4K","UHD"];if(/1080[pi]/.test(t))return["1080","1080p","HD"];if(/720p/.test(t))return["720","720p","HD"];if(/\buhd\b/.test(t))return["4k","4K","UHD"];
  if(/480p|576p|dvdrip|\bsd\b|xvid|divx/.test(t))return["sd","SD",""];return["",null,null]}
function tagsOf(t){const T=[],l=t.toLowerCase(),add=(c,x)=>T.push([c,x]);
  if(/\bdv\b|dolby.?vision|\bdovi\b/.test(l))add("dv","Dolby Vision");if(/hdr10\+|hdr10plus/.test(l))add("hdr","HDR10+");else if(/\bhdr\b|hdr10/.test(l))add("hdr","HDR");
  if(/remux/.test(l))add("","REMUX");else if(/blu-?ray|bdrip|brrip/.test(l))add("","BluRay");else if(/web-?dl|webrip|\bweb\b/.test(l))add("","WEB");
  if(/x265|h\.?265|hevc/.test(l))add("","HEVC");else if(/\bav1\b/.test(l))add("","AV1");else if(/x264|h\.?264|avc/.test(l))add("","H.264");
  if(/atmos/.test(l))add("","Atmos");else if(/truehd/.test(l))add("","TrueHD");else if(/dts/.test(l))add("","DTS");else if(/ddp?5\.1|eac3|ac3|5\.1/.test(l))add("","5.1");
  if(/imax/.test(l))add("","IMAX");if(/s\d{1,2}e\d{1,2}|season|complete series/.test(l))add("","TV");
  if(/\bcam\b|hdcam|camrip|\bts\b|telesync|hdts|\btc\b/.test(l))add("warn","CAM, poor quality");return T}
const tagH=l=>l.map(([c,t])=>`<span class="tag ${c}">${esc(t)}</span>`).join("");
function needMbps(x){if(!x.size)return 0;const tv=/s\d{1,2}e\d{1,2}/i.test(x.title);return x.size*8/(tv?2700:7200)/1e6}
const health=s=>s>=50?["g","Fast"]:s>=10?["y","Good"]:s>=3?["","Slow"]:["","Very slow"];

// ---- search ----
let sType=store.get("swType","video"),sQ="",sO="seeds",sK="",sLast=[],sView=[],sGen=0,sHidden=0,sErrs="",webWait=false;
const moreSrc=()=>store.get("swMore","1")!=="0";
const TYPES=[["video","Videos"],["","Everything"],["audio","Music"],["software","Software"],["ebook","Books"]];
function drawTypes(){const on=safeOn();if(sType==="web"&&S.port&&!adultOn()){sType="video";store.set("swType",sType)}
  const T=adultOn()?[TYPES[0],["web","Web videos"],...TYPES.slice(1)]:TYPES;setH($("#types"),T.map(([t,l])=>`<button class="chip${t===sType?" on":""}" data-t="${t}">${l}</button>`).join("")+(adultOn()?`<button class="chip${on?"":" warn"}" id="safe">${ic("shield")}Safe search: ${on?"On":"Off"}</button>`:""))}
$("#types").onclick=e=>{const b=e.target.closest("button");if(!b)return;if(b.id==="safe"){safeOn()?askSafeOff():setSafe(true);return}
  if(b.dataset.t==="web"&&safeOn()){askSafeOff("web");return}
  sType=b.dataset.t;store.set("swType",sType);drawTypes();if($("#sq").value.trim()&&!$("#s-search").classList.contains("idle"))doSearch()};
async function setSafe(on){try{await post("/api/safe-search?on="+(on?1:0));S.settings.noSafeSearch=!on;drawTypes();toast(on?"Safe search on":"Safe search off: all results are shown");if($("#sq").value.trim()&&!$("#s-search").classList.contains("idle"))doSearch();if(tab==="set")buildSettings()}catch(e){oops(e)}}
async function askSafeOff(then){if(await ask("Turn off Safe search?","This shows every result, including adult content and videos from adult video sites, which you can play or download here. You can turn it back on any time.","Turn off")){if(typeof then==="string"){sType=then;store.set("swType",sType)}setSafe(false)}else if(tab==="set")buildSettings()}
const QF=[["","All"],["4k","4K"],["1080","1080p"],["720","720p"],["sd","SD"]],SORT=[["seeds","Fastest"],["size","Smallest"],["big","Largest"],["new","Newest"],["long","Longest"]],KIND=[["","Torrents and web"],["tor","Only torrents"],["web","Only web videos"]];
function drawFilters(){const kinds=sLast.some(x=>x.page)&&sLast.some(x=>!x.page);
  $("#filters").innerHTML=`<button class="chip" id="fsort">${ic("sort")}${SORT.find(s=>s[0]===sO)[1]}</button>`+(kinds?`<button class="chip${sK?" on":""}" id="fkind">${ic("list")}${KIND.find(s=>s[0]===sK)[1]}</button>`:"")+QF.map(([v,l])=>`<button class="chip${v===sQ?" on":""}" data-q="${v}">${l}</button>`).join("")}
$("#filters").onclick=e=>{const b=e.target.closest("button");if(!b)return;const re=()=>{drawFilters();drawResults();$("#s-search").scrollTop=0};
  if(b.id==="fsort")pick("Sort results",[["seeds","Fastest","Most seeds first"],["size","Smallest"],["big","Largest"],["new","Newest"],["long","Longest"]],sO,v=>{sO=v;re()});
  else if(b.id==="fkind")pick("Show",KIND,sK,v=>{sK=v;re()});else{sQ=b.dataset.q;re()}};
function filtered(){let a=sLast.map((x,i)=>({...x,i,q:quality(x.title+" "+(x.quality||""))}));
  if(sK==="web")a=a.filter(x=>x.page);else if(sK==="tor")a=a.filter(x=>!x.page);
  if(sQ)a=a.filter(x=>x.q[0]===sQ);
  // web videos keep the server's order (full cuts first) under Fastest; torrents go by seeds
  const k={seeds:(x,y)=>(!!x.page-!!y.page)||(y.seeds-x.seeds)||(x.i-y.i),size:(x,y)=>(x.size||9e15)-(y.size||9e15),big:(x,y)=>(y.size||0)-(x.size||0),new:(x,y)=>(y.date||0)-(x.date||0),long:(x,y)=>(y.duration||0)-(x.duration||0)}[sO];a.sort(k);if(sO!=="seeds"||sK)return a;
  // an adult search shows the web videos first and the torrents below; any other search the torrents first
  const t=a.filter(x=>!x.page),w=a.filter(x=>x.page);return adultQ()?[...w,...t]:[...t,...w]}
const adultQ=()=>{const t=sLast.filter(x=>!x.page).sort((x,y)=>y.seeds-x.seeds).slice(0,20);return t.length<4||t.filter(x=>x.adult).length>=t.length*.3};
const badge=(q,x)=>q[1]?`<div class="qb q${q[0]}">${q[1]}${q[2]?`<small>${q[2]}</small>`:""}</div>`:`<div class="qb${sType==="audio"?" qaudio":""}">${ic(sType==="audio"?"music":x&&x.video?"film":"file")}</div>`;
function torCard(x,n){const h=health(x.seeds),mb=needMbps(x),saved=x.video&&libHas(x);
  const tags=(x.adult?'<span class="tag adult">18+</span>':"")+tagH(tagsOf(x.title))+(x.category&&!/^(video|movies?)$/i.test(x.category)?`<span class="tag">${esc(x.category)}</span>`:"");
  return `<div class="card" data-n="${n}"><div class="ctop">${badge(x.q,x)}<div class="cb"><div class="ct">${esc(x.title)}</div>${tags?`<div class="tags">${tags}</div>`:""}
   <div class="meta"><b><i class="dot ${h[0]}"></i>${h[1]}</b><span>${plural(x.seeds,"seed")}</span>${x.size?`<span>${fmtB(x.size)}</span>`:""}<span>${esc(x.source)}${x.date?", "+fmtDay(x.date):""}</span>${x.video&&mb?`<span>needs about ${mb<10?mb.toFixed(1):Math.round(mb)} Mbit/s</span>`:""}</div></div></div>
   <div class="acts">${x.video?`<button class="btn pri" data-a="play">${ic("play")}Play</button><button class="ib${saved?" on":""}" data-a="save" aria-label="Save to My Library">${ic(saved?"saved":"save")}</button><button class="ib" data-a="dl" aria-label="Download">${ic("dl")}</button>`:`<button class="btn pri" data-a="dl">${ic("dl")}Download</button>`}<button class="ib" data-a="more" aria-label="More">${ic("more")}</button></div></div>`}
// a thumbnail that didn't come gets one more chance a little later
// a picture that didn't come is asked for again, later each time, and at once when the connection is back
const IMGWAIT=[3,6,12,25,40,60];
function imgAgain(i){const n=+(i.dataset.r||0);if(n>=IMGWAIT.length&&!NET.down){i.remove();return}i.dataset.r=n+1;i.dataset.f=1;netCheck();
  setTimeout(()=>{if(!NET.down)imgLoad(i)},IMGWAIT[Math.min(n,IMGWAIT.length-1)]*1000)}
function imgLoad(i){if(!i.isConnected||!i.dataset.f)return;delete i.dataset.f;i.src=i.src.replace(/&r=\d+$/,"")+"&r="+i.dataset.r}
function imgOk(i){delete i.dataset.f;if(i.naturalWidth<2)i.remove();else i.style.opacity=1} // one pixel: the picture doesn't exist
// the phone (or its VPN) sometimes stops finding websites: say so, and carry on when it's back
const NET={down:false,t:0,at:0};
function netCheck(){if(!NET.t)NET.t=setTimeout(netAsk,Math.max(0,NET.at+3000-Date.now()))}
async function netAsk(){NET.at=Date.now();let r;try{r=await api("/api/m/net")}catch(e){NET.t=0;return}NET.t=0;
  const was=NET.down;NET.down=r.down;
  if(r.down){if(!was||NET.vpn!==r.vpn){NET.vpn=r.vpn;netBar(r.vpn?"Your VPN has stopped finding websites. Turn it off and on again.":"The phone can't find websites right now. Check its connection.",r.vpn?"Open VPN":"",()=>sys("vpn").catch(oops))}
    NET.t=setTimeout(netAsk,document.hidden?15000:3000)}
  else if(was){document.querySelectorAll("#res img[data-f]").forEach(i=>{i.dataset.r=1;imgLoad(i)});
    if($("#sq").value.trim()&&!$("#s-search").classList.contains("idle"))netBar("Connected again. Some sites may be missing from this search.","Search again",()=>{netBar("");doSearch()});else netBar("")}}
function netBar(t,b,f){const e=$("#netbar"),k=e.querySelector("button");e.style.display=t?"":"none";e.querySelector("span").textContent=t;k.style.display=b?"":"none";k.textContent=b||"";k.onclick=f||null}
function webCard(x,n){const tags='<span class="tag adult">18+</span>'+(x.short?'<span class="tag">Short version</span>':x.duration>=600?'<span class="tag full">Full length</span>':"")+tagH(tagsOf(x.title));
  return `<div class="card" data-n="${n}"><div class="ctop"><div class="th">${ic("film")}${x.thumb?`<img loading="lazy" src="/img?t=${TOKEN}&u=${enc(x.thumb)}&p=${enc(x.page)}" alt="" onerror="imgAgain(this)" onload="imgOk(this)">`:""}${x.duration?`<span>${fmtDur(x.duration)}</span>`:""}${x.quality?`<em>${esc(x.quality.replace("2160p","4K"))}</em>`:""}</div>
   <div class="cb"><div class="ct">${esc(x.title)}</div><div class="tags">${tags}</div><div class="meta">${x.views?`<span>${fmtNum(x.views)} views</span>`:""}<span>${esc(x.source)}${x.date?", "+fmtDay(x.date):""}</span></div></div></div>
   <div class="acts"><button class="btn pri" data-a="wplay">${ic("play")}Play</button><button class="ib" data-a="wdl" aria-label="Download">${ic("dl")}</button><button class="ib" data-a="wmore" aria-label="More">${ic("more")}</button></div></div>`}
let shown=0;
function drawResults(){sView=filtered();shown=0;const box=$("#res");
  if(!sView.length){box.innerHTML=`<div class="note" style="grid-column:1/-1">No ${sQ||sK?"results with these filters":"results"}.${sQ||sK?" Choose All to see everything.":""}</div>`;drawMore();return}
  box.innerHTML=sHidden?`<div class="bar2" style="grid-column:1/-1;margin:0"><span><b>${plural(sHidden,"result")}</b> hidden by Safe search</span><button class="btn" data-a="unsafe">Show all</button></div>`:"";
  if(webWait&&adultQ())box.insertAdjacentHTML("beforeend",'<div class="bar2" id="webw" style="grid-column:1/-1;margin:0;min-height:48px"><span>Loading web videos, they appear here…</span></div>');
  addResults(40)}
// cards are added as the list is scrolled: long lists stay quick on small phones
function addResults(n){const to=Math.min(sView.length,shown+n);$("#res").insertAdjacentHTML("beforeend",sView.slice(shown,to).map((x,i)=>x.page?webCard(x,shown+i):torCard(x,shown+i)).join(""));shown=to;drawMore()}
$("#s-search").addEventListener("scroll",e=>{const s=e.target;if(shown<sView.length&&s.scrollTop+s.clientHeight>s.scrollHeight-1400)addResults(30)},{passive:true});
function drawMore(){$("#more").innerHTML=(webWait&&!$("#webw")?'<div class="mini">Loading videos from the video sites…</div>':"")+(sErrs&&shown>=sView.length?`<div class="mini">Not available right now: ${esc(sErrs)}</div>`:"")}
$("#res").addEventListener("click",async e=>{const b=e.target.closest("button[data-a]");if(!b)return;const a=b.dataset.a;if(a==="unsafe"){askSafeOff();return}
  const x=sView[+b.closest(".card").dataset.n];if(!x)return;
  if(a==="wplay")webPlay(x);else if(a==="wdl")webDownload(x,b);else if(a==="play")playResult(x);else if(a==="dl")dlResult(x,b);
  else if(a==="save"){if(libHas(x)){show("lib");return}saveResult(x,b)}
  else if(a==="wmore")menu(x.title,[["Play in quality…",()=>webQualities(x),{icon:"tv"}],["Download",()=>webDownload(x),{icon:"dl"}],["Download in quality…",()=>webQualities(x,true),{icon:"dl"}],null,["Open the page in a private window",()=>openPrivate(x.page),{icon:"mask"}],["Copy page link",()=>copy(x.page,"Link copied"),{icon:"copy"}]]);
  else menu(x.title,[x.video&&["Open in another player",()=>streamResult(x,"vlc"),{icon:"open",sub:"VLC, MX Player or any other video app"}],x.video&&["Copy stream link",()=>streamResult(x,"copy"),{icon:"link"}],["Copy magnet link",()=>copy(x.magnet||x.torrentUrl,"Magnet link copied"),{icon:"copy"}],["Share magnet link",()=>sys("shareText",{text:x.magnet||x.torrentUrl}).catch(oops),{icon:"share"}],null,["Download and keep the file",()=>dlResult(x),{icon:"dl"}]])});
const uriOf=x=>x.magnet||x.torrentUrl;
async function dlResult(x,b){if(b)b.disabled=true;try{const r=await post("/api/add",{URI:uriOf(x)});toast(r.added?"Downloading the whole file":"Already in your downloads",false,["Show",()=>show("dl")]);if(b&&b.classList.contains("ib")){b.innerHTML=ic("ok");b.classList.add("on")}notifAsk();poll()}catch(e){oops(e)}finally{if(b)b.disabled=false}}
async function saveResult(x,b){try{await post("/api/library",{title:x.title,uri:uriOf(x),size:x.size,source:x.source});await loadLib();if(b){b.classList.add("on");b.innerHTML=ic("saved")}toast("Saved to My Library")}catch(e){oops(e)}}
async function openPrivate(page){try{await post("/api/web/open?page="+enc(page))}catch(e){oops(e)}}
function clearSearch(){if(!NET.down)netBar("");sGen++;sLast=[];sView=[];sHidden=0;sErrs="";webWait=false;shown=0;$("#sq").value="";$("#sclr").style.display="none";$("#res").innerHTML="";$("#more").innerHTML="";$("#s-search").classList.add("idle");$("#s-search").classList.remove("has");$("#s-search").scrollTop=0;drawRecent();loadWatches()}
$("#sq").oninput=e=>$("#sclr").style.display=e.target.value?"":"none";
$("#sclr").onclick=()=>{clearSearch();$("#sq").focus()};
$("#sform").onsubmit=e=>{e.preventDefault();$("#sq").blur();const v=$("#sq").value.trim();if(/^(magnet:|https?:\/\/\S+\.torrent)/i.test(v)){clearSearch();incoming({uri:v});return}doSearch()};
async function doSearch(){const q=$("#sq").value.trim();if(!q)return;const gen=++sGen,box=$("#res"),scr=$("#s-search");
  scr.classList.remove("idle","has");$("#idle").innerHTML="";$("#sclr").style.display="";scr.scrollTop=0;sLast=[];sView=[];shown=0;webWait=false;sErrs="";$("#more").innerHTML="";
  box.innerHTML='<div class="skel"></div>'.repeat(6);if(!NET.down)netBar("");
  // a search that takes this long may be waiting for a name server that is down: tell, don't just load
  [7,14,22].forEach(t=>setTimeout(()=>{if(gen===sGen&&(!sLast.length||webWait))netCheck()},t*1000));
  try{const webOnly=sType==="web"&&!safeOn(),base="/api/search?q="+enc(q)+"&type="+(sType==="web"?"video":sType)+"&more="+(moreSrc()?1:0);
    // with Safe search off the video sites are searched too; they are slower, so their results
    // are added when they arrive instead of holding up the torrents
    const withWeb=!safeOn()&&(sType==="video"||sType==="");
    let webP=withWeb?api(base+"&web=only").catch(()=>null):null;
    const r=await api(base+(webOnly?"&web=only":withWeb?"&web=none":""));
    if(gen!==sGen)return;pushRecent(q);sLast=r.results||[];
    if(!sLast.length&&webP){const w=await webP;if(gen!==sGen)return;sLast=(w&&w.results)||[];webP=null}
    sHidden=r.safeSearch&&r.adult?r.hidden||0:0;sQ="";sK="";sErrs=Object.entries(r.errors||{}).map(([k,v])=>`${k}: ${v}`).join(", ");
    if(sErrs)netCheck();
    if(webP){webWait=true;webP.then(w=>{if(gen!==sGen)return;webWait=false;if(!w||w.errors&&Object.keys(w.errors).length)netCheck();
      if(w&&w.results&&w.results.length){const n=shown,sb=$("#sbar").getBoundingClientRect().bottom,
        c0=scr.scrollTop>60?[...box.querySelectorAll(".card")].find(c=>c.getBoundingClientRect().bottom>sb):null,id=c0&&sView[+c0.dataset.n]&&uriOf(sView[+c0.dataset.n]),y0=c0?c0.getBoundingClientRect().top:0;sLast=sLast.concat(w.results);scr.classList.add("has");drawFilters();const y=scr.scrollTop;drawResults();if(n>shown)addResults(n-shown);scr.scrollTop=y;
        if(id){const i=sView.findIndex(x=>uriOf(x)===id);if(i>=shown)addResults(i-shown+10);const c=box.querySelector(`.card[data-n="${i}"]`);if(c)scr.scrollTop+=c.getBoundingClientRect().top-y0}}else{const l=$("#webw");if(l)l.remove();drawMore()}})}
    if(!sLast.length&&sHidden){box.innerHTML=`<div class="note" style="grid-column:1/-1"><b>${plural(sHidden,"result")} hidden by Safe search</b>Safe search hides results filed as adult content.<br><button class="btn" data-a="unsafe">Turn off Safe search</button></div>`;return}
    if(!sLast.length){box.innerHTML=`<div class="note" style="grid-column:1/-1"><b>Nothing found for “${esc(q)}”</b>Check the spelling or try fewer words.${sErrs?`<br><small>Not available right now: ${esc(sErrs)}</small>`:""}<br>
      ${sType!==""?'<button class="btn" id="nEvery">Search everything</button> ':""}${moreSrc()?"":'<button class="btn" id="nMore">Search all sources</button> '}<button class="btn pri" id="nWatch">Keep looking for it</button></div>`;
      const on=(i,f)=>{const b=$(i);if(b)b.onclick=f};on("#nEvery",()=>{sType="";store.set("swType","");drawTypes();doSearch()});on("#nMore",()=>{store.set("swMore","1");doSearch()});on("#nWatch",()=>watchSheet(q));return}
    scr.classList.add("has");drawFilters();drawResults()}
  catch(e){netCheck();if(gen===sGen)box.innerHTML=`<div class="note" style="grid-column:1/-1"><b>The search didn't work</b>${esc(e.message)}<br><button class="btn" onclick="doSearch()">Try again</button></div>`}}
// recent searches
const recent=()=>{try{return JSON.parse(store.get("swRecent","[]"))}catch(e){return[]}};
function pushRecent(q){if(privOn())return;const r=recent().filter(x=>x.toLowerCase()!==q.toLowerCase());r.unshift(q);store.set("swRecent",JSON.stringify(r.slice(0,10)))}
let WATCH=[];
const everyLbl=m=>m<60?m+" min":m%60?m+" min":m===60?"hour":(m/60)+" hours";
function drawRecent(){if(!$("#s-search").classList.contains("idle"))return;const r=privOn()?[]:recent();
  setH($("#idle"),(r.length?`<h6>Recent searches</h6><div class="grp">${r.map((q,i)=>`<div class="row tap" data-r="${i}">${ic("clock","color:var(--mute)")}<div class="tx"><b>${esc(q)}</b></div><button class="ib mut" data-rx="${i}" aria-label="Forget">${ic("x")}</button></div>`).join("")}</div>`:"")+
  (WATCH.length?`<h6>Watching for</h6><div class="grp">${WATCH.map((x,i)=>{const st=x.status==="downloaded"?`Found and downloading: ${x.top}`:x.status==="found"?`${plural(x.found,"result")} found: ${x.top}`:x.tries?`Not found yet. Looked ${x.tries} times, last ${ago(x.lastRun)}${x.err?". "+x.err:""}`:"Searching…";
    return `<div class="row tap" data-w="${i}">${ic(x.status==="watching"?"clock":"ok","color:var("+(x.status==="watching"?"--acc":"--ok")+")")}<div class="tx"><b>${esc(x.query)}</b><span>${esc(st)}</span><span>Every ${everyLbl(x.everyMin)}${x.auto?", downloads it when found":""}</span></div><button class="ib mut" data-wm="${i}" aria-label="More">${ic("more")}</button></div>`}).join("")}</div>`:""))}
$("#idle").onclick=e=>{const t=e.target.closest("[data-rx],[data-r],[data-wm],[data-w]");if(!t)return;const d=t.dataset;
  if(d.rx!==undefined){const a=recent();a.splice(+d.rx,1);store.set("swRecent",JSON.stringify(a));drawRecent()}
  else if(d.r!==undefined){$("#sq").value=recent()[+d.r];doSearch()}
  else{const x=WATCH[+(d.wm??d.w)];if(!x)return;const go=()=>{$("#sq").value=x.query;sType=x.type||"";store.set("swType",sType);drawTypes();doSearch()};
    if(d.w!==undefined&&d.wm===undefined&&x.status!=="watching"){go();return}
    menu(x.query,[["Show results",go,{icon:"search"}],[x.status==="watching"?"Look now":"Look again",async()=>{try{await post("/api/watch/run?id="+x.id);toast("Looking…");setTimeout(loadWatches,2500)}catch(e){oops(e)}},{icon:"re"}],["Stop watching for it",async()=>{try{await post("/api/watch/remove?id="+x.id);loadWatches()}catch(e){oops(e)}},{icon:"trash",bad:true}]])}};
async function loadWatches(){try{WATCH=(await api("/api/watch")).watches||[]}catch(e){return}drawRecent();$("#n-search").textContent=WATCH.filter(w=>w.status==="found").length||""}
function watchSheet(q){let every=30,auto=false;const draw=()=>{const inp=$("#wq"),v=inp?inp.value:q;
    openSheet(`<h3>Keep looking for something</h3><div class="pad"><p class="sub">SwiftTorr searches in the background until it finds a result, and tells you.</p><input class="inp" id="wq" placeholder="Title" autocapitalize="off" autocomplete="off" spellcheck="false"></div>
    <button class="opt" id="wev">${ic("clock")}<span>Look every ${everyLbl(every)}</span>${ic("chev")}</button><button class="opt row${auto?" on":""}" id="wau">${ic("dl")}<span>Download it when found</span><i class="sw"></i></button><div class="pad" style="padding-top:10px"><button class="btn pri wide" id="wgo">Start looking</button></div>`);
    $("#wq").value=v;$("#sheet").onclick=null;$("#wau").onclick=()=>{auto=!auto;draw()};
    $("#wev").onclick=()=>{q=$("#wq").value;pick("Look every",[[5,"5 minutes"],[15,"15 minutes"],[30,"30 minutes"],[60,"hour"],[180,"3 hours"],[360,"6 hours"],[720,"12 hours"],[1440,"24 hours"]],every,v=>{every=v;$("#sheet").innerHTML="";draw()})};
    $("#wgo").onclick=async()=>{const t=$("#wq").value.trim();if(!t){$("#wq").focus();return}try{await post("/api/watch",{query:t,type:sType==="web"?"video":sType,everyMin:every,auto});closeSheet();toast("Looking for “"+t+"” every "+everyLbl(every));notifAsk();clearSearch();setTimeout(loadWatches,3000)}catch(e){oops(e)}}};draw()}
$("#sopt").onclick=()=>menu("Search options",[["Search all sources",()=>{store.set("swMore",moreSrc()?"0":"1");toast(moreSrc()?"All sources are searched":"Only The Pirate Bay is searched: faster, fewer results")},{icon:"list",sub:"Pirate Bay, 1337x, LimeTorrents, RuTracker, BitSearch, YTS, Nyaa and more. Off: Pirate Bay only, faster",on:moreSrc()}],
  ["Keep looking for something…",()=>watchSheet($("#sq").value.trim()),{icon:"clock",sub:"Not out yet? Get told when it is"}],adultOn()&&["Safe search",()=>safeOn()?askSafeOff():setSafe(true),{icon:"shield",sub:"Hide results filed as adult content",on:safeOn()}],["Private mode",()=>setPriv(!privOn()),{icon:"mask",sub:"Keep nothing about what you search or watch",on:privOn()}],["Add a magnet link or .torrent file…",addSheet,{icon:"plus"}]]);
async function setPriv(on){try{await post("/api/private?on="+(on?1:0));S.settings.private=on;document.body.classList.toggle("private",on);drawRecent();toast(on?"Private mode on: nothing you search or watch is kept":"Private mode off");if(tab==="set")buildSettings()}catch(e){oops(e)}}

// ---- play ----
let playGen=0,playHash=null;
function stepDlg(title,step,n,cancel){if(!$("#dlg .busy")||!$("#dwrap").classList.contains("on"))dialog(`<div class="busy" style="text-align:center"><div class="spin"></div><h3 style="font-size:16px"></h3><p id="stp"></p><div class="steps"><i></i><i></i><i></i></div><button class="btn wide" data-v="" style="margin-top:10px">Cancel</button></div>`,()=>{playGen++;cancel&&cancel()});
  if(title!==undefined)$("#dlg h3").textContent=title;$("#stp").textContent=step;$$("#dlg .steps i").forEach((i,k)=>i.classList.toggle("on",k<n))}
function stepEnd(){if($("#dlg .busy")){dlgDone=null;endDialog("");$("#dlg").innerHTML=""}}
const dropPlay=()=>{if(playHash){api("/api/action",{body:{hashes:[playHash],action:"removeFiles"}}).catch(()=>{});playHash=null}};
async function playHashNow(h,title,q,gen){stepDlg(undefined,"Getting the file list…",2);
  const t=setTimeout(()=>{if(gen===playGen)stepDlg(undefined,"Still looking for people who share it. Popular torrents start faster.",2)},9000);
  let p;try{p=await post(`/api/player?hash=${h}${q||""}`,{})}finally{clearTimeout(t)}if(gen!==playGen)return;
  stepDlg(undefined,"Opening the player…",3);setTimeout(()=>{if(gen===playGen)stepEnd()},700);if(p.resumeMs>0)toast("Continuing at "+fmtClock(p.resumeMs));poll();setTimeout(loadLib,1500)}
async function playResult(x,restart){const gen=++playGen;playHash=null;stepDlg(x.title,"Connecting…",1,dropPlay);
  try{const r=await post("/api/stream-add",{URI:uriOf(x)});if(gen!==playGen){if(!S.torrents.some(t=>t.hash===r.hash))post("/api/action",{hashes:[r.hash],action:"removeFiles"}).catch(()=>{});return}
    if(!S.torrents.some(t=>t.hash===r.hash))playHash=r.hash;await playHashNow(r.hash,x.title,restart?"&restart=1":"",gen)}
  catch(e){if(gen!==playGen)return;stepEnd();oops(e)}}
async function playTor(t,idx){const gen=++playGen;playHash=null;stepDlg(t.name,"Connecting…",1);
  try{await playHashNow(t.hash,t.name,idx===undefined?"":"&idx="+idx,gen)}catch(e){if(gen!==playGen)return;stepEnd();oops(e)}}
async function streamResult(x,mode){const gen=++playGen;playHash=null;stepDlg(x.title,mode==="copy"?"Getting the stream link…":"Getting the file list…",1);
  try{const r=await post("/api/stream-add",{URI:uriOf(x)});if(gen!==playGen)return;poll();
    if(mode==="copy"){stepEnd();copy(`${location.origin}/stream/${r.hash}/best?t=${TOKEN}`,"Stream link copied: open it in a video player on this phone")}
    else{await post(`/api/vlc?hash=${r.hash}`,{});if(gen===playGen)stepEnd()}}
  catch(e){if(gen!==playGen)return;stepEnd();oops(e)}}
const webErr=e=>e.message.replace(/^can't open this video: /,"").replace(/:? ?open (it|the page) in your browser instead\.?$/,"");
async function webPlay(x,quality){const gen=++playGen;stepDlg(x.title,INFO.runtime&&INFO.runtime!=="ready"?"Setting up the video tools (first time only)…":"Finding the video stream…",1);
  try{await post("/api/web/play?page="+enc(x.page)+"&title="+enc(x.title)+(quality?"&quality="+quality:""));if(gen!==playGen)return;stepDlg(undefined,"Opening the player…",3);setTimeout(()=>{if(gen===playGen)stepEnd()},700)}
  catch(e){if(gen!==playGen)return;stepEnd();toast("Can't play this here: "+webErr(e),true,["Open in a private window",()=>openPrivate(x.page)])}}
async function webQualities(x,dl){const gen=++playGen;stepDlg(x.title,"Finding the qualities…",1);
  try{const r=await api("/api/web/qualities?page="+enc(x.page));if(gen!==playGen)return;stepEnd();const qs=r.qualities||[];
    if(!qs.length){if(dl){webDownload(x);return}toast("This video has one quality only");webPlay(x);return}
    const go=dl?q=>webDownload(x,null,q):q=>webPlay(x,q),items=qs.map(q=>{const v=q.auto?"auto":String(q.height);return[q.auto?"Auto":q.label,()=>go(v),{on:v===String(r.default),sub:q.auto?(dl?"The best this video has":"Adapts to your connection"):""}]});
    if(!qs.some(q=>q.auto))items.unshift(["Auto",()=>go("auto"),{on:r.default==="auto",sub:"The best this video has"}]);menu(dl?"Download in":"Play in",items)}
  catch(e){if(gen!==playGen)return;stepEnd();toast("Can't list the qualities: "+webErr(e),true)}}
async function webDownload(x,b,quality){if(b)b.disabled=true;try{await post("/api/web/download?page="+enc(x.page)+"&title="+enc(x.title)+"&source="+enc(x.source)+(quality?"&quality="+quality:""));toast("Downloading",false,["Show",()=>show("dl")]);if(b){b.innerHTML=ic("ok");b.classList.add("on")}notifAsk();pollWeb()}catch(e){oops(e)}finally{if(b)b.disabled=false}}

// ---- my library ----
let LIB=[],LV=[];
const btih=u=>{const m=/btih:([0-9a-f]{40})/i.exec(u||"");return m?m[1].toLowerCase():""};
function libHas(x){const h=btih(x.magnet),u=uriOf(x);return LIB.some(e=>e.saved&&((h&&e.hash===h)||e.uri===u))}
async function loadLib(){try{LIB=(await api("/api/library")).library||[]}catch(e){return}drawLib()}
const libRes=e=>({title:e.title,magnet:e.uri.startsWith("magnet:")?e.uri:"",torrentUrl:e.uri.startsWith("magnet:")?"":e.uri,video:true});
function libCard(e,n){const q=quality(e.title),tags=tagH(tagsOf(e.title)),pct=e.lenMs?Math.min(100,e.posMs/e.lenMs*100):0,left=e.lenMs&&e.posMs?Math.max(0,e.lenMs-e.posMs):0;
  return `<div class="card cw" data-l="${n}"><div class="ctop">${badge(q,{video:true})}<div class="cb"><div class="ct">${esc(e.title)}</div>${tags?`<div class="tags">${tags}</div>`:""}<div class="meta">${e.size?`<span>${fmtB(e.size)}</span>`:""}${left?`<span>${fmtClock(left)} left</span>`:""}<span>${e.lastPlayed?"watched "+ago(e.lastPlayed):"saved "+ago(e.added)}</span></div>${pct?`<div class="pb"><i style="width:${pct.toFixed(1)}%"></i></div>`:""}</div></div>
   <div class="acts"><button class="btn pri" data-a="play">${ic("play")}${e.posMs?"Resume":"Play"}</button><button class="ib" data-a="more" aria-label="More">${ic("more")}</button></div></div>`}
function drawLib(){const cont=LIB.filter(e=>e.posMs>0).sort((a,b)=>b.lastPlayed-a.lastPlayed),saved=LIB.filter(e=>e.saved&&!(e.posMs>0));LV=[...cont,...saved];
  if(!LV.length){setH($("#lres"),`<div class="note"><b>Your library is empty</b>Tap the bookmark on any video in Search to save it here. What you watch shows up under Continue watching.<br><button class="btn pri" onclick="show('search')">Find something</button></div>`);return}
  let n=0;setH($("#lres"),(cont.length?`<h6>Continue watching</h6><div class="cards two">${cont.map(e=>libCard(e,n++)).join("")}</div>`:"")+(saved.length?`<h6>Saved</h6><div class="cards two">${saved.map(e=>libCard(e,n++)).join("")}</div>`:""))}
$("#lres").addEventListener("click",e=>{const b=e.target.closest("button[data-a]");if(!b)return;const x=LV[+b.closest(".card").dataset.l],it=libRes(x);
  if(b.dataset.a==="play"){playResult(it);return}
  const rm=async p=>{try{await post("/api/library/remove?id="+x.id+(p?"&progress=1":""));loadLib()}catch(e){oops(e)}};
  menu(x.title,[x.posMs>0&&["Start over",()=>playResult(it,true),{icon:"re"}],["Download and keep the file",()=>dlResult(it),{icon:"dl"}],["Open in another player",()=>streamResult(it,"vlc"),{icon:"open"}],["Copy magnet link",()=>copy(x.uri,"Magnet link copied"),{icon:"copy"}],["Share magnet link",()=>sys("shareText",{text:x.uri}).catch(oops),{icon:"share"}],null,x.posMs>0&&["Remove from Continue watching",()=>rm(1),{icon:"trash"}],x.saved&&["Remove from My Library",()=>rm(0),{icon:"trash",bad:true}]])});

// ---- downloads: torrents ----
let filter="all",sortK=store.get("swSort","added"),needle="",sel=new Set(),picking=false;
const STL={downloading:"Downloading",seeding:"Seeding",paused:"Paused",queued:"In the queue",metadata:"Getting the file list",finished:"Completed",wifi:"Waiting for Wi-Fi"};
const grpOf=t=>t.state==="paused"?"paused":t.state==="seeding"||t.state==="finished"?"done":"downloading";
const mine=()=>S.torrents.filter(t=>!t.streamOnly);
function torList(){let a=mine().filter(t=>(filter==="all"||(filter==="seeding"?t.state==="seeding":grpOf(t)===filter))&&(!needle||t.name.toLowerCase().includes(needle)));
  const by={added:(x,y)=>y.added-x.added,name:(x,y)=>x.name.localeCompare(y.name),size:(x,y)=>y.size-x.size,progress:(x,y)=>y.progress-x.progress,down:(x,y)=>y.down-x.down,ratio:(x,y)=>y.ratio-x.ratio};return a.sort(by[sortK]||by.added)}
function torStat(t){const p=[];if(t.hasInfo&&t.progress<1)p.push(`${fmtB(t.done)} of ${fmtB(t.size)}`);else if(t.hasInfo)p.push(fmtB(t.size));if(t.down>0)p.push("↓ "+fmtB(t.down)+"/s");if(t.up>0)p.push("↑ "+fmtB(t.up)+"/s");if(t.state==="downloading"&&t.eta>0&&fmtT(t.eta))p.push(fmtT(t.eta)+" left");
  if(t.state==="downloading"||t.state==="metadata"||t.state==="seeding")p.push(plural(t.peers,"peer"));return p}
function drawDl(){const all=mine(),n={all:all.length,downloading:0,seeding:0,done:0,paused:0};
  for(const t of all){n[grpOf(t)]++;if(t.state==="seeding")n.seeding++}
  const act=n.downloading+WEB.filter(d=>d.state==="downloading").length;setT($("#n-dl"),act?String(act):"");
  if(tab!=="dl")return;
  setH($("#dfil"),all.length?[["all","All"],["downloading","Downloading"],["seeding","Seeding"],["done","Completed"],["paused","Paused"]].filter(([k])=>k==="all"||n[k]||k===filter).map(([k,l])=>`<button class="chip${k===filter?" on":""}" data-f="${k}">${l} <small>${n[k]}</small></button>`).join("")+(needle?`<button class="chip on" data-f="find">“${esc(needle)}” ${ic("x")}</button>`:""):"");
  setH($("#speeds"),`<span>↓ <b>${fmtB(S.down)}/s</b></span><span>↑ <b>${fmtB(S.up)}/s</b></span>${S.free>0?`<span>${fmtB(S.free)} free</span>`:""}`);
  document.body.classList.toggle("picking",picking);if(picking)$("#seln").textContent=sel.size?sel.size+" selected":"Tap to select";
  const list=torList();
  patch($("#tors"),list,t=>t.hash,()=>`<div class="tor" role="button" tabindex="0"><div class="tx"><div class="nm"></div><div class="pb"><i></i></div><div class="st"></div></div><button class="ib mut" data-a="tog"></button></div>`,(el,t)=>{
    const c="tor "+t.state+(sel.has(t.hash)?" sel":"");if(el.className!==c)el.className=c;setT(el.querySelector(".nm"),t.name);
    const w=(t.progress*100).toFixed(1)+"%",b=el.querySelector(".pb i");if(b.style.width!==w)b.style.width=w;
    setH(el.querySelector(".st"),`<b>${STL[t.state]||t.state}${t.state==="downloading"||t.state==="paused"&&t.progress<1&&t.hasInfo?" "+(t.progress*100).toFixed(t.progress<.1?1:0)+"%":""}</b>${torStat(t).map(x=>`<span>${x}</span>`).join("")}${t.err?`<span class="err">${esc(t.err)}</span>`:""}`);
    const g=el.querySelector(".ib");setH(g,ic(t.paused?"play":"pause"));g.setAttribute("aria-label",t.paused?"Resume":"Pause")});
  setH($("#dempty"),all.length||WEB.length?(all.length&&!list.length?'<div class="mini">Nothing here with this filter.</div>':""):`<div class="note"><b>No downloads yet</b>Tap the download arrow on a search result, or add a magnet link or .torrent file.<br><button class="btn pri" onclick="addSheet()">${ic("plus")}Add torrent</button></div>`)}
$("#dfil").onclick=e=>{const b=e.target.closest("button");if(!b)return;if(b.dataset.f==="find")needle="";else filter=b.dataset.f;drawDl()};
$("#tors").addEventListener("click",e=>{const el=e.target.closest(".tor");if(!el)return;const h=el.dataset.k,t=S.torrents.find(x=>x.hash===h);if(!t)return;
  if(picking){sel.has(h)?sel.delete(h):sel.add(h);if(!sel.size)endPick();else drawDl();return}
  if(e.target.closest(".ib")){act(t.paused?"resume":"pause",[h]);return}openTor(h)});
onHold($("#tors"),".tor",el=>{if(!picking)sys("haptic").catch(()=>{});picking=true;sel.add(el.dataset.k);drawDl()});
function endPick(){picking=false;sel.clear();document.body.classList.remove("picking");drawDl()}
$("#selx").onclick=endPick;
$$("#selbar [data-s]").forEach(b=>b.onclick=()=>{const hs=[...sel],a=b.dataset.s;if(a==="more"){menu(plural(hs.length,"download")+" selected",[["Select all",()=>{torList().forEach(t=>sel.add(t.hash));drawDl()},{icon:"list"}],["Copy magnet links",()=>copy(S.torrents.filter(t=>sel.has(t.hash)).map(t=>t.magnet).join("\n"),"Magnet links copied"),{icon:"copy"}],["Check the files again",()=>act("recheck",hs),{icon:"re"}]]);return}
  if(!hs.length)return;if(a==="remove")askRemove(hs);else act(a,hs).then(endPick)});
async function act(a,hs,x){try{await post("/api/action",{hashes:hs,action:a,...x});await poll();return true}catch(e){oops(e);return false}}
function askRemove(hs,done){const one=hs.length===1&&S.torrents.find(t=>t.hash===hs[0]),fin=()=>{if(picking)endPick();done&&done()};
  menu(one?one.name:plural(hs.length,"download"),[["Remove from the list",async()=>{if(await act("remove",hs)){toast("Removed. The files stay on the phone.");fin();loadFolder()}},{icon:"x",sub:"Keep the downloaded files"}],["Remove and delete the files",async()=>{if(await ask("Delete the files too?","What was downloaded is deleted from the phone. This can't be undone.","Delete",true)&&await act("removeFiles",hs)){toast("Removed and deleted");fin();loadFolder()}},{icon:"trash",bad:true}]])}
$("#dmore").onclick=()=>menu("Downloads",[["Pause all",async()=>{try{await post("/api/m/pause-all?on=1");poll()}catch(e){oops(e)}},{icon:"pause"}],["Resume all",async()=>{try{await post("/api/m/pause-all?on=0");poll()}catch(e){oops(e)}},{icon:"play"}],null,
  ["Sort by…",()=>pick("Sort by",[["added","Newest first"],["name","Name"],["size","Size"],["progress","Progress"],["down","Download speed"],["ratio","Share ratio"]],sortK,v=>{sortK=v;store.set("swSort",v);drawDl()}),{icon:"sort"}],["Find in the list…",async()=>{const v=await prompt2("Find in the list","",needle,"Find");if(v!==null){needle=v.trim().toLowerCase();drawDl()}},{icon:"search"}],["Select…",()=>{if(mine().length){picking=true;drawDl()}},{icon:"list"}],null,
  ["Recycle bin",openTrash,{icon:"trash"}],["Change the download folder…",()=>pickDir(S.settings.downloadDir),{icon:"folder",sub:S.settings.downloadDir}]]);

// ---- one torrent ----
let tor=null,FILES=[];
function openTor(h){tor=h;FILES=[];$("#ptb").innerHTML='<div id="tsum"></div><h6 id="tfh">Files</h6><div class="grp" id="tfiles"></div><h6>Details</h6><div class="grp"><div class="info" id="tinfo"></div></div>';openPage("p-tor");drawTor();loadFiles()}
function drawTor(){const t=S.torrents.find(x=>x.hash===tor);if(!t){closePage();return}
  $("#ptn").textContent=t.name;const L=FILES.some(f=>f.media);
  setH($("#tsum"),`<div class="tor ${t.state}" style="padding:14px 15px"><div class="tx"><div class="pb" style="margin-top:2px"><i style="width:${(t.progress*100).toFixed(1)}%"></i></div><div class="st"><b>${STL[t.state]||t.state}${t.hasInfo&&t.progress<1?" "+(t.progress*100).toFixed(1)+"%":""}</b>${torStat(t).map(x=>`<span>${x}</span>`).join("")}</div>${t.err?`<div class="st"><span class="err">${esc(t.err)}</span></div>`:""}
    <div style="display:flex;gap:8px;margin-top:12px;flex-wrap:wrap">${L?`<button class="btn pri" data-x="play">${ic("play")}Play</button>`:""}<button class="btn" data-x="tog">${ic(t.paused?"play":"pause")}${t.paused?"Resume":"Pause"}</button><button class="btn bad" data-x="rm">${ic("trash")}Remove</button></div></div></div>`);
  setH($("#tinfo"),[["Size",t.hasInfo?fmtB(t.size):"not known yet"],["Downloaded",fmtB(t.done)],["Uploaded",fmtB(t.uploaded)],["Share ratio",t.ratio.toFixed(2)],["Connected",`${plural(t.seeds,"seed")}, ${plural(t.peers,"peer")}`],["Added",new Date(t.added/1e6).toLocaleString()],["Order",t.sequential?"From start to end (to watch while it downloads)":"Rarest parts first (fastest)"],["Hash",t.hash]].map(r=>`<div>${r[0]}</div><div>${esc(r[1])}</div>`).join(""))}
$("#ptb").addEventListener("click",e=>{const x=e.target.closest("[data-x]");if(!x)return;const t=S.torrents.find(v=>v.hash===tor);if(!t)return;if(x.dataset.x==="play")playTor(t);else if(x.dataset.x==="tog")act(t.paused?"resume":"pause",[t.hash]);else askRemove([t.hash],closePage)});
$("#ptm").onclick=()=>{const t=S.torrents.find(x=>x.hash===tor);if(!t)return;menu(t.name,[["Download in order, start to end",()=>act("sequential",[t.hash],{value:!t.sequential}),{icon:"list",sub:"To watch while it downloads",on:t.sequential}],["Show in the folder",()=>openEntry(t.hash,-1,true),{icon:"folder"}],["Check the files again",()=>act("recheck",[t.hash]),{icon:"re"}],null,["Copy magnet link",()=>copy(t.magnet,"Magnet link copied"),{icon:"copy"}],["Share magnet link",()=>sys("shareText",{text:t.magnet}).catch(oops),{icon:"share"}],null,["Remove…",()=>askRemove([t.hash],closePage),{icon:"trash",bad:true}]])};
async function openEntry(h,i,reveal){try{await post(`/api/open?hash=${h}${i>=0?"&idx="+i:""}${reveal?"&reveal=1":""}`,{})}catch(e){oops(e)}}
async function loadFiles(){if(!tor)return;const h=tor;let f;try{f=await api("/api/files?hash="+h)}catch(e){return}if(tor!==h)return;FILES=f||[];
  if(!FILES.length){setH($("#tfiles"),'<div class="mini" style="padding:18px">Waiting for the file list from other people who have it…</div>');return}
  if($("#tfiles")._h){$("#tfiles")._h=undefined;$("#tfiles").innerHTML=""}
  setT($("#tfh"),plural(FILES.length,"file"));
  const top=FILES.length>1&&FILES[0].path.includes("/")?FILES[0].path.split("/")[0]+"/":"",strip=top&&FILES.every(x=>x.path.startsWith(top))?top.length:0;
  patch($("#tfiles"),FILES,x=>x.index,()=>`<div class="row tap"><button class="ck2" data-c="1" aria-label="Download this file">${ic("ok")}</button><div class="tx"><b style="font-size:14px"></b><span></span></div><button class="ib mut" data-m="1" aria-label="More">${ic("more")}</button></div>`,(el,x)=>{
    el.querySelector(".ck2").classList.toggle("on",x.selected);setT(el.querySelector("b"),x.path.slice(strip));const p=x.size?x.done/x.size*100:100;setT(el.querySelector(".tx span"),(x.selected?(p>=100?"Complete, ":p.toFixed(0)+"% of "):"Not downloaded, ")+fmtB(x.size));
    el.querySelector(".tx b").style.color=x.media?"var(--acc)":""});
  drawTor()}
$("#ptb").addEventListener("click",async e=>{const el=e.target.closest("#tfiles .row");if(!el)return;const f=FILES.find(x=>String(x.index)===el.dataset.k),t=S.torrents.find(x=>x.hash===tor);if(!f||!t)return;
  if(e.target.closest("[data-c]")){f.selected=!f.selected;el.querySelector(".ck2").classList.toggle("on",f.selected);try{await post("/api/select",{hash:t.hash,skip:FILES.filter(x=>!x.selected).map(x=>x.index)});poll();loadFiles()}catch(er){oops(er);loadFiles()}return}
  const done=f.size?f.done>=f.size:true,open=()=>openEntry(t.hash,f.index);
  if(!e.target.closest("[data-m]")){if(f.media)playTor(t,f.index);else if(done)open();else toast("This file isn't complete yet");return}
  menu(f.path.slice(f.path.lastIndexOf("/")+1),[f.media&&["Play",()=>playTor(t,f.index),{icon:"play"}],f.media&&["Open in another player",async()=>{try{await post(`/api/vlc?hash=${t.hash}&idx=${f.index}`,{})}catch(er){oops(er)}},{icon:"open"}],f.media&&["Copy stream link",()=>copy(`${location.origin}/stream/${t.hash}/${f.index}?t=${TOKEN}`,"Stream link copied: open it in a video player on this phone"),{icon:"link"}],done&&["Open with another app",open,{icon:"open"}],done&&["Share the file",async()=>{try{await post(`/api/m/share?hash=${t.hash}&idx=${f.index}`)}catch(er){oops(er)}},{icon:"share"}],["Show in the folder",()=>openEntry(t.hash,f.index,true),{icon:"folder"}]])});

// ---- downloads: web videos ----
const WST={downloading:"Downloading",done:"Completed",failed:"Failed",cancelled:"Stopped",waiting:"Waiting for Wi-Fi"};
function drawWeb(){drawDl();if(tab!=="dl")return;const na=v=>v&&!/^(N\/A|NA|Unknown.*)$/.test(v)?v:"";
  patch($("#wdl"),WEB,d=>d.id,()=>`<div class="tor"><div class="tx"><div class="nm"></div><div class="pb"><i></i></div><div class="st"></div></div><button class="ib mut" data-a="more" aria-label="More">${ic("more")}</button></div>`,(el,d)=>{const pct=d.state==="done"?100:Math.round((d.progress||0)*100);
    el.className="tor "+d.state;setT(el.querySelector(".nm"),d.title);el.querySelector(".pb i").style.width=pct+"%";
    setH(el.querySelector(".st"),`<b>${WST[d.state]||d.state}${d.state==="downloading"?" "+pct+"%":""}</b><span>${esc(d.source)}</span>${d.state==="downloading"?[na(d.speed),na(d.eta)&&na(d.eta)+" left"].filter(Boolean).map(x=>`<span>${esc(x)}</span>`).join(""):""}${d.state==="failed"?`<span class="err">${esc(d.error)}</span>`:""}`)})}
$("#wdl").addEventListener("click",e=>{const el=e.target.closest(".tor");if(!el)return;const d=WEB.find(x=>x.id===el.dataset.k);if(!d)return;
  const a=(p,after)=>async()=>{try{await post(p);after&&after();pollWeb();loadFolder()}catch(er){oops(er)}},play=a("/api/m/web-share?play=1&id="+d.id);
  if(d.state==="done"&&!e.target.closest(".ib")){play();return}
  menu(d.title,d.state==="done"?[["Play",play,{icon:"play"}],["Share the file",a("/api/m/web-share?id="+d.id),{icon:"share"}],["Show in the folder",a("/api/web/downloads/action?action=open&id="+d.id),{icon:"folder"}],null,["Remove from the list",a("/api/web/downloads/action?action=remove&id="+d.id),{icon:"x",sub:"The file stays in the download folder"}]]:
   [d.state==="downloading"||d.state==="waiting"?["Stop",a("/api/web/downloads/action?action=cancel&id="+d.id),{icon:"x"}]:["Try again",a("/api/m/web-retry?id="+d.id),{icon:"re",sub:"Continues where it stopped"}],["Play instead",()=>webPlay(d),{icon:"play"}],["Open the page in a private window",()=>openPrivate(d.page),{icon:"mask"}],["Copy page link",()=>copy(d.page,"Link copied"),{icon:"copy"}],d.state!=="downloading"&&["Remove from the list",a("/api/web/downloads/action?action=remove&id="+d.id),{icon:"trash",bad:true}]])});

// ---- the download folder ----
let FO={entries:[],dir:"",free:0},foBusy=false;
const entSub=f=>[fmtB(f.size)+(f.dir?`, ${plural(f.files,"file")}`:""),new Date(f.mod*1000).toLocaleString([],{dateStyle:"medium",timeStyle:"short"}),f.inUse?"in use by a download":""].filter(Boolean).join(" · ").replace(/ · /g,", ");
const entRow=f=>`<div class="row tap" data-n="${esc(f.name)}"><span class="fic${f.video?" v":""}">${ic(f.dir?"folder":f.video?"film":"file")}</span><div class="tx"><b style="font-size:14px">${esc(f.name)}</b><span>${esc(entSub(f))}</span></div>${f.video&&!f.dir?`<button class="ib" data-p="1" aria-label="Play">${ic("play")}</button>`:""}<button class="ib mut" data-m="1" aria-label="More">${ic("more")}</button></div>`;
async function loadFolder(){if(foBusy||tab!=="dl"||document.hidden)return;foBusy=true;try{FO=await api("/api/folder");FO.entries=FO.entries||[];FO.entries.sort((a,b)=>b.mod-a.mod);drawFolder()}catch(e){}foBusy=false}
const shortDir=d=>{for(const s of INFO.storages||[])if(d&&(d===s.path||d.startsWith(s.path+"/")))return s.name+d.slice(s.path.length).split("/").join(" / ").replace(/^ \/ /," / ");return d||""};
function drawFolder(){setH($("#fold"),`<h6 style="display:flex;align-items:center;margin-bottom:4px"><span style="flex:1">Download folder</span><button class="ib mut" data-g="open" aria-label="Open in the Files app">${ic("open")}</button><button class="ib mut" data-g="trash" aria-label="Recycle bin">${ic("trash")}</button></h6><p class="sub" style="margin:-4px 2px 10px;overflow-wrap:anywhere">${esc(shortDir(FO.dir))}${FO.free>0?", "+fmtB(FO.free)+" free":""}</p>`+
  (FO.entries.length?`<div class="grp">${FO.entries.map(entRow).join("")}</div>`:'<div class="grp"><div class="mini" style="padding:20px">The download folder is empty.</div></div>'))}
const fAct=async(f,action,extra)=>{try{await post("/api/folder/action?action="+action+(f?"&name="+enc(f.name):"")+(extra||""));return true}catch(e){oops(e);return false}};
$("#fold").addEventListener("click",e=>{const g=e.target.closest("[data-g]");if(g){if(g.dataset.g==="open")fAct(null,"explore");else openTrash();return}
  const r=e.target.closest(".row[data-n]");if(!r)return;const f=FO.entries.find(x=>x.name===r.dataset.n);if(!f)return;
  if(e.target.closest("[data-p]")){fAct(f,"play");return}
  if(!e.target.closest("[data-m]")){if(f.dir)openIn(f.name);else fAct(f,f.video?"play":"open");return}
  const free=fn=>()=>{if(f.inUse)toast("A download is using it. Pause or remove that download first.",true);else fn()};
  menu(f.name,[f.video&&["Play",()=>fAct(f,"play"),{icon:"play",sub:f.dir?"The biggest video inside":""}],f.dir?["Open the folder",()=>openIn(f.name),{icon:"folder"}]:["Open with another app",()=>fAct(f,"open"),{icon:"open"}],!f.dir&&["Share",async()=>{try{await post("/api/m/share?name="+enc(f.name))}catch(er){oops(er)}},{icon:"share"}],["Show in the Files app",()=>fAct(f,"reveal"),{icon:"folder"}],null,
   ["Rename…",free(async()=>{const to=await prompt2("Rename","",f.name,"Rename");if(!to||to.trim()===f.name)return;if(await fAct(f,"rename","&to="+enc(to))){toast("Renamed");loadFolder()}}),{icon:"edit"}],
   ["Move to the recycle bin",free(async()=>{if(await fAct(f,"recycle")){toast("Moved to the recycle bin",false,["Undo",async()=>{try{const t=(await api("/api/m/trash")).items.find(x=>x.name===f.name);if(t){await post("/api/m/trash?action=restore&id="+enc(t.id));loadFolder()}}catch(er){oops(er)}}]);loadFolder()}}),{icon:"trash",bad:true}]])});
// inside a folder of the download folder
let inPath=[],IN=[];
function openIn(n){inPath.push(n);openPage("p-in");loadIn()}
async function loadIn(){$("#pin").textContent=inPath[inPath.length-1];try{IN=(await api("/api/m/in?path="+enc(inPath.join("/")))).entries||[];IN.sort((a,b)=>b.dir-a.dir||a.name.localeCompare(b.name,undefined,{numeric:true}));$("#pib").innerHTML=IN.length?`<div class="grp">${IN.map(entRow).join("")}</div>`:'<div class="note">This folder is empty.</div>'}catch(e){$("#pib").innerHTML=`<div class="note">${esc(e.message)}</div>`}}
$("#pib").addEventListener("click",e=>{const r=e.target.closest(".row[data-n]");if(!r)return;const f=IN.find(x=>x.name===r.dataset.n);if(!f)return;const go=async a=>{try{await post(`/api/m/in?path=${enc([...inPath,f.name].join("/"))}&action=${a}`)}catch(er){oops(er)}};
  if(e.target.closest("[data-m]")){menu(f.name,[f.video&&["Play",()=>go("play"),{icon:"play"}],f.dir?["Open the folder",()=>openIn(f.name),{icon:"folder"}]:["Open with another app",()=>go("open"),{icon:"open"}],!f.dir&&["Share",()=>go("share"),{icon:"share"}],["Show in the Files app",()=>go("reveal"),{icon:"folder"}]]);return}
  if(f.dir&&!e.target.closest("[data-p]"))openIn(f.name);else go(f.video?"play":"open")});
// the recycle bin
async function openTrash(){openPage("p-trash");await loadTrash()}
async function loadTrash(){let r;try{r=await api("/api/m/trash")}catch(e){oops(e);return}const box=$("#pxb");
  if(!r.items.length){box.innerHTML=`<div class="note"><b>The recycle bin is empty</b>What you delete from the download folder stays here for ${r.days} days.</div>`;return}
  box.innerHTML=`<div class="bar2"><span>${plural(r.items.length,"item")}, ${fmtB(r.items.reduce((a,x)=>a+x.size,0))}. Deleted for good after ${r.days} days.</span><button class="btn bad" id="tempty">Empty</button></div><div class="grp">${r.items.map((x,i)=>`<div class="row" data-i="${i}"><span class="fic">${ic(x.dir?"folder":"file")}</span><div class="tx"><b style="font-size:14px">${esc(x.name)}</b><span>${fmtB(x.size)}${x.dir?", "+plural(x.files,"file"):""}, deleted ${ago(x.when)}</span></div><button class="ib" data-r="1" aria-label="Restore">${ic("re")}</button><button class="ib" data-d="1" aria-label="Delete for good" style="color:var(--bad)">${ic("trash")}</button></div>`).join("")}</div>`;
  const go=async(a,x,msg)=>{try{await post("/api/m/trash?action="+a+(x?"&id="+enc(x.id):""));toast(msg)}catch(e){oops(e)}loadTrash();loadFolder()};
  $("#tempty").onclick=async()=>{if(await ask("Empty the recycle bin?","Everything in it is deleted for good.","Empty",true))go("empty",null,"The recycle bin is empty")};
  box.querySelectorAll(".row").forEach(el=>{const x=r.items[+el.dataset.i];el.querySelector("[data-r]").onclick=()=>go("restore",x,"Restored");el.querySelector("[data-d]").onclick=async()=>{if(await ask("Delete for good?",x.name,"Delete",true))go("delete",x,"Deleted")}})}

// ---- folder picker ----
let pdCur="";
async function pickDir(path){openPage("p-dir");await loadDir(path)}
async function loadDir(path){let r;try{r=await api("/api/m/dirs?path="+enc(path||""))}catch(e){if(path){const up=path.slice(0,path.lastIndexOf("/"));if(up&&up!==path){loadDir(up);return}}if(path){loadDir("");return}oops(e);return}
  pdCur=r.path||"";const box=$("#pdb");
  if(r.roots&&!r.path){$("#pdn").textContent="Choose a storage";box.innerHTML=`<div class="grp">${r.roots.map((s,i)=>`<button class="row tap" data-p="${esc(s.path)}">${ic("folder")}<div class="tx"><b>${esc(s.name)}</b><span>${esc(s.path)}</span></div>${ic("chev","color:var(--mute);margin-right:8px")}</button>`).join("")}</div>`;return}
  $("#pdn").textContent=r.name;
  box.innerHTML=`<p class="sub" style="margin:0 2px 10px;overflow-wrap:anywhere">${esc(shortDir(r.path))}${r.free>0?", "+fmtB(r.free)+" free":""}</p>
   ${r.writable?"":`<div class="bar2"><span>${INFO.allFiles?"Android doesn't let apps save here. Choose a folder inside it.":"SwiftTorr may not save here yet. Folders inside Download always work; for others allow All files access."}</span>${INFO.allFiles?"":'<button class="btn" id="pdAll">Allow</button>'}</div>`}
   <div style="display:flex;gap:8px;margin-bottom:12px"><button class="btn pri" id="pdUse" style="flex:1" ${r.writable?"":"disabled"}>Use this folder</button><button class="btn" id="pdNew" ${r.writable?"":"disabled"}>${ic("plus")}New folder</button></div>
   <div class="grp"><button class="row tap" data-p="${esc(r.parent)}">${ic("folder","color:var(--mute)")}<div class="tx"><b>${r.parent?"Up one folder":"Other storages"}</b></div></button>${r.dirs.map(d=>`<button class="row tap" data-p="${esc(r.path+"/"+d)}">${ic("folder")}<div class="tx"><b>${esc(d)}</b></div>${ic("chev","color:var(--mute);margin-right:8px")}</button>`).join("")}</div>`;
  $("#pdUse").onclick=async()=>{if(await saveSet({downloadDir:pdCur})){closePage();toast("New downloads are saved here");loadFolder()}};
  $("#pdNew").onclick=async()=>{const n=await prompt2("New folder","","SwiftTorr","Create");if(!n)return;try{const x=await post(`/api/m/mkdir?path=${enc(pdCur)}&name=${enc(n)}`);loadDir(x.path)}catch(e){oops(e)}};
  if($("#pdAll"))$("#pdAll").onclick=()=>sys("allFiles").catch(oops)}
$("#pdb").addEventListener("click",e=>{const b=e.target.closest("[data-p]");if(b)loadDir(b.dataset.p)});

// ---- add a torrent ----
function addSheet(text){openSheet(`<h3>Add torrents</h3><div class="pad"><p class="sub">Paste magnet links or links to .torrent files, one per line.</p><textarea class="inp" id="atx" placeholder="magnet:?xt=urn:btih:…" autocapitalize="off" autocomplete="off" spellcheck="false"></textarea><div style="display:flex;gap:8px;margin:10px 0"><button class="btn" id="apa" style="flex:1">${ic("copy")}Paste</button><button class="btn" id="afi" style="flex:1">${ic("file")}Choose files</button></div><button class="btn pri wide" id="aok">${ic("dl")}Download</button></div>`);
  $("#sheet").onclick=null;const tx=$("#atx");tx.value=typeof text==="string"?text:"";
  $("#apa").onclick=async()=>{try{const r=await sys("paste");if(r.text)tx.value=(tx.value.trim()?tx.value.trim()+"\n":"")+r.text;else toast("The clipboard is empty")}catch(e){oops(e)}};
  $("#afi").onclick=()=>$("#fin").click();
  $("#aok").onclick=async()=>{const v=tx.value.trim();if(!v){tx.focus();return}if(await addText(v))closeSheet()}}
$("#dadd").onclick=()=>addSheet();
async function addText(v){try{const r=await post("/api/add",{URI:v});toast(r.added?`Added ${plural(r.added,"torrent")}`:"Already in your downloads");notifAsk();poll();show("dl");return true}catch(e){oops(e);return false}}
$("#fin").onchange=async e=>{const fl=[...e.target.files];e.target.value="";closeSheet();for(const f of fl){try{await api("/api/m/add-file",{body:await f.arrayBuffer()});toast("Added "+f.name)}catch(er){toast(f.name+": "+er.message,true)}}poll();if(fl.length)show("dl")};
// a magnet link, .torrent file or text opened with or shared to the app
window.incoming=async d=>{closeSheet();
  if(d.search){show("search");$("#sq").value=d.search;doSearch();return}
  if(d.tab){show(d.tab);return}
  const name=d.name||(/[?&]dn=([^&]+)/.exec(d.uri)||[])[1],title=name?(d.name||(()=>{try{return decodeURIComponent(name.replace(/\+/g," "))}catch(e){return name}})()):"Torrent";
  const bytes=d.b64?Uint8Array.from(atob(d.b64),c=>c.charCodeAt(0)):null,addF=async s=>api("/api/m/add-file"+(s?"?stream=1":""),{body:bytes});
  menu(title,[["Play now",async()=>{if(!bytes){playResult({title,magnet:d.uri.startsWith("magnet:")?d.uri:"",torrentUrl:d.uri});return}const gen=++playGen;playHash=null;stepDlg(title,"Opening the file…",1,dropPlay);try{const r=await addF(1);if(gen!==playGen)return;if(r.added)playHash=r.hash;await playHashNow(r.hash,title,"",gen)}catch(e){if(gen===playGen){stepEnd();oops(e)}}},{icon:"play",sub:"Streams it. Nothing is saved."}],
   ["Download",async()=>{if(!bytes){addText(d.uri);return}try{const r=await addF();toast(r.added?"Added "+title:"Already in your downloads");notifAsk();poll();show("dl")}catch(e){oops(e)}},{icon:"dl",sub:"Keeps the file on the phone"}]])};

// ---- settings: every change applies at once ----
async function saveSet(ch){const old={...S.settings};S.settings={...S.settings,...ch};try{await post("/api/settings",S.settings);await poll();if(tab==="set")buildSettings();return true}catch(e){S.settings=old;oops(e);if(tab==="set")buildSettings();return false}}
const lim=v=>v>0?(v>=1024?(v/1024).toFixed(v%1024?1:0)+" MB/s":v+" KB/s"):"No limit";
const WQ=[["auto","Auto","Adapts to your connection"],["2160","4K"],["1080","1080p"],["720","720p"],["480","480p"],["360","360p"]];
async function loadInfo(){try{INFO=await api("/api/m/info")}catch(e){}}
async function buildSettings(){await loadInfo();const s=S.settings,row=(id,i,t,sub,v)=>`<button class="row tap" id="${id}">${ic(i)}<div class="tx"><b>${t}</b>${sub?`<span>${esc(sub)}</span>`:""}</div>${v!==undefined?`<span class="val">${esc(v)}</span>`:ic("chev","color:var(--mute);margin-right:8px")}</button>`,
    sw=(id,i,t,sub,on)=>`<button class="row tap${on?" on":""}" id="${id}" role="switch" aria-checked="${!!on}">${ic(i)}<div class="tx"><b>${t}</b>${sub?`<span>${esc(sub)}</span>`:""}</div><i class="sw"></i></button>`;
  $("#setb").innerHTML=`<h6>Search and content</h6><div class="grp">${sw("x_adult","adult","Adult content (18+)","Search the adult torrent sections and the adult video sites. Off: none of them is searched and no adult result is shown.",s.adult)}${s.adult?sw("x_safe","shield","Safe search","Hides adult results",!s.noSafeSearch):""}${row("x_wq","tv","Web video quality","For playing and downloading web videos. The nearest smaller size when a video lacks it.",WQ.find(q=>q[0]===(s.webQuality||"auto"))[1])}</div>
  <h6>Privacy</h6><div class="grp">${sw("x_priv","mask","Private mode","Keeps nothing about what you search or watch: no recent searches, history, resume points or preview pictures. Also hides the app in the recent-apps view and blocks screenshots.",s.private)}${row("x_clear","trash","Clear history","Recent searches, Continue watching and preview pictures")}</div>
  <h6>Downloads</h6><div class="grp">${row("x_dir","folder","Download folder",shortDir(s.downloadDir))}${sw("x_wifi","wifi","Download on Wi-Fi only","Downloads and seeding wait while you are on mobile data. Playing still works.",s.wifiOnly)}${row("x_dn","down","Download limit","",lim(s.downKBps))}${row("x_up","share","Upload limit","If downloads crawl, set about 85% of your upload speed",lim(s.upKBps))}${row("x_ma","list","Downloads at the same time","The others wait in the queue",s.maxActive)}${sw("x_seed","re","Keep sharing when finished","Seeds finished downloads until you pause them. Uses data and battery.",s.seedAfter)}${sw("x_sq","play","Download in order","For watching while it downloads",s.seqDefault)}</div>
  <h6>Streaming and connection</h6><div class="grp">${row("x_sc","film","Streaming cache","Most storage that Play may use, whatever the size of the file. Bigger means fewer pauses on slow internet.",fmtB(s.streamCacheMB*1048576).replace(/\.0+ /," ").replace(/\.00/,""))}${row("x_mc","bolt","Connections per torrent","60 suits most phones. 100 or more for fast Wi-Fi.",s.maxConns)}${sw("x_tr","link","Add public trackers","Finds people to download from faster",s.addTrackers)}${row("x_pt","set","Listening port","Changes when the app starts next time",s.listenPort)}</div>
  <h6>Phone</h6><div class="grp">${sw("x_not","bell","Notifications","Progress while downloading, and when a download or something you wait for is ready",INFO.notifications)}${sw("x_bat","bolt","Run without battery limits",INFO.battery?"Downloads keep going with the screen off":"Without this, Android may stop downloads when the screen is off",INFO.battery)}${INFO.sdk>=30?sw("x_all","folder","All files access","Only needed for a download folder outside Download, such as on an SD card",INFO.allFiles):""}${sw("x_auto","power","Start with the phone","Continues unfinished downloads after a restart",INFO.autostart)}${row("x_reg","link","Open magnet links with SwiftTorr","Tap a magnet link in any app and choose SwiftTorr, Always. Here you can change that.")}</div>
  <h6>App</h6><div class="grp">${row("x_ab","info","About SwiftTorr","Version "+(INFO.version||""))}${row("x_quit","power","Quit SwiftTorr","Stops all downloads until you open the app again")}</div>`;
  const on=(id,f)=>{const b=$("#"+id);if(b)b.onclick=f},num=(id,title,text,k,min,max)=>on(id,async()=>{const v=await prompt2(title,text,String(s[k]),"Save","num");if(v===null)return;const n=parseInt(v,10);if(!(n>=min&&n<=max)){toast(`Enter a number from ${min} to ${max}`,true);return}if(await saveSet({[k]:n})&&k==="listenPort")toast("The new port is used after you quit and open SwiftTorr again")}),
    speed=(id,title,k)=>on(id,()=>{const o=[0,256,512,1024,2048,5120,10240];if(!o.includes(s[k]))o.push(s[k]);menu(title,[...o.map(v=>[lim(v),()=>saveSet({[k]:v}),{on:v===s[k]}]),["Other…",async()=>{const v=await prompt2(title,"In KB/s. 0 means no limit.",String(s[k]),"Save","num");if(v!==null)saveSet({[k]:Math.max(0,Math.min(10000000,parseInt(v,10)||0))})},{icon:"edit"}]])}),
    phone=(id,what,x)=>on(id,async()=>{try{await sys(what,x);setTimeout(()=>{if(tab==="set")buildSettings()},700)}catch(e){oops(e)}});
  on("x_adult",async()=>{if(s.adult||await ask("Turn on adult content?","Adult content is for people aged 18 or over only. Turn it on only if you are.","I'm 18 or over"))saveSet({adult:!s.adult})});
  on("x_safe",()=>safeOn()?askSafeOff():setSafe(true));on("x_wq",()=>pick("Web video quality",WQ,s.webQuality||"auto",v=>saveSet({webQuality:v})));
  on("x_priv",()=>setPriv(!privOn()));on("x_clear",async()=>{if(!await ask("Clear history?","Forgets recent searches, Continue watching and saved preview pictures. Bookmarks and downloads stay.","Clear",true))return;try{await post("/api/history/clear");store.del("swRecent");sys("clearWeb").catch(()=>{});drawRecent();loadLib();toast("History cleared")}catch(e){oops(e)}});
  on("x_dir",()=>pickDir(s.downloadDir));on("x_wifi",()=>saveSet({wifiOnly:!s.wifiOnly}));speed("x_dn","Download limit","downKBps");speed("x_up","Upload limit","upKBps");
  on("x_ma",()=>pick("Downloads at the same time",[1,2,3,4,5,8,10,20].map(v=>[v,String(v)]),s.maxActive,v=>saveSet({maxActive:v})));on("x_seed",()=>saveSet({seedAfter:!s.seedAfter}));on("x_sq",()=>saveSet({seqDefault:!s.seqDefault}));on("x_tr",()=>saveSet({addTrackers:!s.addTrackers}));
  on("x_sc",()=>pick("Streaming cache",[[256,"256 MB"],[512,"512 MB"],[1024,"1 GB"],[2048,"2 GB"],[4096,"4 GB"],[8192,"8 GB"],[16384,"16 GB"]],s.streamCacheMB,v=>saveSet({streamCacheMB:v})));
  num("x_mc","Connections per torrent","60 suits most phones. Too many can choke a weak router.","maxConns",10,500);num("x_pt","Listening port","Open it in your router for the best speed.","listenPort",1024,65535);
  phone("x_not","notifications");phone("x_bat","battery");phone("x_all","allFiles");phone("x_auto","autostart",{on:!INFO.autostart});phone("x_reg","linkSettings");
  on("x_ab",about);on("x_quit",async()=>{if(await ask("Quit SwiftTorr?","Downloads stop until you open the app again.","Quit"))sys("quit").catch(oops)})}
function about(){openPage("p-about");$("#pab").innerHTML=`<div style="text-align:center;padding:26px 0 18px"><img src="/logo.png" width="84" height="84" alt=""><h3 style="margin:12px 0 2px;font-size:20px">SwiftTorr</h3><p class="sub">Version ${esc(INFO.version||"")} for Android</p></div>
  <div class="grp"><div class="info"><div>Phone</div><div>${esc(INFO.device||"")}</div><div>Video tools</div><div>${esc(INFO.runtime==="ready"?"Ready":INFO.runtime==="unpacking"?"Setting up…":INFO.runtime||"")}</div><div>Player</div><div>libVLC</div><div>Port</div><div>${S.port||""}</div></div></div>
  <h6>Help</h6><div class="grp"><button class="row tap" id="a_log">${ic("share")}<div class="tx"><b>Share the log file</b><span>When something doesn't work. It holds no search words in private mode.</span></div></button></div>
  <h6>Built with</h6><div class="grp"><div class="mini" style="padding:16px;text-align:left;line-height:1.6">anacrolix/torrent (MPL-2.0), libVLC by VideoLAN (LGPL-2.1), yt-dlp (Unlicense), Python (PSF), FFmpeg (GPL-3.0 build, by Termux and youtubedl-android).</div></div>`;
  $("#a_log").onclick=()=>sys("shareLog").catch(oops)}
// ask for notifications once, the first time something runs in the background
async function notifAsk(){if(store.get("swNotif","")||INFO.notifications)return;await loadInfo();if(INFO.notifications)return;store.set("swNotif","1");sys("notifications").catch(()=>{})}
window.onResumeApp=()=>{poll();if(tab==="set")buildSettings();else loadInfo();if(tab==="lib")loadLib();if(tab==="dl"){pollWeb();loadFolder()}if(pages.includes("p-dir"))loadInfo().then(()=>loadDir(pdCur))};

// ---- start ----
$("#logo").src="/logo.png";
setInterval(()=>poll(1),1000);
setInterval(()=>{if(tab==="dl"||WEB.some(d=>d.state==="downloading"))pollWeb()},1500);
setInterval(()=>{if(tab==="dl"&&!$("#scrim").classList.contains("on"))loadFolder()},4000);
setInterval(()=>{if(tor&&!document.hidden)loadFiles()},2500);
setInterval(()=>{if(!document.hidden&&tab==="search"&&WATCH.length)loadWatches();if(tab==="lib"&&!document.hidden)loadLib()},10000);
document.addEventListener("visibilitychange",()=>{if(!document.hidden)poll()});
drawTypes();drawRecent();loadInfo();loadLib();loadWatches();pollWeb();
poll().then(()=>sys("ready")).catch(()=>{});
