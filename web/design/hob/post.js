// A local, reset-on-refresh study. Station IDs are places to visit, not chat sessions.
const $ = id => document.getElementById(id);
const stations = {
  bracken: {name:'Bracken', place:'Gatehouse', art:'work', state:'Working', folio:'01'},
  fern: {name:'Fern', place:'Orchard', art:'ask-clay', state:'Needs approval', folio:'02'},
  pip: {name:'Pip', place:'Fireside', art:'rest-indigo', state:'Resting', folio:'03'},
};
const mail = [
  {time:'09:44', kind:'Request', text:'Fern asks to read the notebook.', station:'fern'},
  {time:'09:42', kind:'Handoff', text:'Bracken sends Fern to the orchard.', station:'bracken'},
  {time:'09:36', kind:'Delivery', text:'Pip returns the planting summary.', station:'pip'},
];
let station='fern', decision='', opened=false, assignment=null;
const oldRoutes=/^#(guide|review|brief|hearth|room-(?:bracken|fern|pip))$/;
function routeOldLink(){if(oldRoutes.test(location.hash)) location.replace('hearth.html'+location.hash)}
routeOldLink(); window.addEventListener('hashchange',routeOldLink);

function condition(id){
  const s=stations[id], queued=mail.some(m=>m.job && m.station===id);
  if(id==='fern' && decision) return decision==='approved' || queued ? ['Queued','face'] : ['Resting','rest-clay'];
  if(id==='pip' && queued) return ['Queued','face'];
  return [s.state,s.art];
}
function drawPins(){
  $('pins').innerHTML=Object.entries(stations).map(([id,s])=>{
    const [state,art]=condition(id);
    return `<button type="button" class="pin ${id}" data-station="${id}" aria-pressed="${id===station}" aria-label="${s.name}, ${s.place}: ${state}"><span class="spot"><img src="art/${art}.webp" alt=""></span><span class="station-name">${s.name}</span><span class="pin-status">${state}</span></button>`;
  }).join('');
  $('jump').textContent=decision?'View decision receipt →':'1 decision waiting →';
}
function drawEvents(){
  const list=$('events'); list.replaceChildren();
  for(const m of mail.slice(0,3)){
    const item=document.createElement('li'),button=document.createElement('button'),time=document.createElement('time');
    button.className='postmark';time.textContent=m.time+' / '+m.kind;
    button.append(time,m.text);button.onclick=()=>visit(m.station,m.job?m:null);item.append(button);list.append(item);
  }
}
const action=(key,label,secondary=false)=>`<button type="button" class="${secondary?'quiet':'ink-button'}" data-action="${key}">${label}</button>`;
function letterContents(){
  if(assignment) return ['Outgoing dispatch · Queued','Assignment posted',`<p id="job-body"></p><p class="aside">Added to ${stations[station].name}’s sample queue. Work has not started.</p>${action('station','Read station mail →')}`];
  if(station==='bracken') return ['Route slip · In progress','The morning brief',`<p>I’ve asked Fern to check the orchard notebook against Pip’s planting summary. I’ll gather both pieces for the morning brief.</p><p class="signature">Bracken</p><div class="slip"><span class="address">Handoff &nbsp; 09:42</span><p>Gatehouse → Orchard · Fern</p></div>${action('follow','Follow the handoff →')}`];
  if(station==='pip') return opened ? ['Delivered · Report 03','Planting summary',`<p><b>North beds.</b> Sowing is complete. No further planting is scheduled this week.</p><p><b>South beds.</b> Thursday is pencilled in. Fern is checking the source notebook for changes.</p><p class="signature">Pip</p>${action('station','Fold report',true)}`] : ['Finished work · Enclosure','The planting summary',`<p>The notes are sorted: the north beds are planted, and Thursday is pencilled in for the south beds. My summary is tucked inside.</p><p class="signature">Pip</p>${action('open','Unfold report →')}`];
  if(decision) return ['Decision receipt · '+(decision==='approved'?'Queued':'Denied'),decision==='approved'?'Approved once':'Read denied',`<p>${decision==='approved'?'Fern may read this file once for this task. The task is queued; the read has not run.':'Fern was not granted permission to read this file. The notebook request is closed.'}</p><div class="slip"><span class="address">Requested operation</span><code>read /workspace/orchard/notebook.md</code></div>${action('follow-bracken','Return to Bracken →')}`];
  if(opened) return ['Human decision · Permission','Review this read',`<p>Fern needs the orchard notebook to check planting dates for Bracken’s brief.</p><div class="slip"><span class="address">Requested operation</span><code>read /workspace/orchard/notebook.md</code></div><p class="aside">Approve one read by Fern for this task only. Approval queues the task; it does not execute the read.</p><div class="actions">${action('approve','Approve once')}${action('deny','Deny',true)}</div>`];
  return ['Incoming · Needs your approval','May I open the orchard notebook?',`<p>Bracken asked me to check this week’s planting dates. The last entry is in the orchard notebook. May I read it for the morning brief?</p><p class="signature">Yours, Fern</p>${action('open','Inspect request →')}`];
}
function drawLetter(){
  const s=stations[station],from=assignment?'You':s.name,to=assignment?s.name:'You', [kind,title,body]=letterContents();
  $('folio').textContent='Station '+s.folio+' / 03';
  $('dispatch').innerHTML=`<div class="letterhead"><div class="address">From &nbsp;<b>${from}</b><br>To &nbsp;&nbsp;&nbsp;<b>${to}</b><br>${s.place} station</div><div class="stamp" aria-hidden="true"><img src="art/cottage.webp" alt="">HOB POST</div></div><span class="kind">${kind}</span><h2 id="subject">${title}</h2>${body}`;
  if(assignment) $('job-body').textContent=assignment.job;
  const jobs=mail.filter(m=>m.job && m.station===station);
  if(jobs.length){
    const box=document.createElement('details'),summary=document.createElement('summary'),ol=document.createElement('ol');
    box.className='queues';summary.textContent=`${jobs.length} posted assignment${jobs.length===1?'':'s'}`;
    for(const m of jobs){const li=document.createElement('li');li.textContent=m.job;ol.append(li)}
    box.append(summary,ol);$('dispatch').append(box);
  }
}
function visit(id, sent=null){
  station=id; assignment=sent; opened=false; drawPins(); drawLetter(); $('dispatch').focus();
}
$('pins').onclick=e=>{const pin=e.target.closest('[data-station]');if(pin)visit(pin.dataset.station)};
$('jump').onclick=()=>visit('fern');
$('map-mode').onclick=e=>{
  const list=document.querySelector('.chart').classList.toggle('listing');
  e.currentTarget.textContent=list?'Use illustrated map':'Use station list';e.currentTarget.setAttribute('aria-pressed',String(list));
};
$('dispatch').onclick=e=>{
  const k=e.target.closest('[data-action]')?.dataset.action;
  if(k==='follow')return visit('fern');if(k==='follow-bracken')return visit('bracken');
  if(k==='approve'||k==='deny'){
    if(decision || !opened || station!=='fern')return;
    decision=k==='approve'?'approved':'denied';
    mail.unshift({time:'Now',kind:'Decision',text:`You ${decision} Fern’s notebook request.`,station:'fern'});
    $('notice').textContent=decision==='approved'?'Approved once. Task queued.':'Permission denied.';drawEvents();drawPins();
  }else if(k==='open') opened=true;else if(k==='station'){assignment=null;opened=false}else return;
  drawLetter();$('dispatch').focus();
};
$('write').onclick=()=>{$('to').value=station;$('envelope').showModal();$('to').focus()};
$('cancel').onclick=()=>$('envelope').close();
$('compose').onsubmit=e=>{
  e.preventDefault();const job=$('job').value.trim(),id=$('to').value;if(!job){$('job').focus();return}
  const m={time:'Now',kind:'Assignment',text:`You posted a job to ${stations[id].name}.`,station:id,job};
  mail.unshift(m);$('job').value='';$('envelope').close();drawEvents();visit(id,m);$('notice').textContent=`Assignment queued for ${stations[id].name}.`;
};
drawPins();drawEvents();drawLetter();
