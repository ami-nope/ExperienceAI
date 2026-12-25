import {chromium} from 'playwright'
import assert from 'node:assert/strict'
import {resolve} from 'node:path'
import {createServer} from 'node:http'
import {writeFile,cp,mkdir,readFile} from 'node:fs/promises'
import {setTimeout as delay} from 'node:timers/promises'

// Real Chromium regression fixtures for non-blocking perception & target-scoped readiness:
// 1. Permanently visible unrelated spinner
// 2. Always-present role="progressbar"
// 3. Continuous background DOM mutations
// 4. Readable content during hydration
// 5. Delayed target control (and missing control distinct error)
// 6. Navigation followed by partial observation (permanent spinner on destination)
const htmlHeaders={'Content-Type':'text/html; charset=utf-8'}
const server=createServer((req,res)=>{
 const u=new URL(req.url||'/','http://127.0.0.1')
 if(u.pathname==='/spinner'){
  res.writeHead(200,htmlHeaders)
  res.end(`<!doctype html><meta charset="utf-8"><title>Spinner Fixture</title>
   <body>
    <aside><div class="spinner" style="width:24px;height:24px;display:block">Loading widget...</div></aside>
    <main>
     <h1>Popular Browser Repos</h1>
     <article><h2>Playwright</h2><p>Stars: 71k</p></article>
     <button id="act" onclick="this.textContent='Inspected'">Inspect Repos</button>
    </main>
   </body>`)
  return
 }
 if(u.pathname==='/progressbar'){
  res.writeHead(200,htmlHeaders)
  res.end(`<!doctype html><meta charset="utf-8"><title>Progressbar Fixture</title>
   <body>
    <div role="progressbar" aria-label="Background sync" style="width:120px;height:8px;display:block">Syncing</div>
    <main>
     <h1>Search Results</h1>
     <button id="open-first" onclick="document.getElementById('status').textContent='Opened Puppeteer'">Open Puppeteer</button>
     <div id="status" role="status">Ready</div>
    </main>
   </body>`)
  return
 }
 if(u.pathname==='/mutations'){
  res.writeHead(200,htmlHeaders)
  res.end(`<!doctype html><meta charset="utf-8"><title>Continuous Mutations</title>
   <body>
    <div id="ticker">0</div>
    <main>
     <h1>Live Feed</h1>
     <button id="go" onclick="this.textContent='Clicked Feed'">Trigger Feed</button>
    </main>
    <script>
     let n=0;
     setInterval(()=>{document.getElementById('ticker').textContent=String(++n)},80);
    </script>
   </body>`)
  return
 }
 if(u.pathname==='/hydration'){
  res.writeHead(200,htmlHeaders)
  res.end(`<!doctype html><meta charset="utf-8"><title>Hydrating Page</title>
   <body>
    <header><div class="loading" style="width:80px;height:20px;display:block">Hydrating nav...</div></header>
    <main>
     <h1>Rendered Heading</h1>
     <p>Useful partial content is already readable.</p>
     <section aria-busy="true" id="slow-region"><p>Still fetching stats...</p></section>
     <button id="ok-btn">Read Summary</button>
    </main>
   </body>`)
  return
 }
 if(u.pathname==='/delayed'){
  res.writeHead(200,htmlHeaders)
  res.end(`<!doctype html><meta charset="utf-8"><title>Delayed Control</title>
   <body>
    <main><h1>Waiting Area</h1><div id="slot"></div></main>
    <script>
     setTimeout(()=>{
      const b=document.createElement('button');
      b.textContent='Late Button';
      b.onclick=()=>{b.textContent='Late Clicked'};
      document.getElementById('slot').appendChild(b);
     },650);
    </script>
   </body>`)
  return
 }
 if(u.pathname==='/nav-dest'){
  res.writeHead(200,htmlHeaders)
  res.end(`<!doctype html><meta charset="utf-8"><title>Destination With Spinner</title>
   <body>
    <div role="progressbar" style="width:100px;height:6px;display:block">Streaming</div>
    <div class="spinner" style="width:20px;height:20px;display:block">Busy</div>
    <main>
     <h1>GitHub Automation Results</h1>
     <a href="/nav-dest">browser-use · 42k stars</a>
    </main>
   </body>`)
  return
 }
 res.writeHead(404,htmlHeaders);res.end('<title>404</title>Not found')
})

await new Promise(r=>server.listen(0,'127.0.0.1',r))
const baseUrl='http://127.0.0.1:'+server.address().port
const ext=resolve('artifacts/perception-lab')
await mkdir('artifacts',{recursive:true})
await cp('dist',ext,{recursive:true})
const manifest=JSON.parse(await readFile('dist/manifest.json','utf8'))
manifest.host_permissions=['<all_urls>']
await writeFile(ext+'/manifest.json',JSON.stringify(manifest))

const ctx=await chromium.launchPersistentContext('',{headless:true,channel:'chromium',args:['--disable-extensions-except='+ext,'--load-extension='+ext]})
let passed=0,total=0
const check=(name,ok,ms,extra={})=>{
 total++
 if(ok)passed++
 console.log(`[perception] ${ok?'PASS':'FAIL'} ${name} (${ms}ms)`,Object.keys(extra).length?JSON.stringify(extra):'')
 if(!ok)throw new Error(`Fixture failed: ${name} ${JSON.stringify(extra)}`)
}

try{
 const worker=ctx.serviceWorkers()[0]??await ctx.waitForEvent('serviceworker',{timeout:6000})
 const extBase='chrome-extension://nkjnkkpibenkbdadagcoakomaklaebei/'
 assert.equal(worker.url(),extBase+'worker.js')
 const page=ctx.pages()[0],ui=await ctx.newPage()
 await page.goto(baseUrl+'/spinner')
 await ui.goto(extBase+'panel.html')
 await page.bringToFront()
 const send=(kind,fields={})=>ui.evaluate(m=>chrome.runtime.sendMessage(m),{kind,...fields})
 await send('arm',{mode:'Browser Autopilot'})
 await ui.bringToFront()

 async function until(cond,ms=10000){
  let s
  for(const end=Date.now()+ms;Date.now()<end;){s=await send('get');if(cond(s))return s;await delay(25)}
  return s
 }
 async function run(text){
  const t0=Date.now()
  const before=(await send('get')).started
  await send('run',{text})
  const s=await until(s=>s.started!==before&&!s.running,12000)
  return {s,ms:Date.now()-t0}
 }

 // 1. Permanently visible unrelated spinner: observe/controls/read succeed quickly with metadata.
 const r1=await run('observe')
 check('permanent_spinner_non_blocking_observe',
  r1.s.phase==='Completed'&&r1.ms<2000&&
  (r1.s.observed?.text||'').includes('Playwright')&&
  (r1.s.observed?.loadingIndicators||[]).includes('spinner')&&
  r1.s.observed?.readinessState==='region_loading',
  r1.ms,{phase:r1.s.phase,indicators:r1.s.observed?.loadingIndicators,readiness:r1.s.observed?.readinessState})

 const r1b=await run('controls')
 check('permanent_spinner_non_blocking_controls',
  r1b.s.phase==='Completed'&&r1b.ms<2000&&
  (r1b.s.observed?.controls||[]).some(c=>c.name==='Inspect Repos'),
  r1b.ms,{phase:r1b.s.phase})

 // 2. Always-present role="progressbar": observe & click target succeed quickly.
 await page.goto(baseUrl+'/progressbar')
 const r2o=await run('observe')
 check('permanent_progressbar_observe',
  r2o.s.phase==='Completed'&&r2o.ms<2000&&
  (r2o.s.observed?.loadingIndicators||[]).includes('progressbar'),
  r2o.ms,{phase:r2o.s.phase,indicators:r2o.s.observed?.loadingIndicators})

 const r2c=await run('click Open Puppeteer')
 const statusTxt=await page.locator('#status').innerText()
 check('permanent_progressbar_target_click',
  r2c.s.phase==='Completed'&&r2c.ms<2500&&statusTxt.includes('Opened Puppeteer'),
  r2c.ms,{phase:r2c.s.phase,statusTxt,err:r2c.s.error})

 // 3. Continuous background DOM mutations (80ms ticker): observe & click succeed promptly.
 await page.goto(baseUrl+'/mutations')
 const r3o=await run('observe')
 const r3c=await run('click Trigger Feed')
 check('continuous_mutations_non_blocking',
  r3o.s.phase==='Completed'&&r3c.s.phase==='Completed'&&r3o.ms<2000&&r3c.ms<2500,
  r3o.ms+r3c.ms,{obsMs:r3o.ms,clickMs:r3c.ms,err:r3c.s.error})

 // 4. Readable content during hydration (partial rendered page + loading widget + aria-busy region).
 await page.goto(baseUrl+'/hydration')
 const r4=await run('observe')
 check('hydration_partial_observation',
  r4.s.phase==='Completed'&&r4.ms<2000&&
  (r4.s.observed?.text||'').includes('Useful partial content is already readable')&&
  (r4.s.observed?.loadingIndicators||[]).length>=1&&
  (r4.s.observed?.controls||[]).some(c=>c.name==='Read Summary'),
  r4.ms,{indicators:r4.s.observed?.loadingIndicators})

 // 5. Delayed target control (650ms) succeeds; truly missing control reports dom_element_not_found (not "No verified page change").
 await page.goto(baseUrl+'/delayed')
 const r5a=await run('click Late Button')
 check('delayed_target_control_click',
  r5a.s.phase==='Completed'&&r5a.ms<4500,
  r5a.ms,{phase:r5a.s.phase,err:r5a.s.error})

 const r5b=await run('click Nonexistent Button')
 check('missing_target_distinct_error',
  r5b.s.phase==='Failed'&&r5b.s.lastErrorCode==='dom_element_not_found'&&
  !/No verified page change/i.test(r5b.s.error||''),
  r5b.ms,{code:r5b.s.lastErrorCode,err:r5b.s.error})

 // 6. Navigation to a page with permanent spinner + progressbar reconciles destination & returns evidence.
 const r6=await run('navigate to '+baseUrl+'/nav-dest')
 check('navigation_with_permanent_loading_reconciles',
  r6.s.phase==='Completed'&&r6.ms<5000&&
  (r6.s.observed?.title||'').includes('Destination With Spinner')&&
  !!r6.s.observed?.tabId&&
  r6.s.observed?.world?.url?.includes('/nav-dest'),
  r6.ms,{phase:r6.s.phase,tabId:r6.s.observed?.tabId,docId:r6.s.observed?.documentId})

 console.log(`[perception] SUMMARY ${passed}/${total} passed`)
}finally{
 await ctx.close()
 server.close()
}
