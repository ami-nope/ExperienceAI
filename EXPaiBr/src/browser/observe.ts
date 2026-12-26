import {allowed,site,BrowserActionError,type Settings,type Step,type Evidence,type BrowserErrorCode} from './schema.ts'
import {check} from '../permissions/access'

export type DocumentSnapshot={
 tabId:number
 windowId?:number
 frameId:number
 documentId?:string
 url:string
 title:string
 generation:number
}

export async function snapshotDocument(tabId:number,generation:number):Promise<DocumentSnapshot>{
 let url='',title='',documentId:string|undefined,windowId:number|undefined
 const [tab,frame]=await Promise.all([
  chrome.tabs.get(tabId).catch(()=>undefined),
  chrome.webNavigation.getFrame({tabId,frameId:0}).catch(()=>undefined)
 ])
 url=frame?.url||tab?.url||''
 title=tab?.title||''
 windowId=tab?.windowId
 documentId=frame?.documentId
 return {tabId,windowId,frameId:0,documentId,url,title,generation}
}

export function isNavChannelClosure(err:unknown):boolean{
 if(err instanceof BrowserActionError)return false
 const msg=String((err as Error)?.message??err)
 return /back\/forward cache|message channel closed|message port closed|port closed|receiving end does not exist|frame .* was removed/i.test(msg)
}

const readOnlyDomOps=new Set(['observe','status','controls','read','article','title','headings','paragraphs','tables','links','section','inspect','check_playback','extract_structured','awareness_snapshot','capture_region'])

const overlayTabs=new Map<string,Set<number>>()
export function endOverlay(run:string){
 const tabs=overlayTabs.get(run)
 overlayTabs.delete(run)
 for(const id of tabs??[])void chrome.tabs.sendMessage(id,{kind:'settle',run}).catch(()=>{})
}

export async function dom(p:Settings,action:Step,run:string,signal:AbortSignal,id?:string,approved=false,waitMs?:number,observationId?:string,elementIdentity?:string,navigationGeneration?:number):Promise<Evidence>{
 const tab=p.tab,t=await check(p,tab)
 signal.throwIfAborted()
 if(!id&&action.op!=='awareness_snapshot')await chrome.scripting.executeScript({target:{tabId:tab},files:['content.js']})
 signal.throwIfAborted()
 if(p.overlay){
  if(!overlayTabs.has(run))overlayTabs.set(run,new Set())
  overlayTabs.get(run)!.add(tab)
 }
 const stop=()=>void chrome.tabs.sendMessage(tab,{kind:'stop',run}).catch(()=>{})
 signal.addEventListener('abort',stop)
 try{
  const sendDom=()=>chrome.tabs.sendMessage(tab,{kind:'dom',origin:site(t.url),run,id,action,approved,overlay:p.overlay,waitMs,observationId,elementIdentity,navigationGeneration},{frameId:0})
  let res:any
  try{
   res=await sendDom()
  }catch(err){
   signal.throwIfAborted()
   if(!readOnlyDomOps.has(action.op)||!isNavChannelClosure(err))throw err
   // One bounded local reconnect for read-only observation after transient navigation/channel closure.
   await check(p,tab)
   signal.throwIfAborted()
   await chrome.scripting.executeScript({target:{tabId:tab},files:['content.js']})
   try{
    res=await sendDom()
   }catch(retryErr){
    signal.throwIfAborted()
    if(isNavChannelClosure(retryErr))throw new BrowserActionError('document_unavailable','Document replaced or unavailable during read-only observation.')
    throw retryErr
   }
  }
  signal.throwIfAborted()
  if(!res?.data){
   if(res?.errorCode)throw new BrowserActionError(res.errorCode as BrowserErrorCode,res?.error||'No page evidence')
   throw Error(res?.error||'No page evidence')
  }
  await check(p,tab)
  return res.data
 }finally{signal.removeEventListener('abort',stop)}
}

function normalizedURL(raw=''){
 try{
  const u=new URL(raw)
  return u.origin+u.pathname.replace(/\/+$/,'')
 }catch{return ''}
}

function queryMatchesEvidence(query:string,ev:Evidence,url:string):boolean{
 const words=query.toLowerCase().split(/\s+/).filter(w=>w.length>=2)
 if(!words.length)return false
 const hay=[
  url,
  ev.title,
  ev.text,
  ...(ev.headings?.map(h=>h.text)??[])
 ].join(' ').toLowerCase()
 return words.some(w=>hay.includes(w))
}

export async function dispatchNavigationSafe(
 p:Settings,
 action:Step,
 run:string,
 signal:AbortSignal,
 id:string|undefined,
 approved:boolean,
 generation:number,
 observationId?:string,
 elementIdentity?:string,
 navigationGeneration?:number
):Promise<{evidence:Evidence,navigated:boolean,transitionMs:number,documentId?:string}>{
 const tab=p.tab
 const started=Date.now()
 const before=await snapshotDocument(tab,generation)

 let navStarted=false
 let navCommitted=false
 let navCompleted=false
 let domLoadedAt=0
 let spaNavigated=false
 let tabComplete=false
 let navError=''
 let latestDocId=before.documentId
 let latestUrl=before.url
 let settleResolve:(()=>void)|undefined

 const wake=()=>{if(settleResolve){const fn=settleResolve;settleResolve=undefined;fn()}}

 const onBefore=(d:{tabId:number,frameId:number,url:string})=>{
  if(d.tabId!==tab||d.frameId!==0)return
  navStarted=true
  navCompleted=false
  tabComplete=false
 }
 const onCommitted=(d:{tabId:number,frameId:number,url:string,documentId?:string})=>{
  if(d.tabId!==tab||d.frameId!==0)return
  navStarted=true
  navCommitted=true
  latestUrl=d.url||latestUrl
  if(d.documentId)latestDocId=d.documentId
  wake()
 }
 const onDOMLoaded=(d:{tabId:number,frameId:number,url:string,documentId?:string})=>{
  if(d.tabId!==tab||d.frameId!==0)return
  if(!domLoadedAt)domLoadedAt=Date.now()
  if(d.documentId)latestDocId=d.documentId
  if(d.url)latestUrl=d.url
  wake()
 }
 const onCompleted=(d:{tabId:number,frameId:number,url:string,documentId?:string})=>{
  if(d.tabId!==tab||d.frameId!==0)return
  navCompleted=true
  if(d.documentId)latestDocId=d.documentId
  if(d.url)latestUrl=d.url
  wake()
 }
 const onHistory=(d:{tabId:number,frameId:number,url:string})=>{
  if(d.tabId!==tab||d.frameId!==0)return
  spaNavigated=true
  latestUrl=d.url||latestUrl
  wake()
 }
 const onRef=(d:{tabId:number,frameId:number,url:string})=>{
  if(d.tabId!==tab||d.frameId!==0)return
  spaNavigated=true
  latestUrl=d.url||latestUrl
  wake()
 }
 const onErr=(d:{tabId:number,frameId:number,error:string})=>{
  if(d.tabId!==tab||d.frameId!==0)return
  if(d.error==='net::ERR_ABORTED')return
  navError=d.error||'navigation_error'
  wake()
 }
 const onUpdated=(tabId:number,info:chrome.tabs.OnUpdatedInfo,t:chrome.tabs.Tab)=>{
  if(tabId!==tab)return
  if(info.url)latestUrl=info.url
  if(info.status==='loading'){navStarted=true;tabComplete=false}
  if(info.status==='complete'){tabComplete=true;wake()}
  if(t.url)latestUrl=t.url
 }

 const detach=()=>{
  chrome.webNavigation.onBeforeNavigate.removeListener(onBefore)
  chrome.webNavigation.onCommitted.removeListener(onCommitted)
  chrome.webNavigation.onDOMContentLoaded.removeListener(onDOMLoaded)
  chrome.webNavigation.onCompleted.removeListener(onCompleted)
  chrome.webNavigation.onHistoryStateUpdated.removeListener(onHistory)
  chrome.webNavigation.onReferenceFragmentUpdated.removeListener(onRef)
  chrome.webNavigation.onErrorOccurred.removeListener(onErr)
  chrome.tabs.onUpdated.removeListener(onUpdated)
 }

 chrome.webNavigation.onBeforeNavigate.addListener(onBefore)
 chrome.webNavigation.onCommitted.addListener(onCommitted)
 chrome.webNavigation.onDOMContentLoaded.addListener(onDOMLoaded)
 chrome.webNavigation.onCompleted.addListener(onCompleted)
 chrome.webNavigation.onHistoryStateUpdated.addListener(onHistory)
 chrome.webNavigation.onReferenceFragmentUpdated.addListener(onRef)
 chrome.webNavigation.onErrorOccurred.addListener(onErr)
 chrome.tabs.onUpdated.addListener(onUpdated)

 const waitSettlement=async(timeoutMs:number)=>{
  const deadline=Date.now()+timeoutMs
  while(Date.now()<deadline){
   signal.throwIfAborted()
   if(navError)throw new BrowserActionError('action_verification_failed','Navigation failed: '+navError)
   let tabState:chrome.tabs.Tab|undefined
   try{tabState=await chrome.tabs.get(tab)}catch{throw new BrowserActionError('target_tab_unavailable','Tab closed during navigation.')}
   const urlChanged=!!tabState.url&&tabState.url!==before.url
   const docChanged=!!latestDocId&&latestDocId!==before.documentId
   if(tabState.status==='complete'&&(navCompleted||(navCommitted&&tabComplete)||(urlChanged||docChanged))){
    return
   }
   if(domLoadedAt>0&&(urlChanged||docChanged||navCommitted)&&Date.now()-domLoadedAt>=60){
    return
   }
   const remain=deadline-Date.now()
   if(remain<=0)break
   const waitSlice=domLoadedAt>0?Math.max(10,60-(Date.now()-domLoadedAt)):40
   await new Promise<void>((resolve)=>{
    const timer=setTimeout(()=>{settleResolve=undefined;resolve()},Math.min(remain,waitSlice))
    const onAbort=()=>{clearTimeout(timer);settleResolve=undefined;resolve()}
    settleResolve=()=>{clearTimeout(timer);signal.removeEventListener('abort',onAbort);resolve()}
    signal.addEventListener('abort',onAbort,{once:true})
   })
  }
  signal.throwIfAborted()
 }

 try{
  let domEvidence:Evidence|undefined
  let closedByNav=false
  try{
   domEvidence=await dom(p,action,run,signal,id,approved,undefined,observationId,elementIdentity,navigationGeneration)
  }catch(e){
   signal.throwIfAborted()
   if(!isNavChannelClosure(e))throw e
   closedByNav=true
  }

  if(!closedByNav&&domEvidence){
   // If the action triggered a full-page navigation right as the old script returned, wait and re-observe the new document.
   if(navCommitted||navStarted&&!spaNavigated){
    if(!navCompleted&&!tabComplete)await waitSettlement(15000)
    const destTab=await check(p,tab)
    p.origin=site(destTab.url)||p.origin
    const [fresh,afterSnap]=await Promise.all([dom(p,{op:'status'},run,signal),snapshotDocument(tab,generation)])
    fresh.transitionMs=Date.now()-started
    fresh.tabId=tab
    return {evidence:fresh,navigated:true,transitionMs:Date.now()-started,documentId:afterSnap.documentId}
   }
   domEvidence.tabId=tab
   return {
    evidence:domEvidence,
    navigated:navCommitted||spaNavigated,
    transitionMs:Date.now()-started,
    documentId:latestDocId
   }
  }

  // Channel closed (e.g. BFCache / full-page navigation). Never blindly re-dispatch!
  await waitSettlement(navStarted||navCommitted?15000:2500)
  // If a navigation started just before the short grace ended, give it full settlement time.
  if((navStarted||navCommitted)&&!navCompleted&&!tabComplete){
   await waitSettlement(15000)
  }
  const destTab=await check(p,tab)
  p.origin=site(destTab.url)||p.origin
  const afterSnap=await snapshotDocument(tab,generation)
  const docChanged=(!!afterSnap.documentId&&afterSnap.documentId!==before.documentId)
   ||afterSnap.url!==before.url
   ||navCommitted
   ||spaNavigated

  let afterEvidence:Evidence|undefined
  try{
   afterEvidence=await dom(p,{op:'status'},run,signal)
  }catch(reErr){
   signal.throwIfAborted()
   if(isNavChannelClosure(reErr)){
    // Second rapid redirect/replacement — wait once more and re-observe.
    await waitSettlement(10000)
    const finalTab=await check(p,tab)
    p.origin=site(finalTab.url)||p.origin
    afterEvidence=await dom(p,{op:'status'},run,signal)
   }else{
    throw reErr
   }
  }
  const finalSnap=await snapshotDocument(tab,generation)
  const finalChanged=docChanged
   ||(!!finalSnap.documentId&&finalSnap.documentId!==before.documentId)
   ||finalSnap.url!==before.url

  if(action.op==='search'){
   const matchesQuery=queryMatchesEvidence(action.value,afterEvidence,finalSnap.url)
   const searchRoute=/[?&](?:search|q|query)=|\/(?:search|results)\b/i.test(finalSnap.url)
   if(!finalChanged&&!matchesQuery&&!searchRoute){
    throw new BrowserActionError('action_outcome_unknown','Search channel closed without verified navigation or matching destination; not retrying automatically.')
   }
   if(finalChanged&&!matchesQuery&&!searchRoute&&afterEvidence.title===before.title){
    throw new BrowserActionError('action_outcome_unknown','Search triggered navigation, but destination did not reflect the query; inspect tab before retrying.')
   }
  }else if(!finalChanged&&afterEvidence.title===before.title){
   throw new BrowserActionError('action_outcome_unknown','Action channel closed without verified destination change; inspect tab before retrying.')
  }

  afterEvidence.tabId=tab
  afterEvidence.transitionMs=Date.now()-started
  return {
   evidence:afterEvidence,
   navigated:true,
   transitionMs:Date.now()-started,
   documentId:finalSnap.documentId
  }
 }finally{
  detach()
 }
}

export function transition(tab:number,signal:AbortSignal,trigger:()=>Promise<unknown>,expected?:string,previousUrl?:string){
 signal.throwIfAborted()
 const started=Date.now()
 return new Promise<number>((resolve,reject)=>{
  let settled=false
  let domLoadedTimer:ReturnType<typeof setTimeout>|undefined
  const finish=(error?:string)=>{
   if(settled)return
   settled=true
   clearTimeout(timer)
   if(domLoadedTimer)clearTimeout(domLoadedTimer)
   chrome.tabs.onUpdated.removeListener(updated)
   chrome.webNavigation.onCommitted.removeListener(committed)
   chrome.webNavigation.onDOMContentLoaded.removeListener(domLoaded)
   chrome.webNavigation.onCompleted.removeListener(done)
   chrome.webNavigation.onHistoryStateUpdated.removeListener(historyUpdated)
   signal.removeEventListener('abort',stop)
   if(error)reject(new BrowserActionError(error==='Browser refused navigation'?'action_verification_failed':'page_loading',error))
   else resolve(Date.now()-started)
  }
  const stop=()=>finish('Navigation stopped')
  const timer=setTimeout(()=>finish('Page load not verified. Check the requested route.'),15000)
  const wantOrigin=expected?site(expected):''
  const wantNorm=expected?normalizedURL(expected):''
  const matches=(url?:string)=>{
   if(!url||!site(url))return false
   if(previousUrl&&url===previousUrl)return false
   if(!expected)return true
   const norm=normalizedURL(url)
   if(norm===wantNorm)return true
   return !!wantOrigin&&site(url)===wantOrigin&&(wantNorm===wantOrigin||norm.startsWith(wantNorm+'/'))
  }
  const failIfNonWeb=(url?:string)=>{
   if(!expected&&previousUrl&&url&&url!==previousUrl&&!site(url)){
    finish('History navigation left authorized web pages.')
    return true
   }
   return false
  }
  const updated=(id:number,d:chrome.tabs.OnUpdatedInfo,t:chrome.tabs.Tab)=>{
   if(id!==tab)return
   if(d.status==='complete'&&!failIfNonWeb(t.url)&&matches(t.url))finish()
  }
  const committed=(d:{tabId:number,frameId:number,url:string,transitionQualifiers?:string[]})=>{
   // Support BFCache restoration on back/forward where onCompleted may not fire.
   if(d.tabId===tab&&!d.frameId&&!failIfNonWeb(d.url)&&matches(d.url)){
    if(d.transitionQualifiers?.includes('forward_back')||previousUrl)finish()
   }
  }
  const domLoaded=(d:{tabId:number,frameId:number,url:string})=>{
   // Once DOMContentLoaded matches the destination, give onCompleted a brief 60ms grace
   // so slow third-party scripts/subresources do not starve navigation into a 15s timeout.
   if(d.tabId===tab&&!d.frameId&&!failIfNonWeb(d.url)&&matches(d.url)&&!domLoadedTimer){
    domLoadedTimer=setTimeout(()=>finish(),60)
   }
  }
  const done=(d:{tabId:number,frameId:number,url:string})=>{
   if(d.tabId===tab&&!d.frameId&&!failIfNonWeb(d.url)&&matches(d.url))finish()
  }
  const historyUpdated=(d:{tabId:number,frameId:number,url:string})=>{
   if(d.tabId===tab&&!d.frameId&&matches(d.url))finish()
  }
  chrome.tabs.onUpdated.addListener(updated)
  chrome.webNavigation.onCommitted.addListener(committed)
  chrome.webNavigation.onDOMContentLoaded.addListener(domLoaded)
  chrome.webNavigation.onCompleted.addListener(done)
  chrome.webNavigation.onHistoryStateUpdated.addListener(historyUpdated)
  signal.addEventListener('abort',stop)
  void trigger().catch(()=>finish('Browser refused navigation'))
 })
}

let at=0
const MAX_FRAME_WIDTH=1280
const MAX_FRAME_HEIGHT=720

function bytesToBase64(bytes:Uint8Array):string{
 let bin=''
 const chunk=0x8000
 for(let i=0;i<bytes.length;i+=chunk){
  bin+=String.fromCharCode(...bytes.subarray(i,i+chunk))
 }
 return btoa(bin)
}

export async function frame(p:Settings,signal:AbortSignal,allowAutopilot=false){
 const tab=p.tab
 let t=await check(p,tab)
 if(!allowAutopilot&&p.capture==='Off')throw Error('Enable capture and retry.')
 if(Date.now()-at<100)throw Error('Capture cooldown active. Retry briefly.')
 if(!t.active&&allowAutopilot){
  try{
   const activated=await chrome.tabs.update(tab,{active:true})
   if(activated?.windowId!=null)await chrome.windows.update(activated.windowId,{focused:true})
   await new Promise(r=>setTimeout(r,50))
   t=await check(p,tab)
  }catch{}
 }
 if(!t.active)throw Error('Select the authorized tab, enable capture and retry.')
 const safe=async()=>{
  const [res]=await chrome.scripting.executeScript({target:{tabId:tab},func:()=>!document.querySelector('input[type=password],input[autocomplete^="cc-"],input[autocomplete="one-time-code"]')})
  const current=await chrome.tabs.get(tab)
  signal.throwIfAborted()
  if(!res.result||!current.active||current.url!==t.url||!allowed(p,tab,current.url||''))throw Error('Capture blocked on password or payment page')
 }
 await safe();at=Date.now()
 let url:string
 try{
  url=await chrome.tabs.captureVisibleTab(t.windowId,{format:'jpeg',quality:50})
 }catch(capErr){
  const msg=String((capErr as Error)?.message??capErr)
  if(/activeTab|<all_urls>|permission/i.test(msg)){
   throw new BrowserActionError('permission_denied','Browser tab capture requires host permissions for this tab.')
  }
  throw capErr
 }
 const after=await chrome.tabs.get(tab)
 signal.throwIfAborted()
 if(!after.active||after.url!==t.url||!allowed(p,tab,after.url||''))throw Error('Capture blocked on password or payment page')

 const rawBase64=url.split(',')[1]||''
 let width=t.width||0
 let height=t.height||0
 let image=rawBase64
 if(typeof createImageBitmap==='function'){
  const blob=await (await fetch(url)).blob()
  const bitmap=await createImageBitmap(blob)
  try{
   const scale=Math.min(1,MAX_FRAME_WIDTH/bitmap.width,MAX_FRAME_HEIGHT/bitmap.height)
   width=Math.max(1,Math.round(bitmap.width*scale))
   height=Math.max(1,Math.round(bitmap.height*scale))
   if(scale<1&&typeof OffscreenCanvas!=='undefined'){
    const canvas=new OffscreenCanvas(width,height)
    const ctx=canvas.getContext('2d')
    if(ctx){
     ctx.drawImage(bitmap,0,0,width,height)
     const resized=await canvas.convertToBlob({type:'image/jpeg',quality:0.48})
     image=bytesToBase64(new Uint8Array(await resized.arrayBuffer()))
    }
   }else{
    width=bitmap.width
    height=bitmap.height
   }
  }finally{
   bitmap.close()
  }
 }
 const mid=Math.floor(image.length/2)
 const sample=`${width}x${height}:${image.length}:${image.slice(0,2048)}:${image.slice(mid,mid+2048)}:${image.slice(-2048)}`
 const hash=await digest(sample)
 signal.throwIfAborted()
 return {captureID:crypto.randomUUID(),width,height,hash,image}
}

export async function captureRegionFrame(
 p:Settings,
 signal:AbortSignal,
 rect:{x:number,y:number,width:number,height:number},
 allowAutopilot=true
){
 const full=await frame(p,signal,allowAutopilot)
 if(typeof createImageBitmap!=='function'||typeof OffscreenCanvas==='undefined'){
  return full
 }
 const bin=atob(full.image)
 const bytes=new Uint8Array(bin.length)
 for(let i=0;i<bin.length;i++)bytes[i]=bin.charCodeAt(i)
 const blob=new Blob([bytes],{type:'image/jpeg'})
 const bitmap=await createImageBitmap(blob)
 try{
  const t=await check(p,p.tab)
  const scaleX=t.width?bitmap.width/t.width:1
  const scaleY=t.height?bitmap.height/t.height:1
  const pad=24
  const sx=Math.max(0,Math.floor((rect.x-pad)*scaleX))
  const sy=Math.max(0,Math.floor((rect.y-pad)*scaleY))
  const sw=Math.max(1,Math.min(bitmap.width-sx,Math.ceil((rect.width+pad*2)*scaleX)))
  const sh=Math.max(1,Math.min(bitmap.height-sy,Math.ceil((rect.height+pad*2)*scaleY)))
  const canvas=new OffscreenCanvas(sw,sh)
  const ctx=canvas.getContext('2d')
  if(!ctx)return full
  ctx.drawImage(bitmap,sx,sy,sw,sh,0,0,sw,sh)
  const cropped=await canvas.convertToBlob({type:'image/jpeg',quality:0.72})
  const image=bytesToBase64(new Uint8Array(await cropped.arrayBuffer()))
  const hash=await digest(`${sw}x${sh}:${image.length}:${image.slice(0,2048)}`)
  return {captureID:crypto.randomUUID(),width:sw,height:sh,hash,image}
 }finally{
  bitmap.close()
 }
}

export async function digest(v:string){
 return Array.from(new Uint8Array(await crypto.subtle.digest('SHA-256',new TextEncoder().encode(v))).slice(0,16),x=>x.toString(16).padStart(2,'0')).join('')
}
