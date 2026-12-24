import {clean,danger,sensitive,site,step,type Evidence,type Control,type Heading} from '../browser/schema.ts'
import {glow} from '../animations/overlay'
const world=globalThis as typeof globalThis & {expInstalled?:boolean}
const privateZone='[hidden],[inert],[aria-hidden=true],textarea,[contenteditable],input:not([type=search]):not([type=text]):not([type=button]):not([type=submit]),[autocomplete^=cc-],[autocomplete*=password],form:has(input[type=password],input[autocomplete^=cc-])'
const selector='a[href],button,input,select,summary,video,audio,[role=button],[role=tab],[role=link],[role=searchbox],[aria-expanded]'
function visible(e:Element){
 return e.isConnected&&!e.closest(privateZone)&&e.getClientRects().length>0&&e.checkVisibility({checkOpacity:true,checkVisibilityCSS:true})&&!sensitive.test([e.id,e.getAttribute('name'),e.getAttribute('autocomplete'),e.getAttribute('placeholder'),e.getAttribute('aria-label')].join(' '))
}
function role(e:HTMLElement){
 return e.getAttribute('role')||({A:'link',BUTTON:'button',SELECT:'combobox',INPUT:e.getAttribute('type')||'textbox'} as Record<string,string>)[e.tagName]||e.localName
}
function name(e:HTMLElement){
 const label=e.getAttribute('aria-labelledby')?.split(/\s+/).map(id=>document.getElementById(id)?.innerText).join(' ')
 return clean(label||e.getAttribute('aria-label')||(e as HTMLInputElement).labels?.[0]?.innerText||e.getAttribute('placeholder')||(e instanceof HTMLSelectElement?'':e.innerText)||e.title||(e instanceof HTMLMediaElement?e.localName:''),100)
}
function candidates(){
 return Array.from(document.querySelectorAll<HTMLElement>(selector)).slice(0,500).filter(e=>visible(e)&&!e.matches(':disabled,[aria-disabled=true]')&&name(e))
}
function busy(){
 return document.readyState==='loading'||Array.from(document.querySelectorAll('[aria-busy=true],[role=progressbar],.loading,[data-loading=true],[class*="spinner"]')).some(visible)
}
function read(q:string,limit=2600){
 const lines:string[]=[]
 const walker=document.createTreeWalker(document.body,NodeFilter.SHOW_TEXT)
 let node:Node|null,remaining=limit,count=0
 while((node=walker.nextNode())&&remaining>0&&count++<5000){
  const e=node.parentElement!
  if(!node.textContent?.trim()||e.closest('script,style,noscript,form,input,select,textarea,[contenteditable],[role=textbox],details:not([open])')||!e.closest(q)||!visible(e))continue
  const text=clean(node.textContent,Math.min(remaining,480))
  if(text){lines.push(text);remaining-=text.length+1}
 }
 return lines.join('\n')
}
function headingLevel(e:Element){
 const m=e.tagName.match(/^H([1-6])$/)
 if(m)return Number(m[1])
 const aria=Number(e.getAttribute('aria-level'))
 return aria>=1&&aria<=6?aria:2
}
function extractHeadings():Heading[]{
 const out:Heading[]=[]
 for(const e of Array.from(document.querySelectorAll('h1,h2,h3,h4,h5,h6,[role=heading]'))){
  if(!visible(e))continue
  const text=clean((e as HTMLElement).innerText||e.textContent||'',120)
  if(!text)continue
  out.push({level:headingLevel(e),text})
  if(out.length>=20)break
 }
 return out
}
function extractSection(target:string){
 const needle=target.toLowerCase().trim()
 const headings=Array.from(document.querySelectorAll<HTMLElement>('h1,h2,h3,h4,h5,h6,[role=heading]')).filter(visible)
 let match=headings.find(h=>clean(h.innerText||h.textContent||'',120).toLowerCase()===needle)
  || headings.find(h=>clean(h.innerText||h.textContent||'',120).toLowerCase().includes(needle))
 if(!match){
  const byId=document.getElementById(needle.replace(/\s+/g,'-'))
  if(byId&&visible(byId)){
   byId.scrollIntoView({behavior:'instant',block:'start'})
   return clean(byId.innerText||byId.textContent||'',1800)
  }
  const anchor=Array.from(document.querySelectorAll<HTMLAnchorElement>('a[href^="#"]')).find(a=>visible(a)&&clean(a.innerText||a.textContent||'',120).toLowerCase().includes(needle))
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
 // Support headings wrapped inside <div class="mw-heading"> (Wikipedia pattern).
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
function wait(check:()=>boolean,signal:AbortSignal,timeoutMs=10000){
 return new Promise<void>((resolve,reject)=>{
  const finish=(error?:string)=>{
   observer.disconnect();clearTimeout(timer);signal.removeEventListener('abort',cancel)
   for(const t of events)window.removeEventListener(t,tick,true)
   error?reject(Error(error)):resolve()
  }
  const cancel=()=>finish('Stopped')
  const tick=()=>{if(signal.aborted)cancel();else if(check())finish()}
  const events=['DOMContentLoaded','load','popstate','hashchange','transitionend','scroll','toggle','playing','pause','exp-route']
  const timer=setTimeout(()=>finish('No verified page change. Check the tab or use a trusted gesture.'),timeoutMs)
  const observer=new MutationObserver(tick)
  observer.observe(document.documentElement,{attributes:true,childList:true,characterData:true,subtree:true})
  for(const t of events)window.addEventListener(t,tick,true)
  signal.addEventListener('abort',cancel);tick()
 })
}
let controller:AbortController|undefined,latest='',settle:(()=>void)|undefined
const refs=new Map<string,{e:HTMLElement,name:string,role:string,url:string,href:string|null}>()
async function run(m:any,signal:AbortSignal){
 const a=step.parse(m.action),start=performance.now()
 const valid=()=>{signal.throwIfAborted();if(!m.origin||site(location.href)!==m.origin||window!==top)throw Error('Page authorization changed')}
 valid()
 const find=(target:string)=>candidates().filter(e=>name(e).toLowerCase()===target.toLowerCase())
 await wait(()=>!!document.body&&!busy()&&(a.op!=='wait'||find(a.target).length>0||candidates().some(e=>name(e).toLowerCase().includes(a.target.toLowerCase()))),signal)
 valid()
 const ready=performance.now()
 let target:HTMLElement|undefined
 if(m.id){
  const ref=refs.get(m.id)
  if(!ref||!visible(ref.e)||!ref.e.matches(selector)||ref.e.matches(':disabled,[aria-disabled=true]')||ref.name!==name(ref.e)||ref.role!==role(ref.e)||ref.url!==location.href||ref.href!==ref.e.getAttribute('href'))throw Error('Stale control. Observe again.')
  target=ref.e
  if(target instanceof HTMLAnchorElement&&(!site(target.href)||target.hasAttribute('download')||target.target&&target.target!=='_self'||site(target.href)!==m.origin))throw Error('Open this link manually or use an authorized navigation.')
 }
 const hide=m.overlay?glow('EXPaiBr · '+a.op,target):()=>{}
 settle=hide
 try{
  const began=performance.now()
  let post:(()=>boolean)|undefined
  const el=target as HTMLElement
  if(['click','focus','insert','search','select','expand','play','pause'].includes(a.op)&&!el)throw Error('Observe a target first')
  if(el){
   if(danger.test(name(el))&&!m.approved)throw Error('Local confirmation required')
   if(el.closest('form')&&a.op==='click'&&danger.test(name(el))&&!m.approved)throw Error('Local confirmation required')
   if(a.op==='click'||a.op==='expand'){
    const href=location.href,expanded=el.getAttribute('aria-expanded'),pressed=el.getAttribute('aria-pressed'),dialog=el.closest('dialog,[role=dialog]'),details=el.closest('details'),label=name(el)
    if(a.op==='expand'&&(expanded!=='false'&&(!details||details.open)))throw Error('No collapsed control')
    const old=read('[role=status],[role=alert],main h1')
    el.click()
    post=()=>a.op==='expand'?el.getAttribute('aria-expanded')==='true'||!!details?.open:
     href!==location.href||!!dialog&&!visible(dialog)||expanded!==el.getAttribute('aria-expanded')||pressed!==el.getAttribute('aria-pressed')||!!details?.open||old!==read('[role=status],[role=alert],main h1')||!visible(el)&&find(label).length===0
   }else if(a.op==='focus'||a.op==='insert'||a.op==='search'){
    if(!(el instanceof HTMLInputElement)||!['text','search'].includes(el.type)||el.readOnly)throw Error('Only plain text and search fields are supported')
    if(a.op==='focus'){el.focus();post=()=>document.activeElement===el}
    else{
     if(!('value' in a))throw Error('Missing input')
     const results='[role=list], [role=status], [data-results], .results, article, main h1',before=read(results)
     const beforeHref=location.href
     if(el.value&&el.value!==a.value&&!m.approved)throw Error('Local confirmation required')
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
    if(!option)throw Error('Option unavailable')
    el.value=option.value;el.dispatchEvent(new Event('change',{bubbles:true}));post=()=>el.isConnected&&el.selectedOptions[0]===option
   }else if((a.op==='play'||a.op==='pause')&&el instanceof HTMLMediaElement){
    if(a.op==='play')void el.play().catch(()=>{});else el.pause()
    post=()=>el.paused===(a.op==='pause')
   }else throw Error('Incompatible control')
  }else if(a.op==='scroll'){
   const y=scrollY
   window.scrollTo({top:a.value==='top'?0:a.value==='bottom'?document.documentElement.scrollHeight:y+(a.value==='up'?-1:1)*innerHeight*.8,behavior:'instant'})
   post=()=>scrollY!==y
  }
  const acted=performance.now()
  if(post){
   await wait(()=>!busy()&&post!(),signal)
   // Brief SPA quiescence wait after dynamic transitions clear busy state.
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
  if(a.op==='headings'){
   headings=extractHeadings()
   text=(pageTitle?'Title: '+pageTitle+'\n':'')+headings.map(h=>'H'+h.level+': '+h.text).join('\n')
  }else if(a.op==='section'){
   sectionText=extractSection(a.target)
   if(!sectionText)throw Error('Section "'+a.target+'" was not found on this page.')
   text=sectionText
  }else{
   const q=({article:document.querySelector('article')?'article':'main',paragraphs:'p',tables:'th,td',read:'body'} as Record<string,string>)[a.op]
   text=q?read(q):a.op==='links'?Array.from(document.links).filter(l=>visible(l)&&site(l.href)).slice(0,20).map(l=>clean(l.textContent||'')+' '+site(l.href)+l.pathname.replace(/[\w-]{24,}/g,'…').slice(0,100)).join('\n'):''
   if((q||a.op==='links')&&!text)throw Error('No matching visible content')
  }
  const result:Evidence={
   controls,
   text,
   title:pageTitle,
   url:location.origin+location.pathname.slice(0,160),
   headings,
   sectionText,
   loading:busy(),
   dialogs:Array.from(document.querySelectorAll('dialog[open],[role=dialog],[aria-modal=true]')).filter(visible).length,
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
 chrome.runtime.onMessage.addListener((m,sender,reply)=>{
  if(sender.id!==chrome.runtime.id)return
  if(m.kind==='route'){window.dispatchEvent(new Event('exp-route'));return}
  if(m.kind==='settle'){settle?.();return}
  if(m.kind==='stop'){if(latest===m.run)controller?.abort();return}
  if(m.kind!=='dom')return
  controller?.abort();controller=new AbortController();latest=m.run
  run(m,controller.signal).then(data=>reply({data}),e=>reply({error:e.message}))
  return true
 })
}
