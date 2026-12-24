import {chromium} from 'playwright'
import assert from 'node:assert/strict'
import {resolve} from 'node:path'
import {createServer} from 'node:http'
import {writeFile,cp,mkdir} from 'node:fs/promises'
import {setTimeout as delay} from 'node:timers/promises'

// Real multi-document fixture with BFCache-eligible caching headers and server-side submission counter.
// Every transition performs a full HTTP navigation (NO SPA innerHTML swap).
let searchSubmissions=0
const cacheHeaders={'Content-Type':'text/html; charset=utf-8','Cache-Control':'public, max-age=60'}

const server=createServer((req,res)=>{
 const u=new URL(req.url||'/','http://127.0.0.1')
 if(u.pathname==='/'){
  res.writeHead(200,cacheHeaders)
  res.end(`<!doctype html><meta charset="utf-8"><title>Wikipedia Fixture</title>
   <main>
    <h1>Welcome to Wikipedia</h1>
    <form method="GET" action="/search">
     <input aria-label="Search Wikipedia" name="search" type="search">
     <button type="submit">Search</button>
    </form>
    <a href="/redirect-ai">AI Redirect</a>
    <a href="/slow-search">Slow Search</a>
   </main>`)
  return
 }
 if(u.pathname==='/search'){
  searchSubmissions++
  const q=u.searchParams.get('search')||''
  if(q.toLowerCase()==='direct'){
   res.writeHead(302,{Location:'/wiki/Artificial_intelligence'})
   res.end()
   return
  }
  res.writeHead(200,cacheHeaders)
  res.end(`<!doctype html><meta charset="utf-8"><title>${q} - Search results - Wikipedia</title>
   <main>
    <h1>Search results for ${q}</h1>
    <ul role="list">
     <li><a href="/wiki/Artificial_intelligence">Artificial intelligence</a></li>
     <li><a href="/wiki/Machine_learning">Machine learning</a></li>
    </ul>
   </main>`)
  return
 }
 if(u.pathname==='/redirect-ai'){
  res.writeHead(302,{Location:'/wiki/Artificial_intelligence'})
  res.end()
  return
 }
 if(u.pathname==='/slow-search'){
  setTimeout(()=>{
   if(res.writableEnded||res.destroyed)return
   res.writeHead(200,cacheHeaders)
   res.end(`<!doctype html><meta charset="utf-8"><title>Slow Result</title><main><h1>Slow page loaded</h1></main>`)
  },1600)
  return
 }
 if(u.pathname==='/wiki/Artificial_intelligence'){
  res.writeHead(200,cacheHeaders)
  res.end(`<!doctype html><meta charset="utf-8"><title>Artificial intelligence - Wikipedia</title>
   <main>
    <h1>Artificial intelligence</h1>
    <article>
     <h2>Overview</h2>
     <p>Artificial intelligence is intelligence exhibited by machines.</p>
     <h2>History</h2>
     <p>Artificial intelligence was founded as an academic discipline in 1956.</p>
     <h2>Glossary</h2>
     <p>Agent: An autonomous computational entity.</p>
    </article>
   </main>`)
  return
 }
 if(u.pathname==='/wiki/Machine_learning'){
  res.writeHead(200,cacheHeaders)
  res.end(`<!doctype html><meta charset="utf-8"><title>Machine learning - Wikipedia</title><main><h1>Machine learning</h1><p>Subset of AI.</p></main>`)
  return
 }
 res.writeHead(404,cacheHeaders)
 res.end('<title>Not found</title><main>Not found</main>')
})

await new Promise(r=>server.listen(0,'127.0.0.1',r))
const baseUrl='http://127.0.0.1:'+server.address().port
const ext=resolve('artifacts/multidoc-lab')
await mkdir('artifacts',{recursive:true})
await cp('dist',ext,{recursive:true})
const manifest=JSON.parse(await (await import('node:fs/promises')).readFile('dist/manifest.json','utf8'))
manifest.host_permissions=['http://127.0.0.1/*','http://*/*','https://*/*']
await writeFile(ext+'/manifest.json',JSON.stringify(manifest))

const ctx=await chromium.launchPersistentContext('',{headless:true,channel:'chromium',args:['--disable-extensions-except='+ext,'--load-extension='+ext]})
try{
 const worker=ctx.serviceWorkers()[0]??await ctx.waitForEvent('serviceworker',{timeout:6000})
 const extBase='chrome-extension://nkjnkkpibenkbdadagcoakomaklaebei/'
 assert.equal(worker.url(),extBase+'worker.js')
 const page=ctx.pages()[0],ui=await ctx.newPage()
 ui.on('pageerror',e=>console.error(e))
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
  console.log('[multidoc]',text,'->',s.phase,s.elapsed+'ms',s.error||'',s.lastErrorCode||'')
  assert.equal(s.phase,expected,s.error)
  return s
 }

 const armed=await send('arm',{mode:'Browser Autopilot'})
 assert.ok(armed.p?.armed)
 await ui.bringToFront()

 // 1. Full-page form submission search -> BFCache channel closure MUST recover cleanly with EXACTLY 1 submission!
 searchSubmissions=0
 const sr=await run('search for artificial intelligence')
 assert.equal(searchSubmissions,1,'Search form must be submitted exactly once (no duplicate after channel close)')
 assert.match(sr.observed?.title||'',/Search results/i)
 assert.match(page.url(),/\/search\?search=artificial/)

 // 2. Click search result link -> second full-page navigation -> verify Article page!
 const art=await run('click Artificial intelligence')
 assert.match(art.observed?.title||'',/Artificial intelligence - Wikipedia/)
 assert.match(page.url(),/\/wiki\/Artificial_intelligence$/)

 // 3. Follow-up DOM action on the NEW document -> find History section!
 const hist=await run('find the history section')
 assert.match(hist.result,/1956/)

 // 4. BFCache restoration: navigate back to Search results, verify read, then forward back to Article!
 await run('back')
 assert.match(page.url(),/\/search\?/)
 assert.equal(searchSubmissions,1,'BFCache/history back must not re-submit search')
 const backTitle=await run('read page title')
 assert.match(backTitle.result,/Search results/i)

 await run('forward')
 assert.match(page.url(),/\/wiki\/Artificial_intelligence$/)
 const fwdHist=await run('find the history section')
 assert.match(fwdHist.result,/1956/)

 // 5. HTTP 302 redirect link (/redirect-ai -> /wiki/Artificial_intelligence)!
 await run('navigate to '+baseUrl+'/')
 const redir=await run('click AI Redirect')
 assert.match(page.url(),/\/wiki\/Artificial_intelligence$/)
 assert.match(redir.observed?.title||'',/Artificial intelligence - Wikipedia/)

 // 6. Direct search 302 redirect (/search?search=direct -> /wiki/Artificial_intelligence)!
 await run('navigate to '+baseUrl+'/')
 searchSubmissions=0
 const directSearch=await run('search for direct')
 assert.equal(searchSubmissions,1,'Direct redirect search must submit exactly once')
 assert.match(page.url(),/\/wiki\/Artificial_intelligence$/)
 assert.match(directSearch.observed?.title||'',/Artificial intelligence - Wikipedia/)

 // 7. Cancellation during slow full-page navigation and clean recovery!
 await run('navigate to '+baseUrl+'/')
 const beforeCancel=(await send('get')).started
 await send('run',{text:'click Slow Search'})
 await delay(220)
 await send('cancel')
 const cancelled=await until(s=>s.started!==beforeCancel&&!s.running,8000)
 console.log('[multidoc] cancel slow nav ->',cancelled.phase)
 assert.equal(cancelled.phase,'Cancelled')
 // Extension must remain usable right after cancelling a slow navigation.
 await run('navigate to '+baseUrl+'/')
 const recovered=await run('read page title')
 assert.match(recovered.result,/Wikipedia Fixture/)

 console.log('MULTIDOC PASS',ctx.browser()?.version())
}finally{
 await ctx.close()
 server.close()
}
