import {clean,danger,sensitive,site,step,BrowserActionError,type Evidence,type Control,type Heading,type PlaybackState} from '../browser/schema.ts'
import {glow} from '../animations/overlay'
const world=globalThis as typeof globalThis & {expInstalled?:boolean}
const privateZone='[hidden],[inert],[aria-hidden=true],textarea,[contenteditable],input:not([type=search]):not([type=text]):not([type=button]):not([type=submit]),[autocomplete^=cc-],[autocomplete*=password],form:has(input[type=password],input[autocomplete^=cc-])'
const selector='a[href],button,input,select,summary,video,audio,[role=button],[role=tab],[role=link],[role=searchbox],[aria-expanded]'
const maxRoots=32
const maxRootDepth=4
const maxScanNodesPerRoot=2500

function collectRoots(start:Document|ShadowRoot=document,depth=0,out:Array<Document|ShadowRoot>=[]){
 if(out.length>=maxRoots||depth>maxRootDepth||out.includes(start))return out
 out.push(start)
 let elements:NodeListOf<Element>
 try{elements=start.querySelectorAll('*')}catch{return out}
 const limit=Math.min(elements.length,maxScanNodesPerRoot)
 for(let i=0;i<limit&&out.length<maxRoots;i++){
  const el=elements[i] as HTMLElement
  if(el.shadowRoot)collectRoots(el.shadowRoot,depth+1,out)
  if(el.tagName==='IFRAME'){
   try{
    const doc=(el as HTMLIFrameElement).contentDocument
    if(doc&&doc.body)collectRoots(doc,depth+1,out)
   }catch{
    // Cross-origin frame access is blocked by browser security; skip safely.
   }
  }
 }
 return out
}

function queryAllDeep<T extends Element=HTMLElement>(q:string,limit=500):T[]{
 const out:T[]=[]
 for(const root of collectRoots()){
  try{
   const nodes=root.querySelectorAll<T>(q)
   for(let i=0;i<nodes.length&&out.length<limit;i++)out.push(nodes[i])
  }catch{}
  if(out.length>=limit)break
 }
 return out
}

function visible(e:Element){
 return e.isConnected&&!e.closest(privateZone)&&e.getClientRects().length>0&&e.checkVisibility({checkOpacity:true,checkVisibilityCSS:true})&&!sensitive.test([e.id,e.getAttribute('name'),e.getAttribute('autocomplete'),e.getAttribute('placeholder'),e.getAttribute('aria-label')].join(' '))
}
function role(e:HTMLElement){
 return e.getAttribute('role')||({A:'link',BUTTON:'button',SELECT:'combobox',INPUT:e.getAttribute('type')||'textbox'} as Record<string,string>)[e.tagName]||e.localName
}
function name(e:HTMLElement){
 const root=e.getRootNode() as Document|ShadowRoot
 const byId=(id:string)=>(root&&'getElementById' in root?root.getElementById(id):null)||document.getElementById(id)
 const label=e.getAttribute('aria-labelledby')?.split(/\s+/).map(id=>(byId(id) as HTMLElement|null)?.innerText).join(' ')
 return clean(label||e.getAttribute('aria-label')||(e as HTMLInputElement).labels?.[0]?.innerText||e.getAttribute('placeholder')||(e instanceof HTMLSelectElement?'':e.innerText)||e.title||(e instanceof HTMLMediaElement?e.localName:''),100)
}
function candidates(){
 return queryAllDeep<HTMLElement>(selector,500).filter(e=>visible(e)&&!e.matches(':disabled,[aria-disabled=true]')&&name(e))
}
function busy(){
 if(document.readyState==='loading')return true
 const busySel='[aria-busy=true],[role=progressbar],.loading,[data-loading=true],[class*="spinner"]'
 const light=document.querySelectorAll(busySel)
 for(let i=0;i<light.length;i++){
  if(visible(light[i]))return true
 }
 return false
}
function readFromRoot(root:Document|ShadowRoot,q:string,limit:number){
 const body=root instanceof Document?root.body:root
 if(!body)return ''
 const lines:string[]=[]
 const walker=document.createTreeWalker(body,NodeFilter.SHOW_TEXT)
 let node:Node|null,remaining=limit,count=0
 while((node=walker.nextNode())&&remaining>0&&count++<5000){
  const e=node.parentElement
  if(!e||!node.textContent?.trim()||e.closest('script,style,noscript,form,input,select,textarea,[contenteditable],[role=textbox],details:not([open])')||!e.closest(q)||!visible(e))continue
  const text=clean(node.textContent,Math.min(remaining,480))
  if(text){lines.push(text);remaining-=text.length+1}
 }
 return lines.join('\n')
}
function read(q:string,limit=2600){
 const parts:string[]=[]
 let remaining=limit
 for(const root of collectRoots()){
  if(remaining<=0)break
  const chunk=readFromRoot(root,q==='body'?'body, :host':q,remaining)
  if(chunk){
   parts.push(chunk)
   remaining-=chunk.length+1
  }
 }
 if(!parts.length&&q==='body'){
  // Include readable text inside open shadow roots where parentElement isn't inside <body>.
  for(const root of collectRoots().slice(1)){
   if(remaining<=0)break
   const walker=document.createTreeWalker(root,NodeFilter.SHOW_TEXT)
   let node:Node|null,count=0
   while((node=walker.nextNode())&&remaining>0&&count++<1000){
    const e=node.parentElement
    if(!e||!node.textContent?.trim()||e.closest('script,style,noscript,form')||!visible(e))continue
    const text=clean(node.textContent,Math.min(remaining,480))
    if(text){parts.push(text);remaining-=text.length+1}
   }
  }
 }
 return parts.join('\n')
}
function headingLevel(e:Element){
 const m=e.tagName.match(/^H([1-6])$/)
 if(m)return Number(m[1])
 const aria=Number(e.getAttribute('aria-level'))
 return aria>=1&&aria<=6?aria:2
}
function extractHeadings(limit?:number):Heading[]{
 const out:Heading[]=[]
 const max=limit&&limit>0?Math.min(limit,50):20
 for(const e of queryAllDeep('h1,h2,h3,h4,h5,h6,[role=heading]',200)){
  if(!visible(e))continue
  const text=clean((e as HTMLElement).innerText||e.textContent||'',120)
  if(!text)continue
  out.push({level:headingLevel(e),text})
  if(out.length>=max)break
 }
 return out
}
function extractSection(target:string){
 const needle=target.toLowerCase().trim()
 const headings=queryAllDeep<HTMLElement>('h1,h2,h3,h4,h5,h6,[role=heading]',200).filter(visible)
 let match=headings.find(h=>clean(h.innerText||h.textContent||'',120).toLowerCase()===needle)
  || headings.find(h=>clean(h.innerText||h.textContent||'',120).toLowerCase().includes(needle))
 if(!match){
  for(const root of collectRoots()){
   if('getElementById' in root){
    const byId=root.getElementById(needle.replace(/\s+/g,'-'))
    if(byId&&visible(byId)){
     byId.scrollIntoView({behavior:'instant',block:'start'})
     return clean((byId as HTMLElement).innerText||byId.textContent||'',1800)
    }
   }
  }
  const anchor=queryAllDeep<HTMLAnchorElement>('a[href^="#"]',200).find(a=>visible(a)&&clean(a.innerText||a.textContent||'',120).toLowerCase().includes(needle))
  if(anchor){
   const hashId=decodeURIComponent(anchor.getAttribute('href')!.slice(1))
   const dest=document.getElementById(hashId)
   if(dest&&visible(dest)){
    dest.scrollIntoView({behavior:'instant',block:'start'})
    match=dest
   }
  }
 }
 if(!match)return ''
 match.scrollIntoView({behavior:'instant',block:'start'})
 const baseLevel=match.matches('h1,h2,h3,h4,h5,h6,[role=heading]')?headingLevel(match):2
 const parts:string[]=[clean(match.innerText||match.textContent||'',160)]
 let remaining=1800
 let cursor:Element|null=match.nextElementSibling
 if(!cursor&&match.parentElement&&match.parentElement.matches('div[class*="heading"],header')){
  cursor=match.parentElement.nextElementSibling
 }
 while(cursor&&remaining>0){
  if(cursor.matches('h1,h2,h3,h4,h5,h6,[role=heading]')&&headingLevel(cursor)<=baseLevel)break
  if(cursor.matches('div[class*="heading"]')){
   const inner=cursor.querySelector('h1,h2,h3,h4,h5,h6,[role=heading]')
   if(inner&&headingLevel(inner)<=baseLevel)break
  }
  if(visible(cursor)&&!cursor.closest('script,style,noscript,form')){
   const chunk=clean((cursor as HTMLElement).innerText||cursor.textContent||'',Math.min(remaining,500))
   if(chunk){parts.push(chunk);remaining-=chunk.length+1}
  }
  cursor=cursor.nextElementSibling
 }
 return parts.filter(Boolean).join('\n')
}

function readBestMedia():HTMLMediaElement|undefined{
 const media=queryAllDeep<HTMLMediaElement>('video,audio',20).filter(visible)
 const playing=media.find(m=>!m.paused&&!m.ended&&m.readyState>=2)
 if(playing)return playing
 const video=media.find(m=>m.tagName==='VIDEO')
 return video||media[0]
}

function mediaSnapshot(el?:HTMLMediaElement,advancing=false):PlaybackState{
 if(!el)return {playing:false,paused:true,readyState:0,currentTime:0,duration:0,advancing:false,srcPresent:false}
 const duration=Number.isFinite(el.duration)?el.duration:0
 const srcPresent=!!(el.currentSrc||el.src||el.querySelector('source[src]'))
 const playing=!el.paused&&!el.ended&&el.readyState>=2&&advancing
 return {
  playing,
  paused:el.paused,
  readyState:el.readyState,
  currentTime:Number(el.currentTime.toFixed(2)),
  duration:Number(duration.toFixed(2)),
  advancing,
  srcPresent
 }
}

async function verifyPlayback(signal:AbortSignal,waitMs=1600):Promise<PlaybackState>{
 const start=performance.now()
 let el=readBestMedia()
 if(!el&&waitMs>0){
  await new Promise<void>(resolve=>{
   const done=()=>{obs.disconnect();clearTimeout(timer);signal.removeEventListener('abort',done);resolve()}
   const check=()=>{el=readBestMedia();if(el)done()}
   const obs=new MutationObserver(check)
   obs.observe(document.documentElement,{childList:true,subtree:true,attributes:true})
   const timer=setTimeout(done,Math.min(waitMs,1200))
   signal.addEventListener('abort',done)
   check()
  })
 }
 signal.throwIfAborted()
 if(!el)return mediaSnapshot(undefined,false)
 const mediaEl:HTMLMediaElement=el
 const baseline=mediaEl.currentTime
 const remaining=Math.max(300,waitMs-(performance.now()-start))
 const advancing=await new Promise<boolean>(resolve=>{
  let settled=false
  const finish=(ok:boolean)=>{
   if(settled)return
   settled=true
   clearTimeout(timer)
   mediaEl.removeEventListener('timeupdate',onUpdate)
   mediaEl.removeEventListener('playing',onUpdate)
   signal.removeEventListener('abort',onAbort)
   resolve(ok)
  }
  const onUpdate=()=>{
   if(!mediaEl.paused&&!mediaEl.ended&&mediaEl.readyState>=2&&mediaEl.currentTime>baseline+0.02)finish(true)
  }
  const onAbort=()=>finish(false)
  const timer=setTimeout(()=>{
   const ok=!mediaEl.paused&&!mediaEl.ended&&mediaEl.readyState>=2&&mediaEl.currentTime>baseline+0.02
   finish(ok)
  },remaining)
  mediaEl.addEventListener('timeupdate',onUpdate)
  mediaEl.addEventListener('playing',onUpdate)
  signal.addEventListener('abort',onAbort)
  onUpdate()
 })
 return mediaSnapshot(mediaEl,advancing)
}

function wait(check:()=>boolean,signal:AbortSignal,timeoutMs=10000){
 return new Promise<void>((resolve,reject)=>{
  let done=false,scheduled=false
  const finish=(error?:Error)=>{
   if(done)return
   done=true
   observer.disconnect();clearTimeout(timer);signal.removeEventListener('abort',cancel)
   for(const t of events)window.removeEventListener(t,tick,true)
   error?reject(error):resolve()
  }
  const cancel=()=>finish(Error('Stopped'))
  const evaluate=()=>{scheduled=false;if(done)return;if(signal.aborted)cancel();else if(check())finish()}
  const tick=()=>{if(done||scheduled)return;scheduled=true;queueMicrotask(evaluate)}
  const events=['DOMContentLoaded','load','popstate','hashchange','transitionend','scroll','toggle','playing','pause','timeupdate','exp-route']
  const timer=setTimeout(()=>finish(new BrowserActionError('action_verification_failed','No verified page change. Check the tab or retry.')),timeoutMs)
  const observer=new MutationObserver(tick)
  observer.observe(document.documentElement,{attributes:true,childList:true,characterData:true,subtree:true})
  for(const t of events)window.addEventListener(t,tick,true)
  signal.addEventListener('abort',cancel);evaluate()
 })
}

let controller:AbortController|undefined,latest='',settle:(()=>void)|undefined
const refs=new Map<string,{e:HTMLElement,name:string,role:string,url:string,href:string|null}>()

async function run(m:any,signal:AbortSignal){
 const a=step.parse(m.action),start=performance.now()
 const valid=()=>{signal.throwIfAborted();if(!m.origin||site(location.href)!==m.origin||window!==top)throw new BrowserActionError('permission_denied','Page authorization changed')}
 valid()
 const find=(target:string)=>candidates().filter(e=>name(e).toLowerCase()===target.toLowerCase())
 await wait(()=>!!document.body&&!busy()&&(a.op!=='wait'||find(a.target).length>0||candidates().some(e=>name(e).toLowerCase().includes(a.target.toLowerCase()))),signal)
 valid()
 const ready=performance.now()
 let target:HTMLElement|undefined
 if(m.id){
  const ref=refs.get(m.id)
  if(!ref||!visible(ref.e)||!ref.e.matches(selector)||ref.e.matches(':disabled,[aria-disabled=true]')||ref.name!==name(ref.e)||ref.role!==role(ref.e)||ref.url!==location.href||ref.href!==ref.e.getAttribute('href'))throw new BrowserActionError('action_verification_failed','Stale control. Observe again.')
  target=ref.e
  if(target instanceof HTMLAnchorElement&&(!site(target.href)||target.hasAttribute('download')||target.target&&target.target!=='_self'||site(target.href)!==m.origin))throw new BrowserActionError('permission_denied','Open this link manually or use an authorized navigation.')
 }
 const hide=m.overlay?glow('EXPaiBr · '+a.op,target):()=>{}
 settle=hide
 try{
  const began=performance.now()
  let post:(()=>boolean)|undefined
  let playback:PlaybackState|undefined
  let alreadyCompleted=false
  const el=target as HTMLElement
  if(['click','focus','insert','search','select','expand','play','pause'].includes(a.op)&&!el)throw new BrowserActionError('dom_element_not_found','Observe a target first')
  if(el){
   if(danger.test(name(el))&&!m.approved)throw new BrowserActionError('permission_denied','Local confirmation required')
   if(a.op==='click'||a.op==='expand'){
    const href=location.href,expanded=el.getAttribute('aria-expanded'),pressed=el.getAttribute('aria-pressed'),dialog=el.closest('dialog,[role=dialog]'),details=el.closest('details'),label=name(el),origRole=role(el)
    if(a.op==='expand'&&(expanded!=='false'&&(!details||details.open)))throw new BrowserActionError('action_verification_failed','No collapsed control')
    const old=read('[role=status],[role=alert],main h1')
    el.click()
    post=()=>a.op==='expand'?el.getAttribute('aria-expanded')==='true'||!!details?.open:
     href!==location.href||!!dialog&&!visible(dialog)||expanded!==el.getAttribute('aria-expanded')||pressed!==el.getAttribute('aria-pressed')||!!details?.open||old!==read('[role=status],[role=alert],main h1')||!el.isConnected||(!visible(el)&&!find(label).some(c=>role(c)===origRole))
   }else if(a.op==='focus'||a.op==='insert'||a.op==='search'){
    if(!(el instanceof HTMLInputElement)||!['text','search'].includes(el.type)||el.readOnly)throw new BrowserActionError('unsupported_operation','Only plain text and search fields are supported')
    if(a.op==='focus'){el.focus();post=()=>document.activeElement===el}
    else{
     if(!('value' in a))throw new BrowserActionError('unsupported_operation','Missing input')
     const results='[role=list], [role=status], [data-results], .results, article, main h1',before=read(results)
     const beforeHref=location.href
     if(el.value&&el.value!==a.value&&!m.approved)throw new BrowserActionError('permission_denied','Local confirmation required')
     Object.getOwnPropertyDescriptor(HTMLInputElement.prototype,'value')!.set!.call(el,a.value)
     el.dispatchEvent(new Event('input',{bubbles:true}))
     el.dispatchEvent(new Event('change',{bubbles:true}))
     if(a.op==='search'){
      valid()
      if(el.form){
       if(typeof el.form.requestSubmit==='function')el.form.requestSubmit()
       else el.form.dispatchEvent(new Event('submit',{bubbles:true,cancelable:true}))
      }else{
       el.dispatchEvent(new KeyboardEvent('keydown',{key:'Enter',code:'Enter',bubbles:true,cancelable:true}))
       el.dispatchEvent(new KeyboardEvent('keyup',{key:'Enter',code:'Enter',bubbles:true}))
      }
      post=()=>{
       if(location.href!==beforeHref)return true
       const text=read(results)
       return text!==before&&text.toLowerCase().includes(a.value.toLowerCase())
      }
     }else post=()=>el.isConnected&&el.value===a.value
    }
   }else if(a.op==='select'&&el instanceof HTMLSelectElement){
    const needle=a.value.toLowerCase()
    const option=Array.from(el.options).find(o=>!o.disabled&&(o.text===a.value||o.text.toLowerCase()===needle||o.value===a.value))
    if(!option)throw new BrowserActionError('dom_element_not_found','Option unavailable')
    el.value=option.value;el.dispatchEvent(new Event('change',{bubbles:true}));post=()=>el.isConnected&&el.selectedOptions[0]===option
   }else if((a.op==='play'||a.op==='pause')&&el instanceof HTMLMediaElement){
    if(a.op==='play')void el.play().catch(()=>{});else el.pause()
    post=()=>el.paused===(a.op==='pause')
   }else throw new BrowserActionError('unsupported_operation','Incompatible control')
  }else if(a.op==='scroll'){
   const y=scrollY
   window.scrollTo({top:a.value==='top'?0:a.value==='bottom'?document.documentElement.scrollHeight:y+(a.value==='up'?-1:1)*innerHeight*.8,behavior:'instant'})
   post=()=>scrollY!==y
  }else if(a.op==='check_playback'){
   playback=await verifyPlayback(signal,600)
  }else if(a.op==='play_media'){
   const existing=await verifyPlayback(signal,450)
   if(existing.playing){
    playback=existing
    alreadyCompleted=true
   }else{
    const media=readBestMedia()
    if(media&&media.paused){
     void media.play().catch(()=>{})
    }
    const desired='target'in a&&a.target?a.target.toLowerCase():''
    const playBtn=candidates().find(c=>{
     const r=role(c),n=name(c).toLowerCase()
     if(!/button|link/.test(r))return false
     if(desired)return n===desired||n.includes(desired)
     return /^(play|resume|watch|watch now)$/.test(n)||/\b(play|resume)\b/.test(n)
    })
    if(playBtn&&(!media||media.paused)){
     playBtn.click()
    }
    playback=await verifyPlayback(signal,1800)
    if(!playback.playing){
     const reason=playback.srcPresent
      ?`Media element is present (paused=${playback.paused}, readyState=${playback.readyState}, currentTime=${playback.currentTime}), but playback is not advancing.`
      :'No actively playing video was detected after Play (may require sign-in, DRM interaction, or autoplay approval).'
     throw new BrowserActionError('action_verification_failed',reason)
    }
   }
  }
  const acted=performance.now()
  if(post){
   await wait(()=>!busy()&&post!(),signal)
   await new Promise(r=>setTimeout(r,60))
   if(busy())await wait(()=>!busy(),signal,4000)
  }
  valid()
  const checked=performance.now()
  refs.clear()
  const controls:Control[]=[]
  for(const e of candidates()){
   const id=crypto.randomUUID(),n=name(e),r=role(e)
   refs.set(id,{e,name:n,role:r,url:location.href,href:e.getAttribute('href')})
   controls.push({id,name:n,role:r,link:e instanceof HTMLAnchorElement&&site(e.href)===site(location.href)&&!e.search&&!e.hash?e.href:undefined})
   if(controls.length>=48)break
  }
  let headings:Heading[]|undefined
  let sectionText:string|undefined
  let text=''
  const pageTitle=clean(document.title)
  if(a.op==='status'){
   headings=extractHeadings(8)
   text=pageTitle
  }else if(a.op==='title'){
   text=pageTitle
  }else if(a.op==='headings'){
   headings=extractHeadings(a.limit)
   text=(pageTitle?'Title: '+pageTitle+'\n':'')+headings.map(h=>'H'+h.level+': '+h.text).join('\n')
  }else if(a.op==='section'){
   sectionText=extractSection(a.target)
   if(!sectionText)throw new BrowserActionError('dom_element_not_found','Section "'+a.target+'" was not found on this page.')
   text=sectionText
  }else if(a.op==='check_playback'||a.op==='play_media'){
   text=playback?.playing
    ?`Playing (${playback.currentTime}s${playback.duration?' / '+playback.duration+'s':''}, readyState=${playback.readyState})`
    :`Not playing (paused=${playback?.paused??true}, readyState=${playback?.readyState??0})`
  }else{
   const q=({article:document.querySelector('article')?'article':'main',paragraphs:'p',tables:'th,td',read:'body'} as Record<string,string>)[a.op]
   text=q?read(q):a.op==='links'?queryAllDeep<HTMLAnchorElement>('a[href]',200).filter(l=>visible(l)&&site(l.href)).slice(0,20).map(l=>clean(l.textContent||'')+' '+site(l.href)+l.pathname.replace(/[\w-]{24,}/g,'…').slice(0,100)).join('\n'):''
   if((q||a.op==='links')&&!text)throw new BrowserActionError('dom_element_not_found','No matching visible content')
  }
  const result:Evidence={
   controls,
   text,
   title:pageTitle,
   url:location.origin+location.pathname.slice(0,160),
   headings,
   sectionText,
   playback,
   alreadyCompleted:alreadyCompleted||undefined,
   loading:busy(),
   dialogs:queryAllDeep('dialog[open],[role=dialog],[aria-modal=true]',50).filter(visible).length,
   readyMs:ready-start,
   queryMs:performance.now()-checked,
   actionMs:acted-began,
   verifyMs:checked-acted
  }
  return result
 }finally{hide()}
}
if(!world.expInstalled){
 world.expInstalled=true
 window.addEventListener('pageshow',e=>{
  if(e.persisted){
   refs.clear()
   window.dispatchEvent(new Event('exp-route'))
  }
 })
 chrome.runtime.onMessage.addListener((m,sender,reply)=>{
  if(sender.id!==chrome.runtime.id)return
  if(m.kind==='route'){window.dispatchEvent(new Event('exp-route'));return}
  if(m.kind==='settle'){settle?.();return}
  if(m.kind==='stop'){if(latest===m.run)controller?.abort();return}
  if(m.kind!=='dom')return
  controller?.abort();controller=new AbortController();latest=m.run
  run(m,controller.signal).then(
   data=>reply({data}),
   e=>reply({error:e.message,errorCode:e instanceof BrowserActionError?e.code:undefined})
  )
  return true
 })
}
