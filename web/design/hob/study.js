// An offline design study. Sample decisions and drafts live only in this tab.
const main = document.querySelector('main');
const hasWorkbook = document.body.hasAttribute('data-workbook');
const crew = [
  {id:'bracken', name:'Bracken', role:'Coordinator', dye:'moss', pose:'work', note:'Putting together the morning brief.', remit:'Keeps track of assignments and gathers the team’s findings.'},
  {id:'fern', name:'Fern', role:'Researcher', dye:'clay', pose:'ask', note:'Waiting to read the orchard notebook.', remit:'Checks source notes and brings back the useful details.'},
  {id:'pip', name:'Pip', role:'Writer', dye:'indigo', pose:'rest', note:'Finished the planting summary.', remit:'Turns field notes into clear, short summaries.'},
];
const poses = {work:['Working','M3 12L12 3M5 3H12V10'], ask:['Needs approval','M5 5a3 3 0 1 1 4 3c-1 .5-1.5 1-1.5 2.2M7.5 12.7v.4'], rest:['Resting','M11 2A6 6 0 1 0 14 11 7 7 0 0 1 11 2Z'], key:['Completed','M2 8L6 12 14 3'], queued:['Queued','M8 1.5a6.5 6.5 0 1 0 .1 0M8 4V8L11 9.5'], denied:['Denied','M3 8H13']};
const colors = {moss:'#64774a',clay:'#ac6945',indigo:'#617d92'};
const guide = {dye:'clay',pose:'work',sound:false,motion:true};
let decision = '', audio;
const drafts = {}, sent = {};
const paint = (pose,dye) => `art/${pose}${dye==='moss'?'':'-'+dye}.webp`;
const badge = (status) => `<span class="state ${status}"><svg aria-hidden="true" width="12" height="12" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-linecap="round" stroke-linejoin="round" stroke-width="1.8"><path d="${poses[status][1]}"/></svg>${poses[status][0]}</span>`;
const view = (b) => b.id==='fern' && decision ? {...b, pose:decision==='queued'?'face':'rest',state:decision==='queued'?'queued':'rest',note:decision==='queued'?'Approved once; waiting for a worker.':'Notebook request denied. Available for work.'} : b;
const image = (b) => `<img class="pose ${b.pose}" src="${b.pose==='face'?'art/face.webp':paint(b.pose,b.dye)}" alt="">`;
const sprig = (side) => `<svg class="sprig ${side}" aria-hidden="true" viewBox="0 0 100 100" fill="none" stroke="currentColor" stroke-width="1.3"><path d="M17 100Q28 64 81 11M33 70Q12 65 10 41Q31 48 33 70ZM45 54Q31 39 34 23Q47 35 45 54ZM58 39Q49 20 57 7Q65 23 58 39ZM38 64Q56 49 74 54Q57 69 38 64ZM54 45Q73 31 88 36Q74 48 54 45ZM70 23Q79 6 95 4Q91 19 70 23Z"/></svg>`;

function hearth(){
  const attention = !decision;
  return `<section class="hero"><div class="hero-copy"><div class="kicker">Oak Hollow &nbsp;/&nbsp; Team workspace</div><h1><img src="art/hearth-lettering.webp" alt="The Hearth"></h1><p>Your hobs, their work, and what needs you.</p><a class="text-link" href="#brief">Ask Bracken for a briefing →</a></div><figure class="hero-art">${sprig('a')}${sprig('b')}<img src="art/welcome.webp" alt=""><figcaption class="fig">Fig. I <i>/</i> <em>A woodland welcome</em></figcaption></figure></section>
  <section class="attention ${attention?'':'clear'}" aria-label="Attention"><span class="seal" aria-hidden="true">${attention?'?':'✓'}</span><div><div class="kicker">${attention?'One decision needs you':'No decisions waiting'}</div><p>${attention?'Fern needs permission to read the orchard notebook.':decision==='queued'?'Fern’s notebook request is queued.':'The notebook request was denied.'}</p></div><a class="btn ${attention?'':'alt'}" href="#review">${attention?'Review request':'View decision'} <span aria-hidden="true">→</span></a></section>
  <section><div class="section-head"><h2>Around the hearth <small>The team</small></h2><span class="fig">03 Hobs</span></div><div class="crew">${crew.map((member,i)=>{const b=view(member);return `<a href="#room-${b.id}" class="agent ${b.dye}"><div class="plate"><span class="plate-tag">No. 0${i+1}</span>${image(b)}</div><div class="agent-info"><div class="role">${b.role}</div><div class="name-row"><h3>${b.name}</h3><span class="arrow" aria-hidden="true">→</span></div>${badge(b.state||b.pose)}<p>${b.note}</p></div></a>`}).join('')}</div></section>
  <section class="ledger"><div class="section-head"><h2>Recent work</h2><span class="fig">Today</span></div>${decision?`<div class="entry"><time>Now</time><span>You ${decision==='queued'?'approved':'denied'} <a href="#review">Fern’s notebook request</a>.</span><span class="kind">Decision</span></div>`:''}<div class="entry"><time>09:42</time><span><a href="#room-bracken">Bracken</a> asked Fern to check the orchard notebook.</span><span class="kind">Handoff</span></div><div class="entry"><time>09:36</time><span><a href="#room-pip">Pip</a> finished the planting summary.</span><span class="kind">Completed</span></div></section>`;
}
function profile(b){return `<aside class="profile ${b.dye}">${image(b)}<div class="line-label">${b.role} · Oak Hollow</div><h2>${b.name}</h2>${badge(b.state||b.pose)}<p>${b.remit}</p></aside>`}
function review(){
  return `<header class="pagehead"><div class="kicker">Review desk &nbsp;/&nbsp; Task permission</div><h1>Read the orchard notebook</h1><p>A decision about one task, requested by Fern.</p></header><div class="spread">${profile(view(crew[1]))}<article class="panel"><span class="line-label">Request 01 &nbsp;·&nbsp; Sample task</span><h2>${decision?'Decision recorded':'Fern needs your approval'}</h2>${badge(decision||'ask')}<p>Bracken asked Fern to check the orchard notes for the morning brief. Fern has requested read access to this file.</p><div class="info"><div class="line-label">Requested operation</div><code>read /workspace/orchard/notebook.md</code></div><details><summary>Assignment and evidence</summary><p><b>From Bracken:</b> “Check the notebook for changes to this week’s planting dates.”</p><p>No execution receipt has been recorded for this operation.</p></details>${decision?`<p>${decision==='queued'?'Approved once. The task is queued; the read has not run.':'Permission denied. This operation was not authorised.'}</p><a class="btn" href="#hearth">Back to the Hearth →</a> <button class="btn alt" data-decision="">Reset sample</button>`:`<p>Approval permits this read once, for Fern on this task only. It queues the task to resume.</p><div class="actions"><button class="btn" data-decision="queued">Approve once</button><button class="btn alt deny" data-decision="denied">Deny</button></div>`}<p class="aside-note">Design preview · No files are accessed.</p></article></div>`;
}
const conversations = {
  bracken: [['You','Pull together a morning brief for the team.'],['Bracken','Pip has finished the planting summary. I’ve asked Fern to check the source notebook for any date changes.']],
  fern: [['Bracken · Assignment','Check the notebook for changes to this week’s planting dates.'],['Fern','I need permission to read the orchard notebook for this task.']],
  pip: [['Bracken · Assignment','Summarise this week’s planting notes.'],['Pip','The summary is ready. The north beds are planted; the south beds are scheduled for Thursday.']],
};
function room(member){
  const b=view(member);
  return `<header class="pagehead"><a class="back" href="#hearth">← The Hearth</a><div class="kicker">Oak Hollow &nbsp;/&nbsp; Conversation</div><h1>With ${b.name}</h1></header><div class="spread">${profile(b)}<section class="panel"><div class="section-head"><h2>Conversation</h2><span class="fig">Field notes</span></div>${conversations[b.id].map(([name,text])=>`<div class="turn"><div class="line-label">${name}</div><p>${text}</p></div>`).join('')}${b.id==='fern'?`<div class="attention"><div><div class="kicker">Task permission</div><p>${decision?poses[decision][0]:'Waiting for a decision'}</p></div><a class="btn alt" href="#review">View request →</a></div>`:''}<div id="local-turns"></div><form class="composer"><label for="draft" class="line-label">Message ${b.name}</label><textarea id="draft" rows="2" placeholder="Write a note…"></textarea><div class="actions"><button class="btn">Add to sample thread</button><span class="aside-note">Local preview only.</span></div></form></section></div>`;
}
function controls(field,values){return values.map(value=>`<button type="button" data-${field}="${value}" aria-pressed="${guide[field]===value}">${field==='dye'?`<i class="dot" style="background:${colors[value]}"></i>${value[0].toUpperCase()+value.slice(1)}`:poses[value][0]}</button>`).join('')}
function fieldGuide(){return `<header class="pagehead"><div class="kicker">Hob &nbsp;/&nbsp; Art direction</div><h1>The field guide</h1><p>Keep the shirt; change the pose. Try Fern in each state, then listen to the little two-note call that could mark a finished task.</p></header><div class="spread guide-spread"><figure class="exhibit ${guide.dye}"><img class="pose ${guide.pose}" src="${paint(guide.pose,guide.dye)}" alt="Fern wearing a ${guide.dye} shirt"><figcaption><span class="line-label">Character study · No. 02</span><h2>Fern</h2>${badge(guide.pose)}</figcaption></figure><section class="panel"><div class="kicker">Illustration proof</div><h2>One hob, four moments</h2><fieldset class="options"><legend class="line-label">01 / Shirt colour</legend><div class="option-row">${controls('dye',Object.keys(colors))}</div></fieldset><fieldset class="options"><legend class="line-label">02 / Work state</legend><div class="option-row">${controls('pose',['work','ask','rest','key'])}</div></fieldset><fieldset class="options"><legend class="line-label">03 / Feedback</legend><label class="check"><input id="motion" type="checkbox" ${guide.motion?'checked':''}> Gentle movement (respects device settings)</label><label class="check"><input id="sound" type="checkbox" ${guide.sound?'checked':''}> Play a call on sample completion</label></fieldset><button class="btn" id="finish">Try a completion <span aria-hidden="true">♪</span></button><p class="aside-note">A short call and a visible receipt. Never sound on page load.</p></section></div>`}

async function call(){
  // Called in direct response to a gesture, never while painting a screen.
  const Context = window.AudioContext || window.webkitAudioContext;
  if (!Context) return;
  try { audio ||= new Context(); await audio.resume();
    for (const [delay,hz] of [[0,523.25],[.12,698.46]]) {
      const t=audio.currentTime+delay, osc=audio.createOscillator(), gain=audio.createGain();
      osc.type='sine'; osc.frequency.setValueAtTime(hz,t); osc.frequency.exponentialRampToValueAtTime(hz*.97,t+.14);
      gain.gain.setValueAtTime(.0001,t); gain.gain.exponentialRampToValueAtTime(.055,t+.016); gain.gain.exponentialRampToValueAtTime(.0001,t+.19);
      osc.connect(gain); gain.connect(audio.destination); osc.start(t); osc.stop(t+.20); osc.onended=()=>{osc.disconnect();gain.disconnect();};
    }
  } catch { /* The visible receipt is sufficient if playback is unavailable. */ }
}
function announce(text){document.querySelector('#notice').textContent=text}
function render(navigated=false){
  const target=location.hash.slice(1), member=crew.find(b=>target==='room-'+b.id || (b.id==='bracken' && target==='brief'));
  const workId=hasWorkbook && (target==='work'?'fern':crew.find(b=>target==='work-'+b.id)?.id);
  const section=member?'room':workId?'work':['guide','review'].includes(target)?target:'hearth';
  document.querySelector('#count').textContent=decision?'':'1';
  for(const link of document.querySelectorAll('nav a')){
    if(link.hash==='#'+(section==='room'?'hearth':section)) link.setAttribute('aria-current','page'); else link.removeAttribute('aria-current');
  }
  document.body.classList.toggle('still',!guide.motion);
  main.innerHTML=member?room(member):section==='guide'?fieldGuide():section==='review'?review():workId?workLog(workId):hasWorkbook?workbookHome():hearth();
  if(hasWorkbook && (member || section==='review')){
    const id=member?.id || 'fern';
    main.querySelector('.profile').insertAdjacentHTML('beforeend',`<a class="text-link related-work" href="#work-${id}">Open work record →</a>`);
  }
  document.title=`${member?'With '+member.name:section==='guide'?'Field guide':section==='review'?'Review desk':workId?'Work log':'The Hearth'} · Hob design study`;
  if(member){
    const field=document.querySelector('#draft');
    field.value=drafts[member.id]??(target==='brief'?'Brief me on the team’s work and anything that needs me.':'');
    field.oninput=()=>{drafts[member.id]=field.value};
    const add=(text)=>{const row=document.createElement('div'); row.className='turn'; const who=document.createElement('b');who.className='line-label';who.textContent='You · Sample note'; const line=document.createElement('p');line.textContent=text;row.append(who,line);document.querySelector('#local-turns').append(row)};
    (sent[member.id]||[]).forEach(add);
    document.querySelector('.composer').onsubmit=(e)=>{e.preventDefault();const text=field.value.trim();if(!text)return;(sent[member.id]??=[]).push(text);add(text);drafts[member.id]='';field.value='';field.focus();announce('Note added to sample thread.')};
  }
  if(navigated){main.focus({preventScroll:true});window.scrollTo(0,0);}
}
main.addEventListener('click',e=>{
  const b=e.target.closest('button'); if(!b)return;
  if('decision' in b.dataset){decision=b.dataset.decision;render();main.focus();announce(decision?`Sample decision: ${poses[decision][0]}.`:'Sample reset.');return;}
  for(const prop of ['dye','pose']) if(prop in b.dataset){guide[prop]=b.dataset[prop];render();document.querySelector(`[data-${prop}="${guide[prop]}"]`).focus();announce(prop==='dye'?`${guide.dye} shirt`:poses[guide.pose][0]);return;}
  if(b.id==='finish'){guide.pose='key';if(guide.sound)void call();render();document.querySelector('#finish').focus();announce('Fern completed the sample task.');}
});
main.addEventListener('change',e=>{if(e.target.id==='sound')guide.sound=e.target.checked;if(e.target.id==='motion'){guide.motion=e.target.checked;document.body.classList.toggle('still',!guide.motion)}});
document.querySelector('.skip').addEventListener('click',e=>{e.preventDefault();main.focus()});
window.addEventListener('hashchange',()=>render(true)); render();
