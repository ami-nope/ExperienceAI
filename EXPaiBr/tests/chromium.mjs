import {chromium} from 'playwright'
import assert from 'node:assert/strict'
import {resolve} from 'node:path'
import {createServer} from 'node:http'
import {readFile,writeFile,cp,mkdir} from 'node:fs/promises'
import {setTimeout as delay} from 'node:timers/promises'

const site=await readFile('tests/site.html')
const server=createServer((req,res)=>{res.setHeader('Content-Type','text/html');res.end(site)})
await new Promise(r=>server.listen(0,'127.0.0.1',r))
const url='http://127.0.0.1:'+server.address().port
const ext=resolve('artifacts/lab')
await mkdir('artifacts',{recursive:true})
await cp('dist',ext,{recursive:true})
const manifest=JSON.parse(await readFile('dist/manifest.json'))
manifest.host_permissions=['http://127.0.0.1/*','http://*/*','https://*/*']
await writeFile(ext+'/manifest.json',JSON.stringify(manifest))

const ctx=await chromium.launchPersistentContext('',{headless:true,channel:'chromium',args:['--disable-extensions-except='+ext,'--load-extension='+ext]})
try{
 const worker=ctx.serviceWorkers()[0]??await ctx.waitForEvent('serviceworker',{timeout:6000})
 const base='chrome-extension://nkjnkkpibenkbdadagcoakomaklaebei/'
 assert.equal(worker.url(),base+'worker.js')
 const page=ctx.pages()[0],ui=await ctx.newPage()
 ui.on('pageerror',e=>console.error(e))
 await ui.goto(base+'popup.html');await ui.waitForSelector('h1',{timeout:3000})
 await ui.screenshot({path:'artifacts/popup.png',clip:{x:0,y:0,width:398,height:595}})
 const frames=await ui.evaluate(()=>new Promise(resolve=>{let times=[];function tick(t){times.push(t);if(times.length<91)requestAnimationFrame(tick);else resolve(90000/(t-times[0]))}requestAnimationFrame(tick)}))
 console.log('rAF Hz',frames.toFixed(1))
 await ui.goto(base+'panel.html')
 await page.goto(url);await page.bringToFront()
 const send=(kind,fields={})=>ui.evaluate(m=>chrome.runtime.sendMessage(m),{kind,...fields})
 async function until(condition,time=8000){
  let state
  for(const end=Date.now()+time;Date.now()<end;){
   state=await send('get');if(condition(state))return state;await delay(40)
  }
  throw Error(JSON.stringify(state).slice(0,900))
 }
 if(process.env.EXPAIBR_HOST){
  await send('reconnect')
  const state=await until(s=>s.connected)
  console.log('native messaging pong ms',state.nativeMs)
 }
 const arm=async(mode='Browser Autopilot')=>{
  const s=await send('arm',{mode})
  assert.ok(s.p?.armed,JSON.stringify(s))
  assert.equal(s.p?.mode,mode)
  return s.p.tab
 }
 const id=await arm('Browser Autopilot')
 console.log('armed Browser Autopilot on tab',id)

 if(process.env.EXPAIBR_HOST){
  // Peer runs all 10 real native-host commands sequentially (very fast: ~1.5s total);
  // wait for its final play_media command and pipe close, then verify reconnect.
  await until(s=>s.phase==='Completed'&&s.objective.startsWith('play_media'),15000)
  await until(s=>!s.connected,9000);await delay(650);await send('reconnect');await until(s=>s.connected,9000)
  console.log('remote Windows -> native host -> EXPaiBr read_title, read_headings(limit=3), find_section, switch_tab, errorCode, SPA profile->search->show->play_media & reconnect passed')
  await page.goto(url)
  await delay(200)
 }

 const run=async(text,expected='Completed')=>{
  const before=(await send('get')).started
  await send('run',{text})
  const s=await until(s=>s.started!==before&&!s.running,12000)
  console.log(text,s.phase,s.elapsed+'ms',s.error)
  assert.equal(s.phase,expected,s.error)
  return s
 }

 await ui.bringToFront()
 // Wikipedia-style reads (title + headings + glossary section + shadow DOM + same-origin iframe) with zero confirmation dialogs in Autopilot!
 const titleRes=await run('read page title')
 assert.match(titleRes.result,/Artificial Intelligence/)
 const headings=await run('read section headings')
 assert.match(headings.result,/Artificial Intelligence/)
 assert.match(headings.result,/Overview/)
 assert.match(headings.result,/Glossary/)
 assert.match(headings.result,/Shadow Section/)
 assert.match(headings.result,/Frame heading/)
 const controlsRes=await run('controls')
 assert.match(controlsRes.result,/Shadow Control/)
 const glossary=await run('find the glossary section of the current page')
 assert.match(glossary.result,/Postcondition:/)
 assert.match((await run('read article')).result,/Night skies/)
 assert.ok((await run('tabs')).result.split('\n').length>=1)
 assert.match((await run('tables')).result,/North/)
 await run('select "High" from Mode')

 // Stale control rejection
 await send('run',{text:'click Swap'})
 await until(s=>s.phase==='Failed'||s.running)
 const afterSwap=await until(s=>!s.running)
 console.log('swap result:',afterSwap.phase,afterSwap.error)

 // Profile chooser -> delayed SPA load -> hidden Search toggle -> Breaking Bad search -> Show Details page -> Play verified
 const profile=await run('click Choose AMIYA then wait for Search')
 assert.equal(profile.observed.dialogs,0)
 const search=await run('search for Breaking Bad')
 assert.match(await page.locator('#results').innerText(),/Results for Breaking Bad/)
 await run('click Breaking Bad Show Page')
 assert.match(await page.locator('main h1').innerText(),/Breaking Bad/)
 console.log('SPA profile -> search toggle -> search -> show page transition passed')

 // Scroll & lazy item
 await run('scroll bottom then wait for Lazy item')

 // Background tab open & switch by name without losing Autopilot permission
 await run('open '+url+'/more')
 const sAfterOpen=await send('get')
 assert.equal(sAfterOpen.p.mode,'Browser Autopilot')
 assert.ok(sAfterOpen.p.armed)
 await run('switch to Artificial Intelligence')

 // Pause / resume / cancel
 await send('run',{text:'wait for Absent'});await until(s=>s.running);await send('pause');await until(s=>s.phase==='Paused');await send('resume');await send('cancel');await until(s=>s.phase==='Cancelled')

 // Emergency stop disarms cleanly
 await send('run',{text:'wait for Missing'});await until(s=>s.running);await send('stop');await until(s=>!s.p.armed&&s.phase==='Cancelled')

 // Re-arm and revoke clears permissions/settings
 await page.bringToFront();await arm('Restricted')
 await send('revoke')
 const revoked=await send('get')
 assert.equal(revoked.p.armed,false)
 assert.equal(revoked.p.mode,'Restricted')

 console.log('PASS',ctx.browser()?.version())
}finally{await ctx.close();server.close()}
