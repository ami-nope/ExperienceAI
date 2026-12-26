import {chromium} from 'playwright'
import assert from 'node:assert/strict'
import {resolve} from 'node:path'
import {createServer} from 'node:http'
import {writeFile,cp,mkdir,readFile} from 'node:fs/promises'
import {setTimeout as delay} from 'node:timers/promises'

// Real Chromium fixture simulating Netflix-style dynamic rendering:
// - Icon-only SVG search button with <svg><title>Search</title></svg> (no visible text)
// - Expandable search input with placeholder "Titles, people, genres" (no "search" keyword)
// - Delayed control rendering after profile change (MutationObserver wait)
// - Active profile verification (AMIYA vs Guest mismatch on /browse)
// - Verified advancing <video> playback vs paused <video> rejection
// - Scoped capture_tab allowed on safe page and blocked on password form
const html=`<!doctype html><meta charset="utf-8"><title>StreamLab</title>
<style>
  body { font-family: sans-serif; background: #141414; color: #fff; margin: 0; padding: 16px; }
  header { display: flex; align-items: center; gap: 16px; }
  .icon-btn { background: transparent; border: 1px solid #444; color: #fff; width: 32px; height: 32px; cursor: pointer; display: inline-flex; align-items: center; justify-content: center; }
  .search-wrap input { width: 220px; padding: 4px 8px; }
</style>
<header id="hdr"></header>
<main id="app">
  <section id="gate">
    <h1>Who's watching?</h1>
    <button data-uia="profile-link-amiya" onclick="chooseProfile('AMIYA')">AMIYA</button>
    <button data-uia="profile-link-guest" onclick="chooseProfile('Guest')">Guest</button>
  </section>
</main>
<script>
window.__activeProfile = null;
function renderBrowse(profile){
  window.__activeProfile = profile;
  history.pushState({}, '', '/browse');
  document.body.setAttribute('aria-busy', 'true');
  document.getElementById('app').innerHTML = '<h1>Loading browse...</h1>';
  // Async header + delayed icon-only search trigger hydration (simulates React SPA)
  setTimeout(()=>{
    document.body.removeAttribute('aria-busy');
    document.getElementById('hdr').innerHTML =
      '<div class="account-menu-item" data-uia="account-menu" aria-label="'+profile+' - Account &amp; Settings"><img alt="'+profile+'" width="24" height="24" src="data:image/gif;base64,R0lGODlhAQABAIAAAAAAAP///yH5BAEAAAAALAAAAAABAAEAAAIBRAA7"></div>' +
      '<div id="search-slot"></div>';
    document.getElementById('app').innerHTML = '<h1>Home</h1><div id="catalog"></div><div id="player"></div>';
    // Delay the icon-only SVG search button even after /browse settles!
    setTimeout(()=>{
      const slot = document.getElementById('search-slot');
      slot.innerHTML = '<button class="icon-btn" data-uia="search-box-launcher" onclick="openSearch()"><svg width="18" height="18" viewBox="0 0 24 24"><title>Search</title><circle cx="11" cy="11" r="7" stroke="#fff" fill="none"/></svg></button>';
    }, 260);
  }, 220);
}
function chooseProfile(profile){ renderBrowse(profile); }
function openSearch(){
  const slot = document.getElementById('search-slot');
  // Delayed input with placeholder "Titles, people, genres" (no "search" in label/type=text!)
  setTimeout(()=>{
    slot.innerHTML = '<div class="search-wrap" data-uia="search-box"><input type="text" placeholder="Titles, people, genres" data-uia="search-box-input"></div>';
    const inp = slot.querySelector('input');
    inp.focus();
    inp.addEventListener('keydown', (e)=>{
      if(e.key !== 'Enter') return;
      e.preventDefault();
      const q = inp.value.trim();
      history.pushState({}, '', '/search?q=' + encodeURIComponent(q));
      document.getElementById('catalog').innerHTML =
        '<div role="grid"><a href="/title/70143836" id="show-link"></a></div>';
      const a = document.getElementById('show-link');
      a.textContent = q==='breakin bad'?'Breaking Bad':q;
      a.onclick = (ev) => openShow(ev, a.textContent);
    });
  }, 180);
}
function openShow(ev, title){
  ev.preventDefault();
  history.pushState({}, '', '/title/70143836');
  document.getElementById('app').innerHTML =
    '<h1>'+title+'</h1>' +
    '<button data-uia="play-button" onclick="startVideo(true)">Play</button>' +
    '<button id="paused-play" onclick="startVideo(false)">Play Paused</button>' +
    '<div id="player"></div>';
}
function startVideo(shouldPlay){
  const p = document.getElementById('player');
  p.innerHTML = '';
  const v = document.createElement('video');
  v.muted = true; v.width = 160; v.height = 90; v.style.display = 'block';
  const c = document.createElement('canvas'); c.width = 64; c.height = 36;
  const ctx = c.getContext('2d'); let f = 0;
  setInterval(()=>{ ctx.fillStyle = f++%2?'#226':'#262'; ctx.fillRect(0,0,64,36); }, 50);
  if(window.testClip){v.src=window.testClip;v.loop=true}
  else if(c.captureStream) v.srcObject = c.captureStream(10);
  p.appendChild(v);
  if(shouldPlay) v.play().catch(()=>{});
}
</script>`

const pwHtml=`<!doctype html><meta charset="utf-8"><title>Login</title><form><input type="password" aria-label="Password"></form>`
const safeHtml=`<!doctype html><meta charset="utf-8"><title>Safe Page</title><main><h1>Safe Browse View</h1><p>No sensitive inputs.</p></main>`

const server=createServer((req,res)=>{
 const u=new URL(req.url||'/','http://127.0.0.1')
 res.writeHead(200,{'Content-Type':'text/html; charset=utf-8'})
 if(u.pathname==='/login'){res.end(pwHtml);return}
 if(u.pathname==='/safe'){res.end(safeHtml);return}
 res.end(html)
})
await new Promise(r=>server.listen(0,'127.0.0.1',r))
const baseUrl='http://127.0.0.1:'+server.address().port
const ext=resolve('artifacts/dynamic-lab')
await mkdir('artifacts',{recursive:true})
await cp('dist',ext,{recursive:true})
const manifest=JSON.parse(await readFile('dist/manifest.json','utf8'))
manifest.host_permissions=['<all_urls>']
await writeFile(ext+'/manifest.json',JSON.stringify(manifest))

// Exercise the same native-message boundary without accessing a real host.
await writeFile(ext+'/worker.js','('+(function(){
 const replies=new Map()
 let receive
 chrome.runtime.connectNative=()=>({
  onDisconnect:{addListener(){}},onMessage:{addListener(fn){receive=fn}},
  postMessage(m){
   if(m.kind==='reply'){replies.get(m.id)?.(m.result);replies.delete(m.id)}
  }
 })
 self.request=fields=>new Promise(resolve=>{
  const id=crypto.randomUUID()
  replies.set(id,resolve)
  receive({v:1,id,kind:'execute',taskId:'test-task',...fields})
 })
 self.end=id=>receive({v:1,kind:'task_end',id,phase:'completed'})
}).toString()+')();\n'+await readFile(ext+'/worker.js','utf8'))
const ctx=await chromium.launchPersistentContext('',{headless:true,channel:'chromium',args:['--disable-extensions-except='+ext,'--load-extension='+ext]})
try{
 const worker=ctx.serviceWorkers()[0]??await ctx.waitForEvent('serviceworker',{timeout:6000})
 const extBase='chrome-extension://nkjnkkpibenkbdadagcoakomaklaebei/'
 assert.equal(worker.url(),extBase+'worker.js')
 const page=ctx.pages()[0],ui=await ctx.newPage()
 ui.on('pageerror',e=>console.error('UI ERROR:',e))
 page.on('pageerror',e=>console.error('PAGE ERROR:',e))
 await ui.goto(extBase+'panel.html')
 await page.goto(baseUrl+'/')
 await page.bringToFront()
 const send=(kind,fields={})=>ui.evaluate(m=>chrome.runtime.sendMessage(m),{kind,...fields})
 async function until(condition,time=12000){
  let state
  for(const end=Date.now()+time;Date.now()<end;){
   state=await send('get');if(condition(state))return state;await delay(40)
  }
  throw Error(JSON.stringify(state).slice(0,900))
 }
 const run=async(text,expected='Completed')=>{
  const before=(await send('get')).started
  await send('run',{text})
  const s=await until(s=>s.started!==before&&!s.running,15000)
  console.log('[dynamic]',text,'->',s.phase,s.elapsed+'ms',s.error||'',s.lastErrorCode||'')
  assert.equal(s.phase,expected,s.error)
  return s
 }
 const armed=await send('arm',{mode:'Browser Autopilot'})
 assert.ok(armed.p?.armed)
 await ui.bringToFront()

 // Desktop actions share one indicator, even between separate native calls.
 await page.goto(baseUrl+'/safe')
 await page.bringToFront()
 await page.evaluate(()=>{
  document.querySelector('main').innerHTML='<button aria-pressed="false">Details</button>'
 })
 const request=fields=>worker.evaluate(fields=>self.request(fields),fields)
 const obs=await request({operation:'observe'})
 assert.ok(obs.observationId)
 const overlay='html > div[aria-hidden=true]'
 await page.waitForSelector(overlay)
 await page.evaluate(selector=>{
  window.indicator=document.querySelector(selector)
  window.activations=0
  const old=document.querySelector('button'),newNode=old.cloneNode(true)
  old.replaceWith(newNode)
  newNode.onclick=()=>{window.activations++;newNode.setAttribute('aria-pressed','true')}
  const shield=document.createElement('div')
  shield.style.cssText='position:fixed;inset:0;background:white;z-index:50'
  document.body.append(shield)
  setTimeout(()=>shield.remove(),250)
 },overlay)
 const activated=await request({operation:'click_element',target:'Details',elementId:obs.elements[0].automationId,observationId:obs.observationId})
 assert.ok(activated.success,activated.message)
 assert.deepEqual(await page.evaluate(()=>[window.indicator.isConnected,window.activations]),[true,1])
 assert.equal((await send('get')).taskActive,true)
 await worker.evaluate(()=>self.end('other-task'))
 assert.equal((await send('get')).taskActive,true)
 await worker.evaluate(()=>self.end('test-task'))
 await page.waitForSelector(overlay,{state:'detached'})
 assert.equal((await send('get')).taskActive,false)
 await page.evaluate(()=>{document.querySelector('button').setAttribute('aria-pressed','false')})
 await page.locator('button').hover()
 await run('click on this')
 assert.equal(await page.evaluate(()=>window.activations),2)
 await page.goto(baseUrl+'/')
 await ui.bringToFront()

 // 1. Profile selection verifies active profile + waits for delayed browse hydration + discovers icon-only SVG search button.
 const prof=await run('select profile AMIYA')
 assert.equal(prof.observed?.activeProfile,'AMIYA','activeProfile must be verified as AMIYA')
 const searchCtrl=prof.observed?.controls?.find(c=>c.kind==='search_trigger'||/^search$/i.test(c.name))
 assert.ok(searchCtrl,'Icon-only SVG search button must be discovered after async hydration: '+JSON.stringify(prof.observed?.controls))

 // 2. Requesting Guest while AMIYA is active on /browse MUST NOT falsely succeed!
 const mismatch=await run('select profile Guest','Failed')
 assert.match(mismatch.error,/AMIYA|not "Guest"/i)

 // 3. Expandable icon-only search trigger -> delayed input ("Titles, people, genres") -> SPA results.
 const sr=await run('search for Breaking Bad')
 assert.match(page.url(),/\/search\?q=Breaking/)
 assert.match(sr.observed?.controls?.map(c=>c.name).join('|')||'',/Breaking Bad/)

 // 4. Open show details page and verify active advancing <video> playback.
 await run('click Breaking Bad')
 assert.match(page.url(),/\/title\/70143836$/)
 // Confirm paused playback fails verification.
 await page.click('#paused-play')
 const paused=await run('check playback')
 assert.equal(paused.observed?.playback?.playing,false,'Paused video must report playing=false')
 // Activate real advancing playback via Play button.
 await run('click Play')
 await delay(250)
 const playing=await run('check playback')
 assert.equal(playing.observed?.playback?.playing,true,'Advancing video must report playing=true')
 assert.equal(playing.observed?.playback?.advancing,true)

 // 5. Scoped capture_tab works on safe authorized active tab and blocks filled inputs + password forms.
 await page.bringToFront()
 const capFilledBlocked=await run('capture_tab','Failed')
 assert.match(capFilledBlocked.error,/private|blocked/i)

 await page.goto(baseUrl+'/safe')
 await page.bringToFront()
 const capOK=await run('capture_tab')
 assert.ok(capOK.observed?.frame?.image?.length>100,'capture_tab must return JPEG base64 on safe tab')
 assert.equal(capOK.observed?.frame?.width>0,true,'capture_tab must return frame dimensions')

 await page.goto(baseUrl+'/login')
 await page.bringToFront()
 await delay(700)
 const capBlocked=await run('capture_tab','Failed')
 assert.match(capBlocked.error,/private|blocked/i)

 // Use a recorded silent test clip. Live MediaStream has no adjustable rate.
 await page.goto(baseUrl+'/')
 await page.bringToFront()
 const clip=await page.evaluate(async()=>{
  const canvas=document.createElement('canvas'),ctx=canvas.getContext('2d')
  const recorder=new MediaRecorder(canvas.captureStream(20),{mimeType:'video/webm'})
  const done=new Promise(resolve=>recorder.ondataavailable=e=>{
   const reader=new FileReader()
   reader.onload=()=>resolve(reader.result)
   reader.readAsDataURL(e.data)
  })
  recorder.start()
  for(let i=0;i<36;i++){
   ctx.fillStyle=i%2?'#246':'#432';ctx.fillRect(0,0,100,100)
   await new Promise(r=>setTimeout(r,50))
  }
  recorder.stop()
  return await done
 })
 // Intercept the service origin in an offline, disposable browser profile.
 // The exact command exercises navigation without contacting a real account.
 await ctx.route('https://www.netflix.com/**',route=>route.fulfill({contentType:'text/html',body:html}))
 await ctx.addInitScript(data=>{window.testClip=data},clip)
 await ctx.setOffline(true)
 // Replace the selected link after the search response but before dispatch.
 // Reuse its old eN for a decoy and require a fresh observation.
 await worker.evaluate(()=>{
  const send=chrome.tabs.sendMessage.bind(chrome.tabs)
  self.clickAttempts=[]
  chrome.tabs.sendMessage=async(tab,m,...args)=>{
   if(m.kind==='dom'&&m.action?.op==='click'&&m.action.target==='Breaking Bad'){
    self.clickAttempts.push([m.id,m.observationId])
    if(self.clickAttempts.length===1)await chrome.scripting.executeScript({
     target:{tabId:tab},world:'MAIN',func:()=>{
      const old=document.querySelector('#show-link'),card=old.cloneNode(true)
      card.onclick=ev=>{window.actualClicks=(window.actualClicks||0)+1;old.onclick(ev)}
      old.replaceWith(card)
      const decoy=document.createElement('button')
      decoy.textContent='Unrelated title'
      decoy.onclick=()=>{window.wrongClick=true}
      card.before(decoy)
     }
    })
   }
   return send(tab,m,...args)
  }
 })
 const media=await run('open netflix and select any profile and search for breakin bad and play in 2x')
 assert.ok(media.events.includes('Recovering'))
 const clicks=await worker.evaluate(()=>self.clickAttempts)
 assert.equal(clicks.length,2)
 assert.notEqual(clicks[0][1],clicks[1][1])
 assert.notEqual(clicks[0][0],clicks[1][0])
 assert.deepEqual(await page.evaluate(()=>[window.actualClicks,!!window.wrongClick]),[1,false])
 assert.equal(media.usage.length,0)
 assert.equal(media.observed.playback.playbackRate,2)
 assert.equal(media.observed.playback.advancing,true)
 assert.equal(await page.locator('h1').innerText(),'Breaking Bad')
 assert.equal(await page.locator('input').inputValue(),'breakin bad')
 // CSS reverses profile order. The first DOM node is on the right.
 // Only a delayed active-profile badge changes, with no route transition.
 await ctx.addInitScript(()=>{
  document.addEventListener('DOMContentLoaded',()=>{
   const gate=document.querySelector('#gate')
   if(!gate)return
   gate.style.cssText='display:flex;flex-direction:row-reverse'
   const render=window.renderBrowse
   window.chooseProfile=profile=>{
    const original=history.pushState
    history.pushState=()=>{}
    render(profile)
    history.pushState=original
   }
  })
 })
 for(const [phrase,selected] of [['first profile from the left','Guest'],['profile AMIYA','AMIYA']]){
  await page.goto('https://www.netflix.com/')
  const result=await run('Open Netflix, select the '+phrase+', search for Breaking Bad and play it at 2x.')
  assert.equal(await page.evaluate(()=>window.__activeProfile),selected)
  assert.equal(result.observed.playback.playbackRate,2)
  assert.equal(result.observed.playback.advancing,true)
  assert.equal(result.usage.length,0)
 }
 // Same search route, delayed details layer, autoplaying preview, misleading
 // controls outside the dialog, and no literal Play button for the episode.
 for(const label of ['Next Episode','Resume','Watch Now','Wrong title','Preview only']){
  await page.goto('https://www.netflix.com/')
  await page.evaluate(label=>{
   window.events=[]
   window.openShow=(ev,title)=>{
    ev.preventDefault()
    window.events.push('details')
    const decoy=document.createElement('button')
    decoy.textContent='Play'
    decoy.onclick=()=>window.events.push('wrong')
    document.querySelector('main').append(decoy)
    const dialog=document.createElement('div')
    dialog.setAttribute('role','dialog')
    dialog.setAttribute('aria-modal','true')
    dialog.style.cssText='position:fixed;inset:30px;background:black;z-index:10'
    dialog.innerHTML='<h2></h2><button>Play Trailer</button><video muted loop width="140"></video>'
    dialog.querySelector('h2').textContent=label==='Wrong title'?'Another series':title
    dialog.querySelector('button').onclick=()=>window.events.push('trailer')
    document.body.append(dialog)
    const trailer=dialog.querySelector('video')
    trailer.muted=true;trailer.src=window.testClip;trailer.play()
    setTimeout(()=>{
     const primary=document.createElement('button')
     primary.textContent=['Wrong title','Preview only'].includes(label)?'Next Episode':label
     primary.onclick=()=>{
      window.events.push(label)
      if(label==='Preview only'){
       const replacement=trailer.cloneNode()
       trailer.replaceWith(replacement)
       replacement.muted=true;replacement.play()
       return
      }
      dialog.remove()
      history.pushState({},'','/watch/1')
      setTimeout(()=>startVideo(true),120)
     }
     dialog.append(primary)
    },350)
   }
  },label)
  const blocked=['Wrong title','Preview only'].includes(label)
  const task=await run('select AMIYA profile and search for Breaking Bad and play in 2x',blocked?'Partially completed':'Completed')
  assert.deepEqual(await page.evaluate(()=>window.events),label==='Wrong title'?['details']:['details',label])
  assert.equal(task.usage.length,0)
  if(!blocked){
   assert.equal(task.observed.playback.playbackRate,2)
   assert.equal(task.observed.playback.advancing,true)
   assert.match(page.url(),/\/watch\/1$/)
  }
 }
 console.log('DYNAMIC PASS',ctx.browser()?.version())
}finally{
 await ctx.close()
 server.close()
}
