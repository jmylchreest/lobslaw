// The preferred Hearth layout, with task records behind its portraits.
// All records here are fixtures. The decision, portraits and conversations are
// shared with the review desk in study.js, including its reset-on-reload state.
const jobs = {
  bracken:{title:'Morning brief', time:'09:42', from:'You', purpose:'Gather the planting summary and check what changed before Thursday.', link:'Follow the brief'},
  fern:{title:'Orchard notebook', time:'09:44', from:'Bracken', purpose:'Check the source notebook for changes to the planting dates.', link:'Inspect the request'},
  pip:{title:'Planting summary', time:'09:36', from:'Bracken', purpose:'Turn this week’s planting notes into a short summary for the morning brief.', link:'Read the summary'},
};

function jobState(id){return id==='fern'?decision||'ask':id==='pip'?'key':'work'}

function workbookHome(){
  const note=!decision?'Pip has the planting summary ready. I’ve asked Fern to double-check Thursday’s date.':decision==='queued'?'Pip’s summary is ready. Fern has permission to check the date; the read is queued.':'Pip’s summary is ready. I’ll leave Thursday’s date unconfirmed; the notebook read was denied.';
  return `<section class="hero daybook-hero">
    <div class="hero-copy"><div class="kicker">Oak Hollow &nbsp;/&nbsp; Team workspace</div><h1><img src="art/hearth-lettering.webp" alt="The Hearth"></h1><p>Your team’s corner of the woods.</p></div>
    <div class="brief-note"><div class="line-label">A note from Bracken</div><blockquote>${note}</blockquote><a class="text-link" href="#brief">Ask for a briefing →</a></div>
    <figure class="hero-art">${sprig('a')}${sprig('b')}<img src="art/welcome.webp" alt=""><figcaption class="fig"><em>A woodland welcome</em></figcaption></figure>
  </section>
  <section class="attention ${decision?'clear':''}" aria-label="Attention"><span class="seal" aria-hidden="true">${decision?'✓':'?'}</span><div><div class="kicker">${decision?'Decision recorded':'One decision needs you'}</div><p>${decision==='queued'?'Fern’s notebook read is queued.':decision==='denied'?'The notebook read was denied.':'Fern needs permission to read the orchard notebook.'}</p></div><a class="btn ${decision?'alt':''}" href="#work-fern">${decision?'View receipt':'Review request'} →</a></section>
  <section><div class="section-head"><h2>Around the hearth <small>The team</small></h2><span class="fig">03 hobs</span></div><div class="crew daybook-crew">${crew.map((member,i)=>{
    const b=view(member), job=jobs[b.id];
    return `<a class="agent ${b.dye}" href="#work-${b.id}"><div class="plate"><span class="plate-tag">No. 0${i+1}</span>${image(b)}${badge(b.state||b.pose)}</div><div class="agent-info"><div class="role">${b.role}</div><h3>${b.name}</h3><p>${b.note}</p></div><div class="job-link">${b.id==='fern' && decision?'View the receipt':job.link}<span aria-hidden="true">→</span></div></a>`;
  }).join('')}</div></section>
  <section class="ledger"><div class="section-head"><h2>Recent work</h2><a class="text-link" href="#work">Open work log →</a></div>${decision?`<div class="entry"><time>Now</time><span>You ${decision==='queued'?'approved':'denied'} <a href="#work-fern">the notebook read</a>.</span><span class="kind">Decision</span></div>`:''}<div class="entry"><time>09:42</time><span>Bracken handed the <a href="#work-fern">orchard date check</a> to Fern.</span><span class="kind">Handoff</span></div><div class="entry"><time>09:36</time><span>Pip delivered the <a href="#work-pip">planting summary</a>.</span><span class="kind">Result</span></div></section>`;
}

function steps(id){
  const rows=id==='bracken'?[
    ['09:30','You requested a morning brief.'],['09:36','Pip delivered the <a href="#work-pip">planting summary</a>.'],['09:42','Bracken handed the <a href="#work-fern">date check to Fern</a>.']
  ]:id==='pip'?[
    ['09:31','Bracken assigned the planting summary to Pip.'],['09:36','Pip returned the summary to <a href="#work-bracken">Bracken’s brief</a>.']
  ]:[['09:42','Fern received the date check from <a href="#work-bracken">Bracken</a>.'],['09:44','Fern requested permission to read the notebook.']];
  if(id==='fern' && decision) rows.push(['Now',decision==='queued'?'You approved one read. The task is queued.':'You denied the request. The read was not authorised.']);
  return `<ol class="run-steps">${rows.map(([time,text])=>`<li><time>${time}</time><span>${text}</span></li>`).join('')}</ol>`;
}

function nextAction(id){
  if(id==='pip') return `<section class="result-leaf"><span class="line-label">Delivered result · by Pip</span><h3>This week’s planting</h3><dl><dt>North beds</dt><dd>Planted. No further sowing scheduled this week.</dd><dt>South beds</dt><dd>Thursday is pencilled in. The notebook check is still outstanding.</dd></dl><span class="aside-note">Delivered to Bracken at 09:36.</span></section>`;
  if(id==='bracken') return `<section class="result-leaf"><span class="line-label">Inputs for the brief</span><h3>Two pieces to bring together</h3><dl><dt>Summary</dt><dd><a href="#work-pip">Delivered by Pip →</a></dd><dt>Date check</dt><dd><a href="#work-fern">${!decision?'Waiting for your approval':decision==='queued'?'Queued for Fern':'Notebook read denied'} →</a></dd></dl></section>`;
  return `<section class="decision-leaf"><span class="line-label">${decision?'Decision receipt':'Permission requested'} · Fern</span><h3>${decision==='queued'?'Approved once':decision==='denied'?'Read denied':'Read the orchard notebook?'}</h3><code>read /workspace/orchard/notebook.md</code><p>${decision==='queued'?'The task is queued. No read or result has been recorded.':decision==='denied'?'Permission was denied. The read was not authorised.':'One read, by Fern, for this task only. Approval queues the task to resume.'}</p>${decision?'<a class="text-link" href="#review">Open review desk →</a>':'<div class="actions"><button class="btn" data-decision="queued">Approve once</button><button class="btn alt deny" data-decision="denied">Deny</button></div>'}</section>`;
}

function workLog(id){
  const b=view(crew.find(m=>m.id===id)),job=jobs[id];
  return `<header class="log-title"><div class="kicker">Oak Hollow &nbsp;/&nbsp; Today</div><h1>Work log</h1></header><div class="log-spread">
    <aside class="log-index" aria-label="Team work records"><div class="index-caption line-label">Today’s records <span>03</span></div>${['fern','bracken','pip'].map(key=>{const m=crew.find(c=>c.id===key);return `<a href="#work-${key}" ${key===id?'aria-current="page"':''}><div class="index-meta"><span>${m.name}</span><time>${key==='fern' && decision?'Now':jobs[key].time}</time></div><strong>${jobs[key].title}</strong>${badge(jobState(key))}</a>`}).join('')}</aside>
    <article class="record"><header><div class="record-intro"><div class="line-label">Work record &nbsp;/&nbsp; Oak Hollow</div><h2>${job.title}</h2>${badge(jobState(id))}</div><div class="record-art ${b.dye}">${image(b)}</div></header>
      <p class="job-purpose">${job.purpose}</p><div class="assignment-line"><span>Assigned by <b>${job.from}</b></span><span>Owner <a href="#room-${id}">${b.name}</a></span></div>
      ${nextAction(id)}<section class="run-history"><div class="line-label">What happened</div>${steps(id)}</section><a class="text-link" href="#room-${id}">Message ${b.name} →</a>
    </article></div>`;
}
