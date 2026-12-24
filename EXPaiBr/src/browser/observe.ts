import {allowed,site,BrowserActionError,type Settings,type Step,type Evidence,type BrowserErrorCode} from './schema.ts'
import {check} from '../permissions/access'

export async function dom(p:Settings,action:Step,run:string,signal:AbortSignal,id?:string,approved=false):Promise<Evidence>{
 const tab=p.tab,t=await check(p,tab)
 signal.throwIfAborted()
 if(!id)await chrome.scripting.executeScript({target:{tabId:tab},files:['content.js']})
 signal.throwIfAborted()
 const stop=()=>void chrome.tabs.sendMessage(tab,{kind:'stop',run}).catch(()=>{})
 signal.addEventListener('abort',stop)
 try{
  const res=await chrome.tabs.sendMessage(tab,{kind:'dom',origin:site(t.url),run,id,action,approved,overlay:p.overlay},{frameId:0})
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

export function transition(tab:number,signal:AbortSignal,trigger:()=>Promise<unknown>,expected?:string){
 signal.throwIfAborted()
 const started=Date.now()
 return new Promise<number>((resolve,reject)=>{
  let settled=false
  const finish=(error?:string)=>{
   if(settled)return
   settled=true
   clearTimeout(timer)
   chrome.tabs.onUpdated.removeListener(updated)
   chrome.webNavigation.onCompleted.removeListener(done)
   chrome.webNavigation.onHistoryStateUpdated.removeListener(historyUpdated)
   signal.removeEventListener('abort',stop)
   if(error)reject(Error(error))
   else resolve(Date.now()-started)
  }
  const stop=()=>finish('Navigation stopped')
  const timer=setTimeout(()=>finish('Page load not verified. Check the requested route.'),15000)
  const wantOrigin=expected?site(expected):''
  const wantNorm=expected?normalizedURL(expected):''
  const matches=(url?:string)=>{
   if(!expected)return true
   if(!url)return false
   const norm=normalizedURL(url)
   if(norm===wantNorm)return true
   // Allow same-origin redirects from root (e.g. netflix.com -> netflix.com/browse) or Wikipedia canonical path.
   return !!wantOrigin&&site(url)===wantOrigin&&(wantNorm===wantOrigin||norm.startsWith(wantNorm+'/'))
  }
  const updated=(id:number,d:chrome.tabs.OnUpdatedInfo,t:chrome.tabs.Tab)=>{
   if(id===tab&&d.status==='complete'&&matches(t.url))finish()
  }
  const done=(d:{tabId:number,frameId:number,url:string})=>{
   if(d.tabId===tab&&!d.frameId&&matches(d.url))finish()
  }
  const historyUpdated=(d:{tabId:number,frameId:number,url:string})=>{
   if(d.tabId===tab&&!d.frameId&&matches(d.url))finish()
  }
  chrome.tabs.onUpdated.addListener(updated)
  chrome.webNavigation.onCompleted.addListener(done)
  chrome.webNavigation.onHistoryStateUpdated.addListener(historyUpdated)
  signal.addEventListener('abort',stop)
  void trigger().catch(()=>finish('Browser refused navigation'))
 })
}

let at=0
export async function frame(p:Settings,signal:AbortSignal){
 const tab=p.tab,t=await check(p,tab)
 if(!t.active||p.capture==='Off'||Date.now()-at<650)throw Error('Select the authorized tab, enable capture and retry.')
 const safe=async()=>{
  const [res]=await chrome.scripting.executeScript({target:{tabId:tab},func:()=>!document.querySelector('iframe, input[type=password],input[autocomplete^=cc-],textarea,[contenteditable]')&&!Array.from(document.querySelectorAll('input')).some(e=>e.type!=='hidden'&&e.value.length>0)})
  const current=await chrome.tabs.get(tab)
  signal.throwIfAborted()
  if(!res.result||!current.active||current.url!==t.url||!allowed(p,tab,current.url||''))throw Error('Capture blocked on private or changed page')
 }
 await safe();at=Date.now()
 const url=await chrome.tabs.captureVisibleTab(t.windowId,{format:'jpeg',quality:60})
 await safe()
 const blob=await (await fetch(url)).blob(),bitmap=await createImageBitmap(blob)
 const width=bitmap.width,height=bitmap.height;bitmap.close()
 const hash=await digest(url)
 signal.throwIfAborted()
 return {captureID:crypto.randomUUID(),width,height,hash,image:url.split(',')[1]}
}

export async function digest(v:string){
 return Array.from(new Uint8Array(await crypto.subtle.digest('SHA-256',new TextEncoder().encode(v))).slice(0,16),x=>x.toString(16).padStart(2,'0')).join('')
}
