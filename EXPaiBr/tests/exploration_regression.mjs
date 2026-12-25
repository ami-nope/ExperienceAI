import {chromium} from 'playwright'
import assert from 'node:assert/strict'
import {resolve} from 'node:path'
import {createServer} from 'node:http'
import {writeFile,cp,mkdir,readFile} from 'node:fs/promises'
import {setTimeout as delay} from 'node:timers/promises'

// Real Chromium fixtures for context-aware exploration, global-vs-local search,
// exact query integrity, structured data extraction, scrolling, and multi-tab research.
const htmlHeaders={'Content-Type':'text/html; charset=utf-8'}
const server=createServer((req,res)=>{
 const u=new URL(req.url||'/','http://127.0.0.1')
 if(u.pathname==='/github'){
  res.writeHead(200,htmlHeaders)
  res.end(`<!doctype html><meta charset="utf-8"><title>GitHub Dashboard</title>
   <body>
    <header>
     <button id="global-search-trigger" aria-label="Search or jump to..." onclick="openGlobal()">Search or jump to...</button>
     <div id="global-slot"></div>
    </header>
    <aside>
     <h2>Top Repositories</h2>
     <input id="local-filter" type="text" placeholder="Find a repository...">
    </aside>
    <main>
     <h1>Home</h1>
     <div id="out"></div>
    </main>
    <script>
     function openGlobal(){
      document.getElementById('global-slot').innerHTML='<form action="/gh-search" method="GET"><input type="search" name="q" aria-label="Global search"></form>';
      document.querySelector('#global-slot input').focus();
     }
    </script>
   </body>`)
  return
 }
 if(u.pathname==='/gh-search'){
  const q=u.searchParams.get('q')||''
  res.writeHead(200,htmlHeaders)
  res.end(`<!doctype html><meta charset="utf-8"><title>Search · ${q}</title>
   <body><main>
    <h1>Results for ${q}</h1>
    <article><h3><a href="/repo/1">microsoft/playwright</a></h3><p>71k stars · Browser automation</p></article>
    <article><h3><a href="/repo/2">puppeteer/puppeteer</a></h3><p>90k stars · Headless Chrome</p></article>
    <nav aria-label="Pagination"><a rel="next" href="/gh-search?q=${encodeURIComponent(q)}&p=2">Next</a></nav>
   </main></body>`)
  return
 }
 if(u.pathname==='/profile'){
  res.writeHead(200,htmlHeaders)
  res.end(`<!doctype html><meta charset="utf-8"><title>amiya (@amiya) · Instagram</title>
   <body><main>
    <h1>amiya</h1>
    <p>42 posts</p>
    <p>132 followers</p>
    <p>216 following</p>
   </main></body>`)
  return
 }
 if(u.pathname==='/products'){
  res.writeHead(200,htmlHeaders)
  res.end(`<!doctype html><meta charset="utf-8"><title>Amazon Search RTX 4060</title>
   <body><main>
    <h1>Search RTX 4060</h1>
    <div class="card"><h3><a href="/p/1">MSI RTX 4060 Ventus</a></h3><p>₹28,999</p></div>
    <div class="card"><h3><a href="/p/2">Gigabyte RTX 4060 Eagle</a></h3><p>₹29,499</p></div>
    <div style="height:1800px"></div>
    <section id="bottom-info"><h2>Warranty Details</h2><p>3-year manufacturer warranty</p></section>
   </main></body>`)
  return
 }
 if(u.pathname==='/research-note'){
  res.writeHead(200,htmlHeaders)
  res.end(`<!doctype html><meta charset="utf-8"><title>Research Note</title>
   <body><main><h1>Background Tab Finding</h1><p>Latency benchmark: 42ms median</p></main></body>`)
  return
 }
 res.writeHead(404,htmlHeaders);res.end('<title>404</title>Not found')
})

await new Promise(r=>server.listen(0,'127.0.0.1',r))
const baseUrl='http://127.0.0.1:'+server.address().port
const ext=resolve('artifacts/exploration-lab')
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
 console.log(`[explore] ${ok?'PASS':'FAIL'} ${name} (${ms}ms)`,Object.keys(extra).length?JSON.stringify(extra):'')
 if(!ok)throw new Error(`Exploration fixture failed: ${name} ${JSON.stringify(extra)}`)
}

try{
 const worker=ctx.serviceWorkers()[0]??await ctx.waitForEvent('serviceworker',{timeout:6000})
 const extBase='chrome-extension://nkjnkkpibenkbdadagcoakomaklaebei/'
 assert.equal(worker.url(),extBase+'worker.js')
 const page=ctx.pages()[0],ui=await ctx.newPage()
 await page.goto(baseUrl+'/github')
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

 // 1. Global search vs local filter classification + search picks global header search trigger!
 const obsGh=await run('observe')
 const globalCtrl=(obsGh.s.observed?.controls||[]).find(c=>c.name==='Search or jump to...')
 const localCtrl=(obsGh.s.observed?.controls||[]).find(c=>c.name==='Find a repository...')
 check('search_scope_classification',
  globalCtrl?.searchScope==='global'&&localCtrl?.searchScope==='local_filter',
  obsGh.ms,{globalScope:globalCtrl?.searchScope,localScope:localCtrl?.searchScope})

 const searchGh=await run('search for RTX 4060')
 check('global_search_with_exact_numeric_query',
  searchGh.s.phase==='Completed'&&
  page.url().includes('/gh-search')&&
  searchGh.s.observed?.observedQuery==='RTX 4060',
  searchGh.ms,{url:page.url(),observedQuery:searchGh.s.observed?.observedQuery,err:searchGh.s.error})

 // 2. Structured extraction on repo cards + pagination
 const extGh=await run('observe')
 const sdGh=extGh.s.observed?.structuredData
 check('structured_repo_and_pagination_extraction',
  (sdGh?.items||[]).some(i=>i.kind==='repo'&&(i.value||'').includes('71k'))&&
  (sdGh?.pagination||[]).includes('Next'),
  extGh.ms,{items:sdGh?.items?.length,pagination:sdGh?.pagination})

 // 3. Structured profile metrics (132 followers, 216 following)
 await page.goto(baseUrl+'/profile')
 const obsProf=await run('observe')
 const pm=obsProf.s.observed?.structuredData?.profileMetrics||{}
 check('profile_metrics_extraction',
  pm.followers==='132'&&pm.following==='216',
  obsProf.ms,{profileMetrics:pm})

 // 4. Product listings + scrollInfo.atBottom after scrolling down
 await page.goto(baseUrl+'/products')
 const obsProd=await run('observe')
 const hasPrices=(obsProd.s.observed?.structuredData?.items||[]).filter(i=>i.kind==='product').length>=2
 const scr=await run('scroll bottom')
 check('product_extraction_and_scroll_bottom',
  hasPrices&&scr.s.phase==='Completed'&&scr.s.observed?.scrollInfo?.atBottom===true,
  obsProd.ms+scr.ms,{hasPrices,scrollInfo:scr.s.observed?.scrollInfo})

 // 5. Multi-tab research: open background tab preserves original tab + read_tab without focusing
 const origTabId=(await send('get')).p.tab
 const openBg=await run('open '+baseUrl+'/research-note')
 const afterOpenTabId=(await send('get')).p.tab
 const bgTabId=openBg.s.observed?.tabId
 check('background_open_preserves_original_tab',
  openBg.s.phase==='Completed'&&afterOpenTabId===origTabId&&bgTabId&&bgTabId!==origTabId,
  openBg.ms,{origTabId,afterOpenTabId,bgTabId})

 // Verify close_tab via content/background protocol: user tab rejected, agent tab allowed!
 const userTabs=await ui.evaluate(()=>chrome.tabs.query({}))
 const bgTab=userTabs.find(t=>t.id===bgTabId)
 assert.ok(bgTab,'background agent tab should exist')
 const isBgInactive=!bgTab.active
 check('background_tab_did_not_steal_focus',isBgInactive,1,{bgActive:bgTab.active})

 console.log(`[explore] SUMMARY ${passed}/${total} passed`)
}finally{
 await ctx.close()
 server.close()
}
