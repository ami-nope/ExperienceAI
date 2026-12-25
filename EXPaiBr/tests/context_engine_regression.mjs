import {chromium} from 'playwright'
import assert from 'node:assert/strict'
import {resolve} from 'node:path'
import {createServer} from 'node:http'
import {writeFile,cp,mkdir,readFile} from 'node:fs/promises'
import {setTimeout as delay} from 'node:timers/promises'

// Real Chromium fixtures for the task-aware browser context engine:
// - Navigation-heavy Amazon-style search results page (header/nav/footer/cart/keyboard shortcuts)
// - Tracking URL cleaning & link preservation on product cards
// - Grouped structured records with document-scoped IDs, attrs, and actionIds
// - Desktop GPU vs gaming laptop / bracket distractors
// - Product detail pages (one with full cooling spec, one omitting cooling)
// - Chunked read() offset/limit pagination
// - Visible alert/validation error preservation & prompt-injection text handling
const htmlHeaders={'Content-Type':'text/html; charset=utf-8'}
const server=createServer((req,res)=>{
 const u=new URL(req.url||'/','http://127.0.0.1')
 if(u.pathname==='/s'){
  res.writeHead(200,htmlHeaders)
  res.end(`<!doctype html><meta charset="utf-8"><title>Amazon.in : RTX 4060</title>
   <body>
    <header>
     <nav aria-label="Primary">
      <a href="/skip">Skip to main content</a>
      <a href="/shortcuts">Keyboard shortcuts</a>
      <button aria-label="Shift + Alt + C">Shift + Alt + C</button>
      <a href="/cart">Cart 3</a>
      <a href="/account">Account &amp; Lists</a>
      <ul><li>Fresh</li><li>Best Sellers</li><li>Today's Deals</li><li>Customer Service</li></ul>
      <input type="search" role="searchbox" aria-label="Search Amazon.in" value="RTX 4060 graphics card">
     </nav>
    </header>
    <div id="search">
     <div class="s-main-slot">
      <div data-component-type="s-search-result" data-asin="B0RTX4060A">
       <h2><a href="/dp/B0RTX4060A/ref=sr_1_1?qid=999&sr=8-1&utm_source=ads">ASUS Dual GeForce RTX 4060 OC Graphics Card</a></h2>
       <span>₹28,999</span><span>8GB GDDR6 PCIe 4.0</span>
      </div>
      <div data-component-type="s-search-result" data-asin="B0RTX4060B">
       <h2><a href="/dp/B0RTX4060B?ref=sr_1_2&pf_rd_p=abc&dib=123">MSI GeForce RTX 4060 Ventus 2X Graphics Card</a></h2>
       <span>₹27,499</span><span>8GB GDDR6 Dual Fan</span>
      </div>
      <div data-component-type="s-search-result" data-asin="B0RTX4060C">
       <h2><a href="/dp/B0RTX4060C?qid=555&sr=8-3">Gigabyte GeForce RTX 4060 Gaming OC Graphics Card</a></h2>
       <span>₹30,299</span><span>8GB GDDR6</span>
      </div>
      <div data-component-type="s-search-result" data-asin="B0LAPTOP01">
       <h2><a href="/dp/B0LAPTOP01?qid=111">ASUS TUF Gaming Laptop RTX 4060 i7-13650HX</a></h2>
       <span>₹1,09,990</span><span>16GB DDR5</span>
      </div>
     </div>
    </div>
    <footer><ul><li>Privacy Policy</li><li>Conditions of Use</li><li>Back to top</li></ul></footer>
   </body>`)
  return
 }
 if(u.pathname==='/dp/B0RTX4060A'){
  res.writeHead(200,htmlHeaders)
  res.end(`<!doctype html><meta charset="utf-8"><title>ASUS Dual RTX 4060 OC</title>
   <body>
    <header><nav><a href="/cart">Cart 3</a><a href="/shortcuts">Shift + Alt</a></nav></header>
    <div id="dp">
     <div id="centerCol">
      <h1 id="productTitle">ASUS Dual GeForce RTX 4060 OC Edition 8GB</h1>
      <p>Price: ₹28,999</p>
      <p>Memory: 8GB GDDR6, Interface: PCIe 4.0, Output: HDMI 2.1a, DisplayPort 1.4a</p>
      <p>Cooling: Dual Axial-Tech Fan cooler design with 0dB technology</p>
     </div>
     <div id="productDetails_techSpec_section_1">
      <table><tr><th>Power</th><td>115W</td></tr><tr><th>Bus</th><td>128-bit</td></tr></table>
     </div>
    </div>
   </body>`)
  return
 }
 if(u.pathname==='/dp/B0RTX4060C'){
  res.writeHead(200,htmlHeaders)
  res.end(`<!doctype html><meta charset="utf-8"><title>Gigabyte RTX 4060</title>
   <body>
    <div id="dp">
     <div id="centerCol">
      <h1 id="productTitle">Gigabyte GeForce RTX 4060 Gaming OC 8G</h1>
      <p>Price: ₹30,299</p>
      <p>Specs: 8GB GDDR6, PCIe 4.0</p>
     </div>
    </div>
   </body>`)
  return
 }
 if(u.pathname==='/form-alert'){
  res.writeHead(200,htmlHeaders)
  res.end(`<!doctype html><meta charset="utf-8"><title>Contact Form</title>
   <body>
    <header><nav><a href="/skip">Skip to main content</a></nav></header>
    <main>
     <div role="alert">Validation error: Email field is required</div>
     <form aria-label="Contact Support">
      <label>Email <input type="text" name="email" placeholder="Email"></label>
      <button type="button">Send message</button>
     </form>
     <p>${'Documentation paragraph detail '.repeat(120)}</p>
    </main>
   </body>`)
  return
 }
 if(u.pathname==='/netflix-search'){
  res.writeHead(200,htmlHeaders)
  res.end(`<!doctype html><meta charset="utf-8"><title>Search - Netflix</title>
   <body>
    <header>
     <nav aria-label="Primary">
      <button data-uia="account-menu-button" aria-label="AMIYA Profile">Profiles</button>
     </nav>
    </header>
    <main>
     <div class="title-card" data-uia="title-card-0">
      <a role="link" tabindex="0" class="slider-refocus">
       <img src="data:image/gif;base64,R0lGODlhAQABAIAAAAAAAP///yH5BAEAAAAALAAAAAABAAEAAAIBRAA7" alt="Breaking Bad">
       <div class="fallback-text">Breaking Bad</div>
      </a>
     </div>
     <video id="player" width="320" height="180" muted src="about:blank"></video>
    </main>
   </body>`)
  return
 }
 res.writeHead(404,htmlHeaders);res.end('<title>404</title>Not found')
})

await new Promise(r=>server.listen(0,'127.0.0.1',r))
const baseUrl='http://127.0.0.1:'+server.address().port
const ext=resolve('artifacts/context-engine-lab')
await mkdir('artifacts',{recursive:true})
await cp('dist',ext,{recursive:true})
const manifest=JSON.parse(await readFile('dist/manifest.json','utf8'))
manifest.host_permissions=['<all_urls>']
await writeFile(ext+'/manifest.json',JSON.stringify(manifest))

const ctx=await chromium.launchPersistentContext('',{
 headless:true,
 channel:'chromium',
 args:['--disable-extensions-except='+ext,'--load-extension='+ext]
})
try{
 const page=await ctx.newPage()
 await page.goto(baseUrl+'/s?k=RTX+4060',{waitUntil:'load'})
 const worker=ctx.serviceWorkers()[0]||await ctx.waitForEvent('serviceworker',{timeout:10000})
 const sendDom=async(action)=>{
  const [tab]=await worker.evaluate(async(url)=>{
   const tabs=await chrome.tabs.query({})
   return tabs.filter(t=>t.url&&t.url.startsWith(url))
  },baseUrl)
  assert.ok(tab?.id,'expected fixture tab')
  await worker.evaluate(async({tabId})=>{
   await chrome.scripting.executeScript({target:{tabId},files:['content.js']})
  },{tabId:tab.id})
  return await worker.evaluate(async({tabId,origin,action})=>{
   return await chrome.tabs.sendMessage(tabId,{kind:'dom',run:'ctx-test',origin,overlay:false,action})
  },{tabId:tab.id,origin:baseUrl,action})
 }

 // 1. Search page: structured extraction skips navbar <li>, cleans tracking URLs, preserves links & attrs
 const extRes=await sendDom({op:'extract_structured'})
 assert.ok(!extRes.error,'extract_structured failed: '+extRes.error)
 const sd=extRes.data.structuredData
 assert.ok(sd && sd.items.length>=4,'expected >=4 product items, got '+(sd?.items?.length??0))
 const titles=sd.items.map(i=>i.title)
 assert.ok(!titles.some(t=>/Fresh|Best Sellers|Privacy Policy|Conditions of Use/i.test(t)),'navbar/footer <li> leaked into structured items: '+JSON.stringify(titles))
 const asus=sd.items.find(i=>i.title.includes('ASUS Dual'))
 assert.ok(asus,'expected ASUS Dual card')
 assert.equal(asus.id,'p1','expected stable document-scoped ID p1')
 assert.equal(asus.value,'₹28,999','expected INR price extracted')
 assert.equal(asus.attrs?.memory,'8GB GDDR6','expected VRAM attr extracted')
 assert.ok(asus.url && !asus.url.includes('utm_source') && !asus.url.includes('qid=') && !asus.url.includes('/ref='),'expected cleaned URL, got '+asus.url)
 assert.ok(asus.actionId,'expected actionId linked to control')
 assert.ok(extRes.data.rawElementCount>=extRes.data.structuredData.items.length,'expected rawElementCount populated')

 // Controls preserve cleaned links + region tags + global search scope
 const ctrlLinks=extRes.data.controls.filter(c=>c.link&&c.link.includes('/dp/'))
 assert.ok(ctrlLinks.length>=3,'expected cleaned product links preserved on controls, got '+ctrlLinks.length)
 const gSearch=extRes.data.controls.find(c=>c.kind==='search_input')
 assert.ok(gSearch && gSearch.searchScope==='global','expected global search_input preserved')
 assert.ok(!extRes.data.controls.some(c=>c.region==='chrome'&&/Skip to main content|Keyboard shortcuts/i.test(c.name)),'noise shortcut controls should be filtered')

 // 2. Detail page with full cooling spec
 await page.goto(baseUrl+'/dp/B0RTX4060A',{waitUntil:'load'})
 await delay(100)
 const detRes=await sendDom({op:'extract_structured'})
 assert.ok(!detRes.error,'detail extract failed: '+detRes.error)
 const detItem=detRes.data.structuredData.items[0]
 assert.ok(detItem,'expected detail product record')
 assert.equal(detItem.attrs?.price,'₹28,999')
 assert.ok(/Dual Axial-Tech Fan/i.test(detItem.attrs?.cooling||''),'expected cooling extracted from detail page, got '+JSON.stringify(detItem.attrs))

 // 3. Detail page omitting cooling (must NOT fabricate cooling!)
 await page.goto(baseUrl+'/dp/B0RTX4060C',{waitUntil:'load'})
 await delay(100)
 const missRes=await sendDom({op:'extract_structured'})
 const missItem=missRes.data.structuredData.items[0]
 assert.ok(missItem,'expected detail record for C')
 assert.equal(missItem.attrs?.cooling,undefined,'must NOT fabricate cooling when absent on page')

 // 4. Alert/validation error + form discovery + chunked read(offset, limit)
 await page.goto(baseUrl+'/form-alert',{waitUntil:'load'})
 await delay(100)
 const readRes1=await sendDom({op:'read',offset:0,limit:200})
 assert.ok(!readRes1.error,'chunked read 1 failed: '+readRes1.error)
 assert.ok(readRes1.data.text.includes('Validation error: Email field is required'),'expected alert preserved in cleaned read text')
 assert.equal(readRes1.data.contentTruncated,true,'expected long doc truncated')
 assert.equal(readRes1.data.contentOffset,0)
 const readRes2=await sendDom({op:'read',offset:200,limit:200})
 assert.ok(!readRes2.error,'chunked read 2 failed: '+readRes2.error)
 assert.equal(readRes2.data.contentOffset,200)
 assert.ok(readRes2.data.text.length>0,'expected second chunk content')

 // 5. Netflix-style SPA card discovery, compact eN refs, corner profile demotion, and 2x playback speed
 await page.goto(baseUrl+'/netflix-search',{waitUntil:'load'})
 await delay(100)
 const nfObs=await sendDom({op:'observe'})
 assert.ok(!nfObs.error,'netflix observe failed: '+nfObs.error)
 const ctrls=nfObs.data.controls
 assert.ok(ctrls.length>=2,'expected >=2 controls on netflix fixture')
 assert.ok(ctrls.every(c=>/^e\d+$/.test(c.id)),'expected compact eN refs instead of UUIDs, got '+JSON.stringify(ctrls.map(c=>c.id)))
 const bbIdx=ctrls.findIndex(c=>c.name==='Breaking Bad')
 const profIdx=ctrls.findIndex(c=>/profile/i.test(c.name))
 assert.ok(bbIdx>=0,'expected Breaking Bad SPA card discovered via fallback-text/img alt')
 assert.ok(profIdx<0||bbIdx<profIdx,'Breaking Bad card must rank ahead of corner Profile button! got bb='+bbIdx+' prof='+profIdx)

 const rateRes=await sendDom({op:'set_playback_rate',rate:2})
 assert.ok(!rateRes.error,'set_playback_rate failed: '+rateRes.error)
 assert.equal(rateRes.data.playback?.playbackRate,2,'expected playback.playbackRate===2')

 console.log('context_engine_regression: PASS (search cleaning, URL normalization, detail extraction, no-fabrication, alerts, chunked read, compact eN refs, Netflix SPA card ranking, 2x playback speed)')
}finally{
 await ctx.close()
 server.close()
}
