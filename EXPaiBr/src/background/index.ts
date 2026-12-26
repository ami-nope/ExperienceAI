import {z} from 'zod'
import {arm,check,list,hasBroadPermission,resolveTargetTab,active,describeTabStatus,findAuthorizedTabByTarget} from '../permissions/access'
import {clean,defaults,plan,site,allowed,danger,BrowserActionError,type Step,type Phase,type Control,type Evidence} from '../browser/schema.ts'
import {ask,send,connect,ping,probeCapabilities,type Request} from '../bridge/native'
import {endOverlay,dom,transition,dispatchNavigationSafe,snapshotDocument,frame,captureRegionFrame,digest} from '../browser/observe'
import {ExecutionQueues,TabObservationCache,classifyLane} from './queues'
import {parse,enforce} from '../intelligence/plan'
import {matchingTitles} from '../intelligence/media'
import {initial} from './state'
import {Workflow} from '../intelligence/workflows'

const s=initial(),p=s.p
let restored=false
let appAuthorized=true

const ready=(async()=>{
 const [local,session]=await Promise.all([
  chrome.storage.local.get(['settings','appAuthorized']),
  chrome.storage.session.get(['checkpoint','history'])
 ])
 if(typeof local.appAuthorized==='boolean')appAuthorized=local.appAuthorized
 if(local.settings)Object.assign(p,local.settings)
 // Reconcile persisted Autopilot state with actual Chrome host permissions and ExperienceAI app authorization.
 const broadOK=await hasBroadPermission()
 p.autopilotGranted=broadOK
 if(broadOK&&appAuthorized){
  p.armed=true
  p.mode='Browser Autopilot'
  s.error=''
 }else if(p.mode==='Browser Autopilot'&&!broadOK){
  p.armed=false
  p.mode='Restricted'
  s.error='Broad HTTP/HTTPS permission is missing. Reload EXPaiBr to apply host permissions.'
 }else if(!appAuthorized){
  p.armed=false
 }
 if(Array.isArray(session.history))s.history=session.history
 if(session.checkpoint&&p.armed){
  Object.assign(s,session.checkpoint,{phase:'Partially completed',error:'Worker restarted. Inspect the last verified step. Type "resume checkpoint" to retry remaining steps.'})
  restored=s.index<s.steps.length
 }
 await refreshCurrentTabStatus()
})()

async function applyAppAuthorization(authorized:boolean){
 appAuthorized=authorized
 void chrome.storage.local.set({appAuthorized})
 if(authorized){
  const broadOK=await hasBroadPermission()
  p.autopilotGranted=broadOK
  if(broadOK){
   p.armed=true
   p.mode='Browser Autopilot'
   s.error=''
   save()
  }
 }else{
  stop(true)
  p.armed=false
  save()
 }
}

async function refreshCurrentTabStatus(){
 try{
  const tab=await active()
  s.currentTabOrigin=tab&&!tab.incognito?site(tab.url||''):''
  s.currentTabStatus=describeTabStatus(p,tab)
  if(tab?.title&&p.armed&&allowed(p,tab.id!,tab.url||'',tab.incognito))s.title=clean(tab.title)
 }catch{
  s.currentTabStatus='Unknown'
 }
}

const update=()=>{void chrome.runtime.sendMessage({kind:'update',state:s}).catch(()=>{})}
function save(){
 void chrome.storage.local.set({settings:{...p}})
 void refreshCurrentTabStatus().then(()=>update())
 ping()
}

let task:AbortController|undefined,run='',remote='',generation=0,confirmAction:(()=>void)|undefined,resume:(()=>void)|undefined
const queues=new ExecutionQueues(6)
const lastObservationByTab=new TabObservationCache<Evidence>()
let activeRemoteMutations=0
let openTabKeySeq=-1
const tabNavGenerations=new Map<number,number>()
const agentCreatedTabs=new Set<number>()
function getTabNavGen(tabId:number){return tabNavGenerations.get(tabId)??1}
function bumpTabNavGen(tabId:number){tabNavGenerations.set(tabId,getTabNavGen(tabId)+1)}
function recordObservedEvidence(tabId:number,ev:Evidence|undefined){
 if(!ev?.observationId)return
 const isPrimary=!p.tab||tabId===p.tab
 lastObservationByTab.record(tabId,ev,isPrimary)
 if(isPrimary)lastRemoteObservation=ev
}

function phase(value:Phase){
 s.phase=value
 if(s.events.at(-1)!==value)s.events.push(value)
 s.elapsed=Date.now()-s.started
 send('state',{phase:value,mode:p.mode,connected:true,armed:p.armed,autopilot:p.armed&&p.mode==='Browser Autopilot'&&p.autopilotGranted,running:s.running,run,url:p.origin||undefined})
 update()
}

function stop(disarm=false){
 queues.cancelAll()
 task?.abort()
 if(!task&&parentTask)endTask()
 restored=false
 void chrome.storage.session.remove('checkpoint')
 if(disarm){
  Object.assign(p,{armed:false,tab:0,origin:''})
  s.observed=undefined;s.title='';s.result=''
  save()
 }
}

function waitForUser(label:string,signal:AbortSignal){
 signal.throwIfAborted()
 s.approval=label;phase('Waiting for user')
 return new Promise<void>((resolve,reject)=>{
  const abort=()=>done('Stopped')
  const done=(error?:string)=>{
   clearTimeout(timer)
   signal.removeEventListener('abort',abort)
   s.approval='';confirmAction=undefined
   error?reject(Error(error)):resolve()
  }
  const timer=setTimeout(()=>done('Confirmation expired. Review the page and retry.'),remote?15000:60000)
  confirmAction=()=>done()
  signal.addEventListener('abort',abort)
 })
}

async function boundary(signal:AbortSignal){
 signal.throwIfAborted()
 if(s.phase==='Paused')await new Promise<void>((resolve,reject)=>{
  const cancel=()=>reject(Error('Cancelled'))
  signal.addEventListener('abort',cancel)
  resume=()=>{signal.removeEventListener('abort',cancel);resolve()}
 })
 signal.throwIfAborted()
}

let calls=0
async function assist(mode:string,signal:AbortSignal,choices:Control[]=[],extra:object={}){
 if(!p.share)throw Error('Enable "Share commands & labels with AI" in Permissions to use server assistance.')
 if(!s.connected)throw Error('ExperienceAI desktop client is disconnected. Start ExperienceAI and click Reconnect.')
 if(!s.vpsConnected)throw Error('ExperienceAI Windows client is not connected to the VPS.')
 if(!s.vpsProtocolCompatible)throw Error(s.serverDiagnostic||'VPS is running an older server version. Deploy the updated Go server.')
 if(!s.serverAssistance)throw Error(s.serverDiagnostic||'Server assistance is unavailable. Check provider API keys on the VPS.')
 if(++calls>4)throw Error('Budget exhausted')
 phase(mode==='plan'?'Thinking':'Recovering')
 const a=await ask({mode,run,objective:s.objective,choices:choices.slice(0,12).map(c=>c.role+' '+c.name),...extra},signal)
 await boundary(signal)
 s.provider=a.provider||'ExperienceAI'
 s.usage.push({provider:s.provider,ms:a.ms,tokens:a.tokens,cost:a.cost})
 return a
}

let lastFrame='',lastSignature='',workflow=new Workflow()
async function capture(signal:AbortSignal,vision=false){
 await boundary(signal)
 const f=await frame(p,signal)
 await boundary(signal)
 if(f.hash===lastFrame){s.result='Unchanged frame · skipped';return}
 lastFrame=f.hash;s.frames++
 s.result='Captured '+f.width+' × '+f.height+' · '+f.captureID
 if(vision){
  if(f.image.length>600000)throw Error('Frame too large. Reduce the window size.')
  const answer=await assist('vision',signal,[],f)
  if(!answer.text)throw Error('No visual evidence')
  s.result=answer.text
 }
}

async function attachDocumentIdentity(ev:Evidence,tabId:number,gen:number){
 ev.tabId=tabId
 try{
  const snap=await snapshotDocument(tabId,gen)
  if(snap.documentId)ev.documentId=snap.documentId
  ev.generation=gen
  if(ev.world){
   ev.world.tabId=tabId
   if(snap.windowId)ev.world.windowId=snap.windowId
   if(snap.documentId)ev.world.documentId=snap.documentId
   ev.world.generation=gen
  }
 }catch{}
 return ev
}

async function observe(a:Step,signal:AbortSignal,id?:string,approved=false,waitMs?:number){
 const evidence=await dom(p,a,run,signal,id,approved,waitMs)
 await boundary(signal)
 if(p.tab)await attachDocumentIdentity(evidence,p.tab,generation)
 recordObservedEvidence(p.tab||evidence.tabId||0,evidence)
 s.observed=evidence;s.title=evidence.title
 if(evidence.text)s.result=evidence.text
 return evidence
}

function isAutopilot(){
 return p.armed&&p.mode==='Browser Autopilot'&&p.autopilotGranted
}

function isPastProfileChooser(ev:Evidence){
 if(ev.dialogs>0)return false
 const lowerText=(ev.text||'').toLowerCase()
 const lowerTitle=(ev.title||'').toLowerCase()
 if(lowerText.includes("who's watching")||lowerText.includes('manage profiles')||lowerTitle.includes("who's watching"))return false
 try{
  const path=new URL(ev.url).pathname.toLowerCase()
  if(/\/(browse|title|search|watch|latest)\b/.test(path))return true
 }catch{}
 return ev.controls.some(c=>/^(search|searchbox)$/.test(c.role)||/^search$/i.test(c.name))
}

function sameControl(a:Control,b:Control){
 return !a.ambiguous&&!b.ambiguous&&a.name===b.name&&a.role===b.role&&a.link===b.link&&a.group===b.group&&a.kind===b.kind&&a.layer===b.layer&&a.region===b.region
}
function sameContext(a:Evidence,b:Evidence){
 return !!b.observationId&&b.observationId!==a.observationId&&a.tabId===b.tabId&&a.url===b.url&&
  !!a.documentId&&a.documentId===b.documentId&&a.activeProfile===b.activeProfile&&a.observedQuery===b.observedQuery
}

// Only stale_observation proves dispatch never happened. Rebind an exact,
// unique semantic control within the same document and search context once.
async function dispatchObserved(a:Step,signal:AbortSignal,id:string|undefined,approved:boolean,obs?:string,prior?:Evidence,control?:Control){
 const elIdentity=mElementIdentity||control?.elementIdentity
 const navGen=mNavGeneration??(p.tab?getTabNavGen(p.tab):undefined)
 const send=(elementId?:string,observationId?:string)=>dispatchNavigationSafe(p,
  elementId&&'elementId'in a?{...a,elementId}:a,run,signal,elementId,approved,++generation,observationId,elIdentity,navGen)
 try{
  return await send(id,obs)
 }catch(err){
  if(!(err instanceof BrowserActionError)||err.code!=='stale_observation'||!control||!prior||
     prior.observationId!==obs||prior.tabId!==p.tab||!['click','hover','focus','expand'].includes(a.op)||danger.test(control.name))throw err
  await boundary(signal);phase('Recovering')
  const fresh=await observe({op:'wait_condition',condition:'control_appears',target:control.name,timeoutMs:2200},signal)
  const matches=fresh.controls.filter(c=>sameControl(control,c))
  if(!sameContext(prior,fresh)||matches.length!==1)throw err
  await boundary(signal);phase('Executing')
  return send(matches[0].id,fresh.observationId)
 }
}

async function focusTabWindow(tabId:number){
 try{
  const updated=await chrome.tabs.update(tabId,{active:true})
  if(updated?.windowId!=null)await chrome.windows.update(updated.windowId,{focused:true})
 }catch{}
}

async function execute(a:Step,signal:AbortSignal){
 if(a.op==='tabs'){
  const tabs=await list(p)
  s.observed={controls:[],text:tabs.map(t=>t.id+' · '+t.title+' '+t.origin).join('\n'),url:p.origin,title:s.title,tabs,tabId:p.tab||undefined,readyMs:0,queryMs:0,actionMs:0,verifyMs:0,loading:false,dialogs:0}
  s.result=s.observed.text||'No authorized tabs open.'
  return
 }
 if(a.op==='read_tab'){
  const targetTab=await check(p,a.tab);signal.throwIfAborted()
  const subOp=a.mode==='extract'?'extract_structured':a.mode==='text'?'read':'observe'
  const tempSettings={...p,tab:a.tab,origin:site(targetTab.url)}
  const ev=await dom(tempSettings,{op:subOp},run,signal)
  await boundary(signal)
  await attachDocumentIdentity(ev,a.tab,generation)
  s.observed=ev
  s.result=ev.text||ev.title||('Read tab '+a.tab)
  return
 }
 if(a.op==='close_tab'){
  if(!agentCreatedTabs.has(a.tab))throw new BrowserActionError('permission_denied','Refused to close a tab not created by the agent.')
  await chrome.tabs.remove(a.tab)
  agentCreatedTabs.delete(a.tab)
  if((await chrome.tabs.query({})).some(x=>x.id===a.tab))throw new BrowserActionError('action_verification_failed','Temporary tab still open')
  s.observed={controls:[],text:'Closed temporary tab '+a.tab,url:p.origin,title:s.title,tabId:p.tab||undefined,readyMs:0,queryMs:0,actionMs:0,verifyMs:0,loading:false,dialogs:0}
  s.result='Closed temporary tab '+a.tab
  return
 }
 if(a.op==='switch'){
  let destId=0
  if('tab' in a){
   destId=a.tab
  }else{
   const matched=await findAuthorizedTabByTarget(p,a.target)
   if(!matched?.id)throw new BrowserActionError('target_tab_unavailable','No authorized tab matched "'+a.target+'".')
   destId=matched.id
  }
  const dest=await check(p,destId);signal.throwIfAborted()
  await chrome.tabs.update(destId,{active:true})
  if(!(await check(p,destId)).active)throw new BrowserActionError('action_verification_failed','Tab switch not verified')
  await focusTabWindow(destId)
  p.tab=destId;p.origin=site(dest.url);save()
  s.observed={controls:[],text:clean(dest.title||''),url:p.origin,title:clean(dest.title||''),tabId:destId,readyMs:0,queryMs:0,actionMs:0,verifyMs:0,loading:false,dialogs:0}
  s.result='Switched to '+(clean(dest.title||'')||p.origin)
  return
 }
 if(a.op==='navigate'){
  if(p.mode!=='Browser Autopilot'&&!allowed(p,p.tab,a.url))throw new BrowserActionError('permission_denied','Destination outside authorized origins')
  if(p.mode==='Browser Autopilot'&&!p.autopilotGranted)throw new BrowserActionError('browser_authorization_missing','Browser Autopilot host permission is not granted')
  const existing=await findAuthorizedTabByTarget(p,a.url)
  if(existing?.id){
   const targetOrigin=site(a.url)
   p.tab=existing.id;p.origin=site(existing.url)||targetOrigin;save()
   const normPath=(raw?:string)=>{try{const u=new URL(raw||'');return u.origin+u.pathname.replace(/\/+$/,'')+u.search}catch{return ''}}
   if(site(existing.url)===targetOrigin&&existing.status!=='loading'&&normPath(existing.url)===normPath(a.url)){
    await focusTabWindow(existing.id)
    const ev=await observe({op:'status'},signal)
    ev.tabId=existing.id
    ev.alreadyCompleted=true
    s.result=ev.title+' · '+ev.url
    return
   }
  }
 }
 const allowCreate=a.op==='open'||a.op==='navigate'
 const t=await resolveTargetTab(p,allowCreate,a.op==='navigate')
 const tab=t.id!
 await boundary(signal)
 s.provider='Native DOM'
 if(a.op==='close'){
  await waitForUser('Close '+p.origin+'?',signal)
  await check(p,tab);signal.throwIfAborted()
  await chrome.tabs.remove(tab)
  if((await chrome.tabs.query({})).some(x=>x.id===tab))throw new BrowserActionError('action_verification_failed','Tab still open')
  s.observed=undefined;s.title=''
  if(!isAutopilot())p.armed=false
  p.tab=0;p.origin=''
  save();s.result='Tab closed';return
 }else if(a.op==='open'||a.op==='navigate'||a.op==='back'||a.op==='forward'||a.op==='reload'){
  if('url'in a&&p.mode!=='Browser Autopilot'&&!allowed(p,tab,a.url))throw new BrowserActionError('permission_denied','Destination outside authorized origins')
  if('url'in a&&p.mode==='Browser Autopilot'&&!p.autopilotGranted)throw new BrowserActionError('browser_authorization_missing','Browser Autopilot host permission is not granted')
  let navigating=tab
  if(a.op==='open'){
   if(p.mode==='Restricted')throw new BrowserActionError('permission_denied','Opening another tab needs Trusted sites or Browser Autopilot access')
   const created=await chrome.tabs.create({active:false,url:'about:blank'})
   navigating=created.id!
   agentCreatedTabs.add(navigating)
  }
  phase('Waiting for page')
  let transitionMs=0
  let navBlocker:string|undefined
  const navStart=Date.now()
  try{
   transitionMs=await transition(navigating,signal,async()=>{
    if('url'in a)return chrome.tabs.update(navigating,{url:a.url})
    if(a.op==='reload')return chrome.tabs.reload(tab)
    // Use history.back()/forward() on authorized pages so Chromium's History Manipulation
    // Intervention does not skip script-initiated workflow entries (e.g. search -> article).
    // Falls back to chrome.tabs.goBack/goForward if script injection is unavailable.
    const dir:'back'|'forward'=a.op==='back'?'back':'forward'
    try{
     return await chrome.scripting.executeScript({target:{tabId:tab},func:(d:'back'|'forward')=>{d==='back'?history.back():history.forward()},args:[dir]})
    }catch{
     return dir==='back'?chrome.tabs.goBack(tab):chrome.tabs.goForward(tab)
    }
   },'url' in a?a.url:undefined,(a.op==='back'||a.op==='forward'||(a.op==='navigate'&&t.url!==a.url))?t.url:undefined)
  }catch(navErr){
   signal.throwIfAborted()
   const errMsg=(navErr as Error)?.message||''
   if(/Browser refused navigation|History navigation left authorized/i.test(errMsg))throw navErr
   // Reconcile the destination tab instead of discarding evidence when readiness times out.
   const destCheck=await check(p,navigating).catch(()=>undefined)
   const destOrigin=destCheck?.url?site(destCheck.url):''
   const reachedWeb=!!destOrigin&&((!('url'in a))||destOrigin===site(a.url)||destCheck?.url!==t.url)
   if(!reachedWeb){
    throw new BrowserActionError('page_loading',errMsg||'Page load not verified. Check the requested route.')
   }
   transitionMs=Date.now()-navStart
   navBlocker='navigation_readiness_timeout'
  }
  const dest=await check(p,navigating)
  if(['back','forward'].includes(a.op)&&t.url===dest.url)throw new BrowserActionError('action_verification_failed','History navigation did not change the URL')
  signal.throwIfAborted()
  // Keep original primary tab intact when opening background research tabs.
  const ev=a.op==='open'
   ?await dom({...p,tab:navigating,origin:site(dest.url)},{op:'observe'},run,signal)
   :await (async()=>{p.tab=navigating;p.origin=site(dest.url);save();await focusTabWindow(navigating);return observe({op:'status'},signal)})()
  ev.transitionMs=transitionMs
  await attachDocumentIdentity(ev,navigating,generation)
  if(navBlocker&&dest.status==='loading'){
   ev.readinessBlocker=navBlocker
   if(ev.world)ev.world.readinessBlocker=navBlocker
  }
  s.observed=ev
  if(a.op!=='open')s.title=ev.title
  s.result=ev.title+' · '+ev.url
  return
 }else if(a.op==='snapshot'){
  await waitForUser('Capture the visible tab locally?',signal)
  await capture(signal);return
 }else if(a.op==='capture_tab'){
  if(!t.active)await focusTabWindow(tab)
  const f=await frame(p,signal,isAutopilot())
  await boundary(signal)
  const changed=f.hash!==lastFrame
  lastFrame=f.hash
  s.frames++
  s.observed={controls:[],text:'Captured scoped browser tab frame.',url:p.origin,title:s.title,tabId:tab,frame:f,changed,readyMs:0,queryMs:0,actionMs:0,verifyMs:0,loading:false,dialogs:0}
  s.result='Captured '+f.width+' × '+f.height+' · '+f.captureID+(changed?'':' (unchanged)')
  return
 }
 phase('Observing')
 if(a.op==='wait')phase('Waiting for page')
 if(a.op==='open_result'){
  let evidence=s.observed
  if(!evidence||evidence.tabId!==tab||evidence.observedQuery&&evidence.observedQuery.toLowerCase()!==a.target.toLowerCase())
   throw new BrowserActionError('action_verification_failed','Search context changed. Check the results.')
  let matches=matchingTitles(a.target,evidence.controls)
  if(!matches.length){
   evidence=await observe({op:'wait_condition',condition:'control_appears',target:a.target,timeoutMs:2800},signal)
   matches=matchingTitles(a.target,evidence.controls)
  }
  if(matches.length!==1)throw new BrowserActionError('dom_element_not_found','Select a unique matching title in the tab.')
  const target=matches[0]
  if(target.ambiguous)throw new BrowserActionError('dom_element_not_found','Multiple titles share this label.')
  if(!isAutopilot())await waitForUser('Open '+target.name+'?',signal)
  await boundary(signal);phase('Executing')
  const click=(card:Control,obs?:string)=>dispatchNavigationSafe(p,{op:'click',target:card.name},run,signal,card.id,true,++generation,obs)
  let nav
  try{
   nav=await click(target,evidence.observationId)
  }catch(error){
   if(!(error instanceof BrowserActionError)||error.code!=='stale_observation')throw error
   await boundary(signal);phase('Recovering')
   const fresh=await observe({op:'wait_condition',condition:'control_appears',target:target.name,timeoutMs:2500},signal)
   const next=matchingTitles(target.name,fresh.controls)
   if(p.tab!==tab||!sameContext(evidence,fresh)||
      fresh.observedQuery&&fresh.observedQuery.toLowerCase()!==a.target.toLowerCase()||
      next.length!==1||!sameControl(target,next[0]))
    throw new BrowserActionError('stale_observation','Search result changed. Select the intended title in the tab.')
   await boundary(signal);phase('Executing')
   nav=await click(next[0],fresh.observationId)
  }
  await boundary(signal)
  if(site(nav.evidence.url)!==site(evidence.url))throw new BrowserActionError('permission_denied','Title opened on another origin.')
  if(!nav.evidence.playback?.advancing){
   phase('Waiting for page')
   nav.evidence=await observe({op:'wait_condition',condition:'media_ready',target:target.name,timeoutMs:4200},signal)
   const next=s.steps[s.index+1]
   if(next?.op==='play_media')next.detailsTitle=target.name
  }
  s.observed=nav.evidence;s.title=nav.evidence.title;s.result='Opened '+target.name
  return
 }
 if(a.op==='search'||a.op==='find_in_page'){
  await focusTabWindow(tab)
 }
 if(a.op==='select_profile'){
  await focusTabWindow(tab)
  const needle=a.target.toLowerCase()
  const positional=needle==='leftmost'||needle==='any'
  const eligible=(c:Control)=>c.kind==='profile'&&c.region!=='chrome'&&!c.state?.disabled&&!danger.test(c.name)&&
   !/\b(?:manage|add|create|locked|pin|account|settings|switch|transfer|sign out|log out)\b/i.test(c.name)
  const matchProfile=(controls:Control[])=>{
   const profiles=controls.filter(c=>eligible(c)&&(!positional||!!c.profilePosition))
   if(positional){
    if(needle==='leftmost'){
     const top=Math.min(...profiles.map(c=>c.profilePosition?.y??Infinity))
     return profiles.filter(c=>c.profilePosition&&c.profilePosition.y<=top+12)
      .sort((a,b)=>a.profilePosition!.x-b.profilePosition!.x).slice(0,1)
    }
    return profiles.slice(0,1)
   }
   const match=(c:Control)=>c.name.toLowerCase().replace(/^profile\s*[:\-]?\s+|\s+profile$/g,'')===needle
   const exact=profiles.filter(match)
   return exact.length?exact:controls.filter(c=>!danger.test(c.name)&&c.name.toLowerCase()===needle)
  }
  let pre=await observe({op:'controls'},signal)
  if(pre.activeProfile&&isPastProfileChooser(pre)){
   if(!positional&&pre.activeProfile.toLowerCase()===needle||needle==='any'){
    pre.alreadyCompleted=true;pre.tabId=tab;s.result='Using active profile';return
   }
   if(!pre.controls.some(c=>/switch profile/i.test(c.name)))throw new BrowserActionError('action_verification_failed','Active profile is "'+pre.activeProfile+'", not "'+a.target+'".')
  }
  let options=matchProfile(pre.controls)
  if(!options.length){
   try{
    pre=await observe(positional?{op:'wait_condition',condition:'profile_list',timeoutMs:2500}:{op:'wait',target:a.target},signal,undefined,false,2500)
    options=matchProfile(pre.controls)
   }catch(waitErr){
    signal.throwIfAborted()
    if(!(waitErr instanceof BrowserActionError)||waitErr.code!=='dom_element_not_found')throw waitErr
   }
  }
  if(!options.length){
   const status=await observe({op:'status'},signal)
   const activeName=(status.activeProfile||'').trim()
   if(!positional&&activeName&&activeName.toLowerCase()===needle){
    status.alreadyCompleted=true
    status.tabId=tab
    s.observed=status
    s.result='Profile '+activeName+' is already active.'
    return
   }
   // If we are on a browse page without seeing the requested profile, try opening a visible account/profile switcher.
   const switcher=status.controls.find(c=>/(account|profile|switch)/i.test(c.name)&&!/(sign out|log out|help|manage profiles)/i.test(c.name))
   if(switcher){
    await boundary(signal);phase('Executing')
    let swRes:{evidence:Evidence}|undefined
    try{
     swRes=await dispatchNavigationSafe(p,{op:'click',target:switcher.name},run,signal,switcher.id,isAutopilot(),++generation)
    }catch(swErr){
     signal.throwIfAborted()
     if(swErr instanceof BrowserActionError&&swErr.code==='action_outcome_unknown')throw swErr
     if(activeName){
      throw new BrowserActionError('action_verification_failed','Active profile is "'+activeName+'", not "'+a.target+'".')
     }
     throw swErr
    }
    await boundary(signal)
    pre=swRes.evidence
    options=matchProfile(pre.controls)
    if(!options.length){
     if(activeName){
      throw new BrowserActionError('action_verification_failed','Active profile is "'+activeName+'", not "'+a.target+'".')
     }
     throw new BrowserActionError('dom_element_not_found','Profile "'+a.target+'" was not found after opening the profile menu.')
    }
   }else{
    if(activeName){
     throw new BrowserActionError('action_verification_failed','Active profile is "'+activeName+'", not "'+a.target+'".')
    }
    if(isPastProfileChooser(status)){
     throw new BrowserActionError('action_verification_failed','On browse page, but could not verify active profile "'+a.target+'".')
    }
    throw new BrowserActionError('dom_element_not_found','Profile "'+a.target+'" was not found on the current page.')
   }
  }
  let target=options[0]
  if(options.length>1){
   if(options.length>12)throw new BrowserActionError('action_verification_failed','Too many matching profile controls.')
   const choice=await assist('choose',signal,options,{url:pre.url,title:pre.title})
   target=options[choice.index??-1]
  }
  if(!target||target.ambiguous)throw new BrowserActionError('dom_element_not_found','Choose a unique profile in the tab.')
  const expected=target.name.replace(/^profile\s*[:\-]?\s+|\s+profile$/ig,'').trim()
  if(!isAutopilot())await waitForUser('Select profile '+target.name+'?',signal)
  await boundary(signal);phase('Executing')
  const clickStep:Step={op:'click',target:target.name,profile:expected}
  const select=(control:Control,ev:Evidence)=>dispatchNavigationSafe(p,clickStep,run,signal,control.id,true,++generation,ev.observationId)
  let navRes
  try{
   navRes=await select(target,pre)
  }catch(error){
   if(!(error instanceof BrowserActionError)||error.code!=='stale_observation')throw error
   await boundary(signal);phase('Recovering')
   const fresh=await observe({op:'controls'},signal)
   const next=matchProfile(fresh.controls)
   if(fresh.tabId===pre.tabId&&site(fresh.url)===site(pre.url)&&fresh.activeProfile?.toLowerCase()===expected.toLowerCase()&&isPastProfileChooser(fresh)){
    fresh.outcomeSummary='Verified selected profile';fresh.alreadyCompleted=true;s.result='Verified active profile';return
   }
   if(next.length!==1||!sameControl(target,next[0])||!sameContext(pre,fresh))throw error
   await boundary(signal);phase('Executing')
   navRes=await select(next[0],fresh)
  }
  await boundary(signal)
  let after=navRes.evidence
  if(site(after.url)!==site(pre.url))throw new BrowserActionError('permission_denied','Profile changed origin.')
  if(!after.activeProfile||!after.controls.some(c=>c.kind==='search_input'||c.kind==='search_trigger')){
   try{
    after=await observe({op:'wait_condition',condition:'profile_ready',timeoutMs:after.activeProfile?900:4200},signal)
   }catch(err){
    signal.throwIfAborted()
    if(!(err instanceof BrowserActionError)||err.code!=='action_verification_failed')throw err
    after=await observe({op:'controls'},signal)
   }
  }
  if(site(after.url)!==site(pre.url)||!after.activeProfile||after.activeProfile.toLowerCase()!==expected.toLowerCase()){
   throw new BrowserActionError('action_verification_failed','Could not verify the requested active profile.')
  }
  after.outcomeSummary='Verified selected profile'
  if(after.url&&site(after.url)&&site(after.url)!==p.origin){p.origin=site(after.url);save()}
  s.observed=after;s.title=after.title;after.tabId=tab;after.transitionMs=navRes.transitionMs
  s.result='Selected profile '+(after.activeProfile||target.name)+(after.title?' ('+after.title+')':'')
  return
 }
 if(a.op==='search'&&isAutopilot()){
  // In Autopilot mode, let content.ts run MutationObserver-driven search discovery
  // (waiting for hydration and activating icon-only expandable search triggers) in one safe step.
  await boundary(signal);phase('Executing')
  const navRes=await dispatchNavigationSafe(p,a,run,signal,undefined,true,++generation)
  await boundary(signal)
  const after=navRes.evidence
  after.documentId=navRes.documentId;after.generation=generation
  const destOrigin=site(after.url)
  if(destOrigin&&destOrigin!==p.origin){p.origin=destOrigin;save()}
  s.observed=after;s.title=after.title
  after.tabId=tab
  after.transitionMs=navRes.transitionMs
  s.result='Verified search · '+a.value+(after.title?' ('+after.title+')':'')
  if(p.capture==='Change-gated'){
   const next=await digest(after.url+after.controls.map(c=>c.name).join('|'))
   if(next!==lastSignature){lastSignature=next;try{await capture(signal)}catch(e){s.events.push(String(e))}}
  }
  return
 }
 if(('elementId'in a&&a.elementId)||('group'in a&&a.group&&['click','expand','focus','hover','inspect','insert','select'].includes(a.op))){
  await boundary(signal);phase(a.op==='inspect'?'Observing':'Executing')
  const id='elementId'in a?a.elementId:undefined
  const prior=lastRemoteObservation
  const control=prior?.observationId===mObservationId&&prior?.tabId===tab?prior.controls.find(c=>c.id===id):undefined
  if(control?.ambiguous&&a.op==='click')throw new BrowserActionError('dom_element_not_found','Multiple controls share this label.')
  if(id&&!mObservationId)throw new BrowserActionError('stale_observation','A current observation ID is required.')
  const confirm=control&&a.op==='click'&&(danger.test(control.name)||!isAutopilot())
  if(confirm)await waitForUser('Click '+control.name+' on '+p.origin+'?',signal)
  const approved=!!confirm||isAutopilot()&&!!control&&!danger.test(control.name)
  const navRes=await dispatchObserved(a,signal,id,approved,mObservationId,prior,control)
  await boundary(signal)
  const after=navRes.evidence
  const destOrigin=site(after.url)
  if(destOrigin&&destOrigin!==p.origin){p.origin=destOrigin;save()}
  s.observed=after;s.title=after.title;after.tabId=tab;after.transitionMs=navRes.transitionMs
  if(after.world){after.world.tabId=tab;after.world.windowId=t.windowId;after.world.documentId=navRes.documentId;after.world.generation=generation}
  after.documentId=navRes.documentId;after.generation=generation
  s.result=after.outcomeSummary||('Verified '+a.op)
  return
 }
 if(a.op==='click'&&'target'in a&&a.target&&/^(?:(?:this|that)(?: button| link)?|ordinal:\d+)$/i.test(a.target)){
  const pointed=/^(this|that)( button| link)?$/i.test(a.target)
  if(pointed&&!t.active)throw new BrowserActionError('target_tab_unavailable','Point to a control on the authorized active tab.')
  await boundary(signal);phase('Executing')
  const navRes=await dispatchObserved(a,signal,undefined,isAutopilot(),undefined,undefined,undefined)
  await boundary(signal)
  const after=navRes.evidence
  const destOrigin=site(after.url)
  if(destOrigin&&destOrigin!==p.origin){p.origin=destOrigin;save()}
  s.observed=after;s.title=after.title;after.tabId=tab;after.transitionMs=navRes.transitionMs
  if(after.world){after.world.tabId=tab;after.world.windowId=t.windowId;after.world.documentId=navRes.documentId;after.world.generation=generation}
  after.documentId=navRes.documentId;after.generation=generation
  s.result=after.outcomeSummary||('Verified '+a.op)
  return
 }
 if(a.op==='insert'&&'target'in a&&a.target&&/^(this|that|focused|here)$/i.test(a.target)){
  await boundary(signal);phase('Executing')
  const navRes=await dispatchObserved(a,signal,undefined,isAutopilot(),undefined,undefined,undefined)
  await boundary(signal)
  const after=navRes.evidence
  s.observed=after;s.title=after.title;after.tabId=tab;after.transitionMs=navRes.transitionMs
  after.documentId=navRes.documentId;after.generation=generation
  s.result=after.outcomeSummary||('Verified '+a.op)
  return
 }
 if(a.op==='search'||('target'in a&&a.target&&a.op!=='wait'&&a.op!=='section'&&a.op!=='play_media'&&a.op!=='wait_condition')){
  const pointed=a.op==='click'&&/^(this|that)( button| link)?$/i.test(a.target||'')
  if(pointed&&!t.active)throw new BrowserActionError('target_tab_unavailable','Point to a control on the authorized active tab.')
  let pre=await observe({op:'controls'},signal)
  if(pointed){
   const underPointer=pre.controls.filter(c=>c.hovered)
   if(underPointer.length!==1)throw new BrowserActionError('dom_element_not_found','Point at one visible button or link, or say its name.')
   pre={...pre,controls:underPointer}
  }
  let candidates=pre.controls
  let options=pointed?candidates:a.op==='search'
   ?candidates.filter(c=>c.kind==='search_input'||/^(search|searchbox)$/.test(c.role)||(/search/i.test(c.name)&&/text|search/.test(c.role)))
   :candidates.filter(c=>c.name.toLowerCase()===a.target!.toLowerCase())
  if(a.op==='search'&&!options.length){
   // SPA pattern (e.g. Netflix): click Search toggle button to reveal the search input first.
   const toggle=candidates.find(c=>c.kind==='search_trigger'||(/^(button|link)$/.test(c.role)&&/\bsearch\b/i.test(c.name)))
   if(toggle){
    await boundary(signal);phase('Executing')
    const toggleRes=await dispatchObserved({op:'click',target:toggle.name},signal,toggle.id,isAutopilot(),pre.observationId,pre,toggle)
    await boundary(signal)
    pre=toggleRes.evidence
    pre.documentId=toggleRes.documentId
    s.observed=pre;s.title=pre.title
    candidates=pre.controls
    options=candidates.filter(c=>c.kind==='search_input'||/^(search|searchbox)$/.test(c.role)||(/search/i.test(c.name)&&/text|search/.test(c.role)))
   }
  }
  if(!options.length&&'target'in a&&a.target)options=candidates.filter(c=>c.name.toLowerCase().includes(a.target!.toLowerCase()))
  if(!options.length&&a.op==='click'&&'target'in a&&a.target){
   // One bounded MutationObserver wait for dynamically rendered controls before reporting dom_element_not_found.
   try{
    pre=await observe({op:'wait',target:a.target},signal,undefined,false,2500)
    candidates=pre.controls
    options=candidates.filter(c=>c.name.toLowerCase()===a.target!.toLowerCase())
    if(!options.length)options=candidates.filter(c=>c.name.toLowerCase().includes(a.target!.toLowerCase()))
   }catch(waitErr){
    signal.throwIfAborted()
    if(!(waitErr instanceof BrowserActionError)||waitErr.code!=='action_verification_failed')throw waitErr
   }
  }
  const hint=await workflow.choose(pre.url,candidates,options,a.op)
  let target=hint?.target||options[0]
  if(options.length>1&&!hint?.target){
   if(options.length>12)throw new BrowserActionError('action_verification_failed','Too many matches. Use a more specific name.')
   const choice=await assist('choose',signal,options,{url:pre.url,title:pre.title})
   target=options[choice.index??-1]
  }
  if(!target)throw new BrowserActionError('dom_element_not_found','No matching control found. Use "controls" to inspect visible elements.')
  if(target.ambiguous)throw new BrowserActionError('dom_element_not_found','Multiple controls have the same label. Specify a group.')
  hint?.record(target)
  const isRisky=danger.test(target.name)
  let approved=isAutopilot()&&!isRisky
  if(isRisky||(!isAutopilot()&&(remote||options.length>1||a.op==='search'||a.op==='insert'||a.op==='select'||a.op==='click'||a.op==='expand'))){
   await waitForUser(a.op+' '+target.name+('value'in a?' · '+a.value:'')+' on '+p.origin+'?',signal)
   approved=true
  }
  await boundary(signal);phase('Executing')
  const navRes=await dispatchObserved(a,signal,target.id,approved,pre.observationId,pre,pointed?undefined:target)
  await boundary(signal)
  const after=navRes.evidence
  const destOrigin=site(after.url)
  if(destOrigin&&destOrigin!==p.origin){p.origin=destOrigin;save()}
  s.observed=after;s.title=after.title
  after.tabId=tab
  after.transitionMs=navRes.transitionMs
  s.result='Verified '+a.op+' · '+target.name+(after.title?' ('+after.title+')':'')
  if(p.capture==='Change-gated'){
   const next=await digest(after.url+after.controls.map(c=>c.name).join('|'))
   if(next!==lastSignature){lastSignature=next;try{await capture(signal)}catch(e){s.events.push(String(e))}}
  }
  return
 }
 if(a.op==='play_media'){
  await focusTabWindow(tab)
  await boundary(signal);phase('Executing')
  const nav=await dispatchNavigationSafe(p,a,run,signal,undefined,isAutopilot(),++generation)
  await boundary(signal)
  if(site(nav.evidence.url)!==site(t.url))throw new BrowserActionError('permission_denied','Player opened on another origin.')
  // Full document navigation closes the old channel. Verify the new player
  // without reissuing the action that opened it.
  const ev=nav.evidence.playback?nav.evidence:await observe({op:'check_playback'},signal)
  if(!ev.playback?.playing||!ev.playback.advancing)throw new BrowserActionError('action_verification_failed','Player opened but playback is not advancing.')
  s.observed=ev;s.title=ev.title;s.result=ev.outcomeSummary||ev.text;return
 }
 if(a.op==='scroll')phase('Executing')
 const evidence=await observe(a,signal)
 evidence.tabId=tab
 if(a.op==='controls')s.result=evidence.controls.map(c=>c.role+' · '+c.name).join('\n')||'No controls found'
 if(!evidence.text&&a.op!=='controls')s.result=evidence.title+' · '+evidence.url
}

function remotePlan(m:Request):Step[]{
 switch(m.operation){
  case 'observe':return [{op:'observe'}]
  case 'extract_structured':return [{op:'extract_structured',...(m.target?{target:m.target}:{}),...(m.offset!=null?{offset:m.offset}:{}),...(m.limit!=null?{limit:Math.min(30,Math.max(1,m.limit))}:{})}]
  case 'read_tab':return [{op:'read_tab',tab:Number(m.value),...(m.target==='extract'||m.target==='text'||m.target==='observe'?{mode:m.target}:{})}]
  case 'close_tab':return [{op:'close_tab',tab:Number(m.value)}]
  case 'scroll_to':return [{op:'scroll_to',...(m.target?{target:m.target}:{}),...(m.elementId?{elementId:m.elementId}:{})}]
  case 'find_controls':
  case 'find_elements':return [{op:'controls'}]
  case 'inspect_element':return [{op:'inspect',...(m.target?{target:m.target}:{}),...(m.elementId?{elementId:m.elementId}:{}),...(m.group?{group:m.group}:{})}]
  case 'wait_transition':return [{op:'status'}]
  case 'wait_for_condition':return [{op:'wait_condition',condition:(m.condition||'settled') as 'settled'|'url_changed'|'text_appears'|'control_appears'|'dialog_closed'|'media_ready',...(m.target?{target:m.target}:{}),...(m.timeoutMs?{timeoutMs:m.timeoutMs}:{})}]
  case 'read_content':
  case 'read_visible_text':return [{op:'read',...(m.offset!=null?{offset:m.offset}:{}),...(m.limit!=null?{limit:Math.min(4000,Math.max(100,m.limit))}:{})}]
  case 'read_article':return [{op:'article'}]
  case 'read_title':return [{op:'title'}]
  case 'read_headings':return [{op:'headings',...(m.limit?{limit:m.limit}:{})}]
  case 'read_tables':return [{op:'tables'}]
  case 'read_links':return [{op:'links'}]
  case 'read_section':
  case 'find_section':return [{op:'section',target:m.target||''}]
  case 'list_tabs':return [{op:'tabs'}]
  case 'switch_tab':return m.value?[{op:'switch',tab:Number(m.value)}]:[{op:'switch',target:m.target||''}]
  case 'open_tab':return [{op:'open',url:m.url||''}]
  case 'go_back':return [{op:'back'}]
  case 'go_forward':return [{op:'forward'}]
  case 'scroll':return [{op:'scroll',value:(m.direction||m.query||m.target||'down') as 'up'|'down'|'top'|'bottom'}]
  case 'select_option':return [{op:'select',...(m.target?{target:m.target}:{}),...(m.elementId?{elementId:m.elementId}:{}),...(m.group?{group:m.group}:{}),value:m.query||''}]
  case 'insert_text':return [{op:'insert',...(m.target?{target:m.target}:{}),...(m.elementId?{elementId:m.elementId}:{}),...(m.group?{group:m.group}:{}),value:m.query||''}]
  case 'hover_element':return [{op:'hover',...(m.target?{target:m.target}:{}),...(m.elementId?{elementId:m.elementId}:{}),...(m.group?{group:m.group}:{})}]
  case 'expand_element':return [{op:'expand',...(m.target?{target:m.target}:{}),...(m.elementId?{elementId:m.elementId}:{}),...(m.group?{group:m.group}:{})}]
  case 'focus_element':return [{op:'focus',...(m.target?{target:m.target}:{}),...(m.elementId?{elementId:m.elementId}:{}),...(m.group?{group:m.group}:{})}]
  case 'press_allowed_key':return [{op:'press_key',key:(m.key||'Enter') as 'Enter'|'Escape'|'Tab'|'ArrowDown'|'ArrowUp'|'ArrowLeft'|'ArrowRight'|'Space'|'PageDown'|'PageUp'|'Home'|'End'}]
  case 'select_profile':return [{op:'select_profile',target:m.target||''}]
  case 'check_playback':return [{op:'check_playback'}]
  case 'play_media':return [{op:'play_media',...(m.target?{target:m.target}:{}),...(m.query?{detailsTitle:m.query}:{})}]
  case 'set_playback_rate':return [{op:'set_playback_rate',rate:Number(m.rate)}]
  case 'capture_tab':return [{op:'capture_tab'}]
  case 'capture_region':return [{op:'capture_region',...(m.target?{target:m.target}:{}),...(m.elementId?{elementId:m.elementId}:{})}]
  case 'awareness_snapshot':return [{op:'awareness_snapshot'}]
  case 'find_in_page':return [{op:'find_in_page',query:m.query||m.target||''}]
  case 'search':return [{op:'search',value:m.query||''}]
  case 'navigate':return [{op:'navigate',url:m.url||''}]
  default:return [{op:'click',...(m.target?{target:m.target}:{}),...(m.elementId?{elementId:m.elementId}:{}),...(m.group?{group:m.group}:{})}]
 }
}

let mObservationId:string|undefined,mElementIdentity:string|undefined,mNavGeneration:number|undefined,lastRemoteObservation:Evidence|undefined
let parentTask='',taskExpiry:ReturnType<typeof setTimeout>|undefined
function endTask(){
 clearTimeout(taskExpiry)
 endOverlay(run)
 s.taskActive=false
 parentTask=''
 lastRemoteObservation=undefined
 lastObservationByTab.clear()
 update()
}
function formatRemoteReply(m:Request,ok:boolean,message:string,ev:Evidence|undefined,errorCode?:string,elapsed?:number){
 const timings=ev?{readyMs:ev.readyMs,queryMs:ev.queryMs,actionMs:ev.actionMs,verifyMs:ev.verifyMs,transitionMs:ev.transitionMs??0,elapsedMs:elapsed??s.elapsed}:undefined
 return {
  success:ok,
  message,
  errorCode:ok?undefined:(errorCode||'action_verification_failed'),
  executionBackend:'expaibr_dom',
  extensionConnected:true,
  browserAuthorized:p.armed,
  tabId:ev?.tabId??(p.tab||undefined),
  pageTitle:ev?.title,
  pageURL:ev?.url,
  visibleText:ev?.text,
  headings:ev?.headings,
  sectionText:ev?.sectionText,
  tabs:ev?.tabs,
  playback:ev?.playback,
  activeProfile:ev?.activeProfile,
  frame:ev?.frame,
  observationId:ev?.observationId,
  observationVersion:ev?.observationVersion,
  semanticStateVersion:ev?.semanticStateVersion,
  navigationGeneration:ev?.navigationGeneration??(ev?.tabId?getTabNavGen(ev.tabId):undefined),
  awareness:ev?.awareness,
  documentId:ev?.documentId,
  generation:ev?.generation,
  world:ev?.world,
  landmarks:ev?.landmarks,
  viewport:ev?.viewport,
  dialogText:ev?.dialogText,
  inspected:ev?.inspected,
  changed:ev?.changed,
  outcomeSummary:ev?.outcomeSummary,
  alreadyCompleted:ev?.alreadyCompleted,
  observedQuery:ev?.observedQuery,
  scrollInfo:ev?.scrollInfo,
  structuredData:ev?.structuredData,
  rawElementCount:ev?.rawElementCount,
  filteredElementCount:ev?.filteredElementCount,
  contentOffset:ev?.contentOffset,
  contentTotalLength:ev?.contentTotalLength,
  contentTruncated:ev?.contentTruncated,
  timings,
  loading:ev?.loading??false,
  loadingIndicators:ev?.loadingIndicators,
  readinessState:ev?.readinessState,
  readinessBlocker:ev?.readinessBlocker,
  observationComplete:ev?.observationComplete,
  elements:ev?.controls.map(c=>({
   name:c.name,role:c.role,automationId:c.id,elementIdentity:c.elementIdentity,enabled:!c.state?.disabled,
   group:c.group,landmark:c.landmark,layer:c.layer,description:c.description,kind:c.kind,isNew:c.isNew,state:c.state,
   link:c.link,searchScope:c.searchScope,region:c.region
  }))
 }
}
// Isolated parallel read-only lane execution: never blocks on or mutates global s.running/s.observed,
// while updating the per-tab observation cache so subsequent click_element/search always resolve controls.
async function runParallelRead(m:Request,signal:AbortSignal){
 if(!p.armed)throw new BrowserActionError('browser_authorization_missing','Authorize a tab or enable Browser Autopilot first.')
 const started=Date.now()
 const readRun=m.taskId||crypto.randomUUID()
 const op=m.operation
 if(op==='list_tabs'){
  const tabs=await list(p)
  const ev:Evidence={controls:[],text:tabs.map(t=>t.id+' · '+t.title+' '+t.origin).join('\n'),url:p.origin,title:s.title,tabs,tabId:p.tab||undefined,readyMs:0,queryMs:Date.now()-started,actionMs:0,verifyMs:0,loading:false,dialogs:0}
  return formatRemoteReply(m,true,ev.text||'No authorized tabs open.',ev,undefined,Date.now()-started)
 }
 if(op==='read_tab'){
  const targetTabId=Number(m.value||m.tabId)
  const targetTab=await check(p,targetTabId);signal.throwIfAborted()
  const subOp=m.target==='extract'?'extract_structured':m.target==='text'?'read':'observe'
  const tempSettings={...p,tab:targetTabId,origin:site(targetTab.url)}
  const ev=await dom(tempSettings,{op:subOp},readRun,signal)
  await attachDocumentIdentity(ev,targetTabId,generation)
  ev.navigationGeneration=ev.navigationGeneration??getTabNavGen(targetTabId)
  recordObservedEvidence(targetTabId,ev)
  return formatRemoteReply(m,true,ev.text||ev.title||('Read tab '+targetTabId),ev,undefined,Date.now()-started)
 }
 const explicitTabId=m.tabId??undefined
 const t=explicitTabId?await check(p,explicitTabId):await resolveTargetTab(p,false,false)
 const tabId=t.id!
 if(!explicitTabId&&!p.tab&&tabId){p.tab=tabId;p.origin=site(t.url)}
 const tempSettings={...p,tab:tabId,origin:site(t.url)}
 if(op==='capture_region'){
  const stepObj=remotePlan(m)[0]
  const loc=await dom(tempSettings,stepObj,readRun,signal)
  const rect=(loc.inspected as {rect?:{x:number,y:number,width:number,height:number}}|undefined)?.rect
  const f=rect?await captureRegionFrame(tempSettings,signal,rect,true):await frame(tempSettings,signal,true)
  loc.frame=f
  loc.tabId=tabId
  return formatRemoteReply(m,true,'Captured region '+f.width+' × '+f.height+' · '+f.captureID,loc,undefined,Date.now()-started)
 }
 if(op==='capture_tab'){
  const f=await frame(tempSettings,signal,true)
  const ev:Evidence={controls:[],text:'Captured '+f.width+' × '+f.height+' · '+f.captureID,url:site(t.url),title:clean(t.title||''),frame:f,tabId,readyMs:0,queryMs:0,actionMs:Date.now()-started,verifyMs:0,loading:false,dialogs:0}
  return formatRemoteReply(m,true,ev.text,ev,undefined,Date.now()-started)
 }
 const stepObj=remotePlan(m)[0]
 const ev=await dom(tempSettings,stepObj,readRun,signal,m.elementId||undefined,false,m.timeoutMs??undefined,m.observationId||undefined,m.elementIdentity||undefined,m.navigationGeneration??getTabNavGen(tabId))
 await attachDocumentIdentity(ev,tabId,generation)
 ev.navigationGeneration=ev.navigationGeneration??getTabNavGen(tabId)
 recordObservedEvidence(tabId,ev)
 if(!explicitTabId&&tabId===p.tab){s.observed=ev;s.title=ev.title}
 return formatRemoteReply(m,true,ev.text||ev.outcomeSummary||ev.title||('EXPaiBr verified '+op),ev,undefined,Date.now()-started)
}

// Isolated per-tab remote mutation execution: allows 2-3 tabs to open, navigate, search,
// click, and extract genuinely in parallel while ExecutionQueues serializes same-tab writes.
async function runRemoteMutation(m:Request,signal:AbortSignal){
 if(!p.armed)throw new BrowserActionError('browser_authorization_missing','Authorize a tab or enable Browser Autopilot first.')
 const started=Date.now()
 const reqRun=m.taskId||crypto.randomUUID()
 const explicitTabId=m.tabId??undefined
 const reqObsId=m.observationId||undefined
 const reqElIdentity=m.elementIdentity||undefined
 const reqNavGen=m.navigationGeneration??undefined
 const stepObj=plan.parse(remotePlan(m))[0]

 if(m.taskId){
  if(parentTask&&parentTask!==m.taskId&&activeRemoteMutations===0)endTask()
  parentTask=m.taskId
  s.taskActive=true
  clearTimeout(taskExpiry)
  taskExpiry=setTimeout(endTask,190000)
 }
 activeRemoteMutations++
 try{
  await boundary(signal)
  const op=stepObj.op

  if(op==='switch'){
   let destId=0
   if('tab' in stepObj){destId=stepObj.tab}
   else{
    const matched=await findAuthorizedTabByTarget(p,stepObj.target)
    if(!matched?.id)throw new BrowserActionError('target_tab_unavailable','No authorized tab matched "'+stepObj.target+'".')
    destId=matched.id
   }
   const dest=await check(p,destId);signal.throwIfAborted()
   await chrome.tabs.update(destId,{active:true})
   if(!(await check(p,destId)).active)throw new BrowserActionError('action_verification_failed','Tab switch not verified')
   await focusTabWindow(destId)
   p.tab=destId;p.origin=site(dest.url);save()
   const ev:Evidence={controls:[],text:clean(dest.title||''),url:p.origin,title:clean(dest.title||''),tabId:destId,readyMs:0,queryMs:0,actionMs:Date.now()-started,verifyMs:0,loading:false,dialogs:0}
   s.observed=ev;s.title=ev.title
   return formatRemoteReply(m,true,'Switched to '+(ev.title||p.origin),ev,undefined,Date.now()-started)
  }

  if(op==='close_tab'){
   const closeId=Number(stepObj.tab||explicitTabId)
   if(!agentCreatedTabs.has(closeId))throw new BrowserActionError('permission_denied','Refused to close a tab not created by the agent.')
   await chrome.tabs.remove(closeId)
   agentCreatedTabs.delete(closeId)
   lastObservationByTab.delete(closeId)
   if((await chrome.tabs.query({})).some(x=>x.id===closeId))throw new BrowserActionError('action_verification_failed','Temporary tab still open')
   const ev:Evidence={controls:[],text:'Closed temporary tab '+closeId,url:p.origin,title:s.title,tabId:p.tab||undefined,readyMs:0,queryMs:0,actionMs:Date.now()-started,verifyMs:0,loading:false,dialogs:0}
   return formatRemoteReply(m,true,ev.text,ev,undefined,Date.now()-started)
  }

  if(op==='open'){
   if(p.mode!=='Browser Autopilot'&&!allowed(p,p.tab,stepObj.url))throw new BrowserActionError('permission_denied','Destination outside authorized origins')
   if(p.mode==='Browser Autopilot'&&!p.autopilotGranted)throw new BrowserActionError('browser_authorization_missing','Browser Autopilot host permission is not granted')
   if(p.mode==='Restricted')throw new BrowserActionError('permission_denied','Opening another tab needs Trusted sites or Browser Autopilot access')
   const created=await chrome.tabs.create({active:false,url:'about:blank'})
   const navigating=created.id!
   agentCreatedTabs.add(navigating)
   let transitionMs=0
   let navBlocker:string|undefined
   const navStart=Date.now()
   try{
    transitionMs=await transition(navigating,signal,()=>chrome.tabs.update(navigating,{url:stepObj.url}),stepObj.url)
   }catch(navErr){
    signal.throwIfAborted()
    const errMsg=(navErr as Error)?.message||''
    if(/Browser refused navigation|History navigation left authorized/i.test(errMsg))throw navErr
    const destCheck=await check(p,navigating).catch(()=>undefined)
    const destOrigin=destCheck?.url?site(destCheck.url):''
    if(!destOrigin||destOrigin!==site(stepObj.url)){
     throw new BrowserActionError('page_loading',errMsg||'Page load not verified. Check the requested route.')
    }
    transitionMs=Date.now()-navStart
    navBlocker='navigation_readiness_timeout'
   }
   const dest=await check(p,navigating)
   signal.throwIfAborted()
   const tabSettings={...p,tab:navigating,origin:site(dest.url)}
   const ev=await dom(tabSettings,{op:'observe'},reqRun,signal)
   ev.transitionMs=transitionMs
   await attachDocumentIdentity(ev,navigating,++generation)
   ev.navigationGeneration=ev.navigationGeneration??getTabNavGen(navigating)
   if(navBlocker&&dest.status==='loading'){
    ev.readinessBlocker=navBlocker
    if(ev.world)ev.world.readinessBlocker=navBlocker
   }
   recordObservedEvidence(navigating,ev)
   return formatRemoteReply(m,true,ev.title+' · '+ev.url,ev,undefined,Date.now()-started)
  }

  // Resolve target tab without colliding with concurrent tabs when explicitTabId is set.
  let t:chrome.tabs.Tab
  if(explicitTabId){
   t=await check(p,explicitTabId)
  }else{
   if(op==='navigate'){
    if(p.mode!=='Browser Autopilot'&&!allowed(p,p.tab,stepObj.url))throw new BrowserActionError('permission_denied','Destination outside authorized origins')
    if(p.mode==='Browser Autopilot'&&!p.autopilotGranted)throw new BrowserActionError('browser_authorization_missing','Browser Autopilot host permission is not granted')
    const existing=await findAuthorizedTabByTarget(p,stepObj.url)
    if(existing?.id){
     const targetOrigin=site(stepObj.url)
     p.tab=existing.id;p.origin=site(existing.url)||targetOrigin;save()
     const normPath=(raw?:string)=>{try{const u=new URL(raw||'');return u.origin+u.pathname.replace(/\/+$/,'')+u.search}catch{return ''}}
     if(site(existing.url)===targetOrigin&&existing.status!=='loading'&&normPath(existing.url)===normPath(stepObj.url)){
      await focusTabWindow(existing.id)
      const tabSettings={...p,tab:existing.id,origin:site(existing.url)}
      const ev=await dom(tabSettings,{op:'status'},reqRun,signal)
      await attachDocumentIdentity(ev,existing.id,++generation)
      ev.tabId=existing.id
      ev.alreadyCompleted=true
      recordObservedEvidence(existing.id,ev)
      s.observed=ev;s.title=ev.title
      return formatRemoteReply(m,true,ev.title+' · '+ev.url,ev,undefined,Date.now()-started)
     }
    }
   }
   const allowCreate=op==='navigate'
   t=await resolveTargetTab(p,allowCreate,op==='navigate')
  }
  const tabId=t.id!
  const tabSettings={...p,tab:tabId,origin:site(t.url)}
  const isBgTab=!!explicitTabId&&explicitTabId!==p.tab

  if(op==='navigate'||op==='back'||op==='forward'||op==='reload'){
   if('url' in stepObj&&p.mode!=='Browser Autopilot'&&!allowed(p,tabId,stepObj.url))throw new BrowserActionError('permission_denied','Destination outside authorized origins')
   if('url' in stepObj&&p.mode==='Browser Autopilot'&&!p.autopilotGranted)throw new BrowserActionError('browser_authorization_missing','Browser Autopilot host permission is not granted')
   let transitionMs=0
   let navBlocker:string|undefined
   const navStart=Date.now()
   try{
    transitionMs=await transition(tabId,signal,async()=>{
     if('url' in stepObj)return chrome.tabs.update(tabId,{url:stepObj.url})
     if(op==='reload')return chrome.tabs.reload(tabId)
     const dir:'back'|'forward'=op==='back'?'back':'forward'
     try{
      return await chrome.scripting.executeScript({target:{tabId},func:(d:'back'|'forward')=>{d==='back'?history.back():history.forward()},args:[dir]})
     }catch{
      return dir==='back'?chrome.tabs.goBack(tabId):chrome.tabs.goForward(tabId)
     }
    },'url' in stepObj?stepObj.url:undefined,(op==='back'||op==='forward'||(op==='navigate'&&t.url!==stepObj.url))?t.url:undefined)
   }catch(navErr){
    signal.throwIfAborted()
    const errMsg=(navErr as Error)?.message||''
    if(/Browser refused navigation|History navigation left authorized/i.test(errMsg))throw navErr
    const destCheck=await check(p,tabId).catch(()=>undefined)
    const destOrigin=destCheck?.url?site(destCheck.url):''
    const reachedWeb=!!destOrigin&&((!('url' in stepObj))||destOrigin===site(stepObj.url)||destCheck?.url!==t.url)
    if(!reachedWeb)throw new BrowserActionError('page_loading',errMsg||'Page load not verified. Check the requested route.')
    transitionMs=Date.now()-navStart
    navBlocker='navigation_readiness_timeout'
   }
   const dest=await check(p,tabId)
   if(['back','forward'].includes(op)&&t.url===dest.url)throw new BrowserActionError('action_verification_failed','History navigation did not change the URL')
   signal.throwIfAborted()
   const destSettings={...tabSettings,origin:site(dest.url)}
   if(!isBgTab){p.tab=tabId;p.origin=site(dest.url);save();await focusTabWindow(tabId)}
   const ev=await dom(destSettings,{op:'status'},reqRun,signal)
   ev.transitionMs=transitionMs
   await attachDocumentIdentity(ev,tabId,++generation)
   ev.navigationGeneration=ev.navigationGeneration??getTabNavGen(tabId)
   if(navBlocker&&dest.status==='loading'){
    ev.readinessBlocker=navBlocker
    if(ev.world)ev.world.readinessBlocker=navBlocker
   }
   recordObservedEvidence(tabId,ev)
   if(!isBgTab){s.observed=ev;s.title=ev.title}
   return formatRemoteReply(m,true,ev.title+' · '+ev.url,ev,undefined,Date.now()-started)
  }

  // Helper to dispatch an action locally against tabSettings with single safe stale_observation rebind.
  const dispatchLocal=async(act:Step,elId:string|undefined,approved:boolean,obsId?:string,prior?:Evidence,control?:Control)=>{
   const elIdentity=reqElIdentity||control?.elementIdentity
   const navGen=reqNavGen??getTabNavGen(tabId)
   const sendAct=(id?:string,oId?:string)=>dispatchNavigationSafe(
    tabSettings,
    id&&'elementId' in act?{...act,elementId:id}:act,
    reqRun,signal,id,approved,++generation,oId,elIdentity,navGen
   )
   try{
    return await sendAct(elId,obsId)
   }catch(err){
    if(!(err instanceof BrowserActionError)||err.code!=='stale_observation'||!control||!prior||
       prior.observationId!==obsId||prior.tabId!==tabId||!['click','hover','focus','expand'].includes(act.op)||danger.test(control.name))throw err
    await boundary(signal)
    const fresh=await dom(tabSettings,{op:'wait_condition',condition:'control_appears',target:control.name,timeoutMs:2200},reqRun,signal)
    await attachDocumentIdentity(fresh,tabId,generation)
    recordObservedEvidence(tabId,fresh)
    const matches=fresh.controls.filter(c=>sameControl(control,c))
    if(!sameContext(prior,fresh)||matches.length!==1)throw err
    return sendAct(matches[0].id,fresh.observationId)
   }
  }

  if(op==='search'&&isAutopilot()){
   if(!isBgTab)await focusTabWindow(tabId)
   let navRes
   try{
    navRes=await dispatchNavigationSafe(tabSettings,stepObj,reqRun,signal,undefined,true,++generation)
   }catch(searchErr){
    signal.throwIfAborted()
    if(!(searchErr instanceof BrowserActionError)||searchErr.code!=='dom_element_not_found')throw searchErr
    // SPA toggle fallback: click search trigger button once to reveal hidden search input, then retry search.
    const pre=await dom(tabSettings,{op:'controls'},reqRun,signal)
    await attachDocumentIdentity(pre,tabId,generation)
    recordObservedEvidence(tabId,pre)
    const toggle=pre.controls.find(c=>c.kind==='search_trigger'||(/^(button|link)$/.test(c.role)&&/\bsearch\b/i.test(c.name)))
    if(!toggle)throw searchErr
    await dispatchLocal({op:'click',target:toggle.name},toggle.id,true,pre.observationId,pre,toggle)
    navRes=await dispatchNavigationSafe(tabSettings,stepObj,reqRun,signal,undefined,true,++generation)
   }
   await boundary(signal)
   const after=navRes.evidence
   after.documentId=navRes.documentId;after.generation=generation;after.tabId=tabId;after.transitionMs=navRes.transitionMs
   after.navigationGeneration=after.navigationGeneration??getTabNavGen(tabId)
   const destOrigin=site(after.url)
   if(!isBgTab&&destOrigin&&destOrigin!==p.origin){p.origin=destOrigin;save()}
   recordObservedEvidence(tabId,after)
   if(!isBgTab){s.observed=after;s.title=after.title}
   return formatRemoteReply(m,true,'Verified search · '+stepObj.value+(after.title?' ('+after.title+')':''),after,undefined,Date.now()-started)
  }

  if(('elementId' in stepObj&&stepObj.elementId)||('group' in stepObj&&stepObj.group&&['click','expand','focus','hover','inspect','insert','select'].includes(op))){
   const id='elementId' in stepObj?stepObj.elementId:undefined
   const prior=lastObservationByTab.get(tabId)??lastRemoteObservation
   let control=prior?.observationId===reqObsId&&prior?.tabId===tabId?prior?.controls.find(c=>c.id===id):undefined
   if(!control&&id&&prior?.tabId===tabId){
    control=prior.controls.find(c=>(reqElIdentity&&c.elementIdentity===reqElIdentity)||c.id===id)
   }
   if(control?.ambiguous&&op==='click')throw new BrowserActionError('dom_element_not_found','Multiple controls share this label.')
   if(id&&!reqObsId&&!reqElIdentity)throw new BrowserActionError('stale_observation','A current observation ID is required.')
   const targetLabel=control?.name||m.target||''
   const confirm=op==='click'&&!!targetLabel&&danger.test(targetLabel)
   if(confirm)await waitForUser('Click '+targetLabel+' on '+tabSettings.origin+'?',signal)
   const approved=!!confirm||(isAutopilot()&&(!targetLabel||!danger.test(targetLabel)))
   const navRes=await dispatchLocal(stepObj,id,approved,reqObsId,prior,control)
   await boundary(signal)
   const after=navRes.evidence
   const destOrigin=site(after.url)
   if(!isBgTab&&destOrigin&&destOrigin!==p.origin){p.origin=destOrigin;save()}
   after.tabId=tabId;after.transitionMs=navRes.transitionMs;after.documentId=navRes.documentId;after.generation=generation
   after.navigationGeneration=after.navigationGeneration??getTabNavGen(tabId)
   if(after.world){after.world.tabId=tabId;after.world.windowId=t.windowId;after.world.documentId=navRes.documentId;after.world.generation=generation}
   recordObservedEvidence(tabId,after)
   if(!isBgTab){s.observed=after;s.title=after.title}
   return formatRemoteReply(m,true,after.outcomeSummary||('Verified '+op),after,undefined,Date.now()-started)
  }

  if(op==='click'&&'target' in stepObj&&stepObj.target&&/^(?:(?:this|that)(?: button| link)?|ordinal:\d+)$/i.test(stepObj.target)){
   const pointed=/^(this|that)( button| link)?$/i.test(stepObj.target)
   if(pointed&&!t.active)throw new BrowserActionError('target_tab_unavailable','Point to a control on the authorized active tab.')
   const navRes=await dispatchLocal(stepObj,undefined,isAutopilot(),undefined,undefined,undefined)
   await boundary(signal)
   const after=navRes.evidence
   const destOrigin=site(after.url)
   if(!isBgTab&&destOrigin&&destOrigin!==p.origin){p.origin=destOrigin;save()}
   after.tabId=tabId;after.transitionMs=navRes.transitionMs;after.documentId=navRes.documentId;after.generation=generation
   after.navigationGeneration=after.navigationGeneration??getTabNavGen(tabId)
   recordObservedEvidence(tabId,after)
   if(!isBgTab){s.observed=after;s.title=after.title}
   return formatRemoteReply(m,true,after.outcomeSummary||('Verified '+op),after,undefined,Date.now()-started)
  }

  if(op==='insert'&&'target' in stepObj&&stepObj.target&&/^(this|that|focused|here)$/i.test(stepObj.target)){
   const navRes=await dispatchLocal(stepObj,undefined,isAutopilot(),undefined,undefined,undefined)
   await boundary(signal)
   const after=navRes.evidence
   after.tabId=tabId;after.transitionMs=navRes.transitionMs;after.documentId=navRes.documentId;after.generation=generation
   recordObservedEvidence(tabId,after)
   if(!isBgTab){s.observed=after;s.title=after.title}
   return formatRemoteReply(m,true,after.outcomeSummary||('Verified '+op),after,undefined,Date.now()-started)
  }

  if(op==='play_media'){
   if(!isBgTab)await focusTabWindow(tabId)
   const nav=await dispatchNavigationSafe(tabSettings,stepObj,reqRun,signal,undefined,isAutopilot(),++generation)
   await boundary(signal)
   if(site(nav.evidence.url)!==site(t.url))throw new BrowserActionError('permission_denied','Player opened on another origin.')
   const ev=nav.evidence.playback?nav.evidence:await dom(tabSettings,{op:'check_playback'},reqRun,signal)
   if(!ev.playback?.playing||!ev.playback.advancing)throw new BrowserActionError('action_verification_failed','Player opened but playback is not advancing.')
   recordObservedEvidence(tabId,ev)
   if(!isBgTab){s.observed=ev;s.title=ev.title}
   return formatRemoteReply(m,true,ev.outcomeSummary||ev.text||'Playing media',ev,undefined,Date.now()-started)
  }

  if(op==='select_profile'||(op==='search'||('target' in stepObj&&stepObj.target&&op!=='wait'&&op!=='section'&&op!=='wait_condition'&&op!=='scroll_to'))){
   // Profile selection keeps the rich existing profile chooser logic via start() when no explicit background tab.
   if(op==='select_profile'&&!isBgTab){
    return await start(m.operation+' '+(m.target||''),m,undefined,signal)
   }
   let pre=await dom(tabSettings,{op:'controls'},reqRun,signal)
   await attachDocumentIdentity(pre,tabId,generation)
   recordObservedEvidence(tabId,pre)
   let candidates=pre.controls
   let options=op==='search'
    ?candidates.filter(c=>c.kind==='search_input'||/^(search|searchbox)$/.test(c.role)||(/search/i.test(c.name)&&/text|search/.test(c.role)))
    :candidates.filter(c=>c.name.toLowerCase()===((stepObj as {target?:string}).target||'').toLowerCase())
   if(op==='search'&&!options.length){
    const toggle=candidates.find(c=>c.kind==='search_trigger'||(/^(button|link)$/.test(c.role)&&/\bsearch\b/i.test(c.name)))
    if(toggle){
     const toggleRes=await dispatchLocal({op:'click',target:toggle.name},toggle.id,isAutopilot(),pre.observationId,pre,toggle)
     pre=toggleRes.evidence
     candidates=pre.controls
     options=candidates.filter(c=>c.kind==='search_input'||/^(search|searchbox)$/.test(c.role)||(/search/i.test(c.name)&&/text|search/.test(c.role)))
    }
   }
   if(!options.length&&'target' in stepObj&&stepObj.target)options=candidates.filter(c=>c.name.toLowerCase().includes(stepObj.target!.toLowerCase()))
   if(!options.length&&op==='click'&&'target' in stepObj&&stepObj.target){
    try{
     pre=await dom(tabSettings,{op:'wait',target:stepObj.target},reqRun,signal,undefined,false,2500)
     await attachDocumentIdentity(pre,tabId,generation)
     recordObservedEvidence(tabId,pre)
     candidates=pre.controls
     options=candidates.filter(c=>c.name.toLowerCase()===stepObj.target!.toLowerCase())
     if(!options.length)options=candidates.filter(c=>c.name.toLowerCase().includes(stepObj.target!.toLowerCase()))
    }catch(waitErr){
     signal.throwIfAborted()
     if(!(waitErr instanceof BrowserActionError)||waitErr.code!=='action_verification_failed')throw waitErr
    }
   }
   const target=options[0]
   if(!target)throw new BrowserActionError('dom_element_not_found','No matching control found. Use "controls" to inspect visible elements.')
   if(target.ambiguous)throw new BrowserActionError('dom_element_not_found','Multiple controls have the same label. Specify a group.')
   const isRisky=danger.test(target.name)
   let approved=isAutopilot()&&!isRisky
   if(isRisky||!isAutopilot()){
    await waitForUser(op+' '+target.name+('value' in stepObj?' · '+stepObj.value:'')+' on '+tabSettings.origin+'?',signal)
    approved=true
   }
   const navRes=await dispatchLocal(stepObj,target.id,approved,pre.observationId,pre,target)
   await boundary(signal)
   const after=navRes.evidence
   const destOrigin=site(after.url)
   if(!isBgTab&&destOrigin&&destOrigin!==p.origin){p.origin=destOrigin;save()}
   after.tabId=tabId;after.transitionMs=navRes.transitionMs;after.documentId=navRes.documentId;after.generation=generation
   after.navigationGeneration=after.navigationGeneration??getTabNavGen(tabId)
   recordObservedEvidence(tabId,after)
   if(!isBgTab){s.observed=after;s.title=after.title}
   return formatRemoteReply(m,true,'Verified '+op+' · '+target.name+(after.title?' ('+after.title+')':''),after,undefined,Date.now()-started)
  }

  // Remaining direct tab operations (scroll, scroll_to, press_key, wait_condition, set_playback_rate, etc.)
  const ev=await dom(tabSettings,stepObj,reqRun,signal,m.elementId||undefined,isAutopilot(),m.timeoutMs??undefined,reqObsId,reqElIdentity,reqNavGen??getTabNavGen(tabId))
  await attachDocumentIdentity(ev,tabId,generation)
  ev.navigationGeneration=ev.navigationGeneration??getTabNavGen(tabId)
  recordObservedEvidence(tabId,ev)
  if(!isBgTab){s.observed=ev;s.title=ev.title}
  return formatRemoteReply(m,true,ev.outcomeSummary||ev.text||('Verified '+op),ev,undefined,Date.now()-started)
 }catch(e){
  const msg=signal.aborted?'Stopped locally. Inspect the tab before retrying.':e instanceof z.ZodError?'Invalid or unsupported browser plan.':(e as Error).message
  const code=signal.aborted?'action_verification_failed':e instanceof BrowserActionError?e.code:e instanceof z.ZodError?'unsupported_operation':'action_verification_failed'
  return formatRemoteReply(m,false,msg,undefined,code,Date.now()-started)
 }finally{
  activeRemoteMutations=Math.max(0,activeRemoteMutations-1)
 }
}
async function start(text:string,m?:Request,remaining?:Step[],externalSignal?:AbortSignal){
 if(s.running||(activeRemoteMutations>0&&!m))throw new BrowserActionError('action_verification_failed','A browser task is already running.')
 if(!p.armed)throw new BrowserActionError('browser_authorization_missing','Authorize a tab or enable Browser Autopilot first.')
 task=new AbortController()
 if(externalSignal){
  if(externalSignal.aborted)task.abort()
  else externalSignal.addEventListener('abort',()=>task?.abort(),{once:true})
 }
 const signal=task.signal
 if(parentTask&&parentTask!==m?.taskId)endTask()
 parentTask=m?.taskId||''
 s.taskActive=!!parentTask
 if(parentTask){
  clearTimeout(taskExpiry)
  taskExpiry=setTimeout(endTask,190000)
 }
 run=parentTask||crypto.randomUUID();remote=m?.id||'';mObservationId=m?.observationId||undefined;mElementIdentity=m?.elementIdentity||undefined;mNavGeneration=m?.navigationGeneration??undefined;calls=0;lastFrame=lastSignature='';workflow=new Workflow()
 Object.assign(s,{running:true,started:Date.now(),objective:text,error:'',lastErrorCode:'',executionBackend:'expaibr_dom',result:'',index:0,steps:[],events:[],usage:[],frames:0,learned:false,observed:undefined,provider:'Native DOM'})
 phase('Queued')
 try{
  const tabIndependent=!!m&&(m.operation==='list_tabs'||m.operation==='switch_tab'||m.operation==='read_tab'||m.operation==='close_tab')
  const allowCreate=m?m.operation==='navigate'||m.operation==='open_tab':/^open\s/i.test(text)
  const original=tabIndependent?undefined:await resolveTargetTab(p,allowCreate,m?.operation==='navigate')
  await boundary(signal)
  enforce(text,[])
  if(/^watch$/i.test(text)&&!m){
   if(!original||!s.connected||!original.active||p.capture==='Off')throw Error('Connect ExperienceAI, select the authorized tab and enable capture.')
   await waitForUser('Sample the foreground browser window locally 4 times using Windows Visual Autopilot?',signal)
   const target=await check(p,p.tab)
   if(!target.active||target.url!==original.url)throw Error('Active tab changed')
   phase('Observing')
   s.provider='Windows capture'
   s.result=(await ask({title:clean(target.title||'')},signal,true)).text||''
   if(!s.result)throw Error('No local samples')
  }else if(/^visual read /i.test(text)&&!m){
   if(!p.share||p.capture==='Off')throw Error('Enable capture and server assistance for a visual read.')
   await waitForUser('Share this tab image with Luna and permitted recovery providers?',signal)
   await capture(signal,true)
  }else{
   const direct=remaining??(m?plan.parse(remotePlan(m)):parse(text))
   if(direct)s.steps=direct
   else{
    phase('Observing')
    const pre=await observe({op:'controls'},signal)
    const a=await assist('plan',signal,pre.controls,{url:pre.url,title:pre.title,headings:pre.headings?.map(h=>h.text)})
    s.steps=plan.parse(a.plan)
    enforce(text,s.steps,true)
    const riskyPlan=s.steps.some(st=>st.op==='close'||st.op==='snapshot'||('target'in st&&!!st.target&&danger.test(st.target)))
    if(riskyPlan||!isAutopilot()){
     await waitForUser('Run suggested plan? '+s.steps.map(x=>x.op).join(' → '),signal)
    }
   }
   enforce(text,s.steps)
   const persist=!m&&!s.steps.some(x=>'value'in x||'url'in x)&&!text.includes('://')
   const checkpoint=async()=>{if(persist)await chrome.storage.session.set({checkpoint:{steps:s.steps,index:s.index,objective:s.objective}})}
   const startOrigin=site(original?.url||'')
   await Promise.all([checkpoint(),startOrigin&&!m?workflow.load(startOrigin,s.steps):undefined])
   for(const a of s.steps){
    await boundary(signal)
    if(a.op==='close'&&s.index!==s.steps.length-1)throw Error('Close must be the final step')
    await execute(a,signal)
    if(a.op==='set_playback_rate'&&s.steps[s.index-1]?.op==='play_media'&&!s.observed?.playback?.advancing)
      throw new BrowserActionError('action_verification_failed','Playback stopped while changing speed.')
    await boundary(signal);s.index++
    await checkpoint()
    update()
   }
   if(await workflow.save()){
    const pattern=workflow.key
    s.learned=workflow.hits>0
    if(p.share&&s.serverAssistance)send('learn',{pattern,sequence:s.steps.filter(x=>['click','wait','navigate','headings','section','search'].includes(x.op)).map(x=>x.op==='click'?'click_element':x.op==='wait'?'wait_transition':x.op==='headings'?'read_headings':x.op==='section'?'find_section':x.op)})
   }
  }
  signal.throwIfAborted()
  s.phase='Completed'
 }catch(e){
  s.error=signal.aborted?'Stopped locally. Inspect the tab before retrying.':e instanceof z.ZodError?'Invalid or unsupported browser plan. Use a direct command.':(e as Error).message
  s.lastErrorCode=signal.aborted?'action_verification_failed':e instanceof BrowserActionError?e.code:e instanceof z.ZodError?'unsupported_operation':'action_verification_failed'
  s.phase=signal.aborted?'Cancelled':s.error.includes('Budget')?'Budget exhausted':s.index?'Partially completed':'Failed'
 }finally{
  s.running=false;remote='';task=undefined;resume=undefined
  if(!parentTask||signal.aborted)endTask()
  else if(s.phase==='Completed'&&s.observed?.observationId)lastRemoteObservation=s.observed
  const summary=!m&&!/insert|search|select|https?:/i.test(text)&&clean(text)===text?text:s.steps.map(x=>x.op).join(' → ')
  s.history=[s.phase+' · '+summary,...s.history].slice(0,8)
  void chrome.storage.session.remove('checkpoint')
  void chrome.storage.session.set({history:s.history})
  phase(s.phase)
 }
 const ev=s.observed
 return formatRemoteReply(m||{v:1,id:'',kind:'execute',operation:'observe'},s.phase==='Completed',s.error||s.result||('EXPaiBr verified '+(m?.operation||'task')),ev,s.lastErrorCode,s.elapsed)
}

const reconnect=connect(
 ()=>({armed:p.armed,autopilot:isAutopilot(),mode:p.mode}),
 h=>{
  Object.assign(s,{
   connected:h.connected,
   online:h.serverAssistance,
   vpsConnected:h.vpsConnected,
   vpsProtocolCompatible:h.vpsProtocolCompatible,
   serverAssistance:h.serverAssistance,
   protocolVersion:h.protocolVersion,
   providers:h.providers,
   serverDiagnostic:h.diagnostic,
   nativeMs:h.nativeMs,
   vpsMs:h.vpsMs
  })
  if(!h.connected&&(remote||parentTask))stop()
  if(h.browserAuthorized!==undefined&&h.browserAuthorized!==appAuthorized)void applyAppAuthorization(h.browserAuthorized)
  update()
 },
 m=>{
  if(m.kind==='auth'){void applyAppAuthorization(m.authorized);return}
  if(m.kind==='task_end'&&m.id===parentTask){
   task?.abort()
   s.phase=m.phase==='completed'?'Completed':m.phase==='cancelled'?'Cancelled':m.phase==='partially_completed'?'Partially completed':'Failed'
   endTask()
  }
  if(m.kind==='stop')stop(m.disarm??false)
  if(m.kind==='cancel'){if(!queues.cancel(m.id)&&m.id===remote)stop()}
  if(m.kind==='execute'){
   const isSens=!!m.target&&danger.test(m.target)
   const lane=classifyLane(m.operation,isSens)
   const tabKey=m.operation==='open_tab'
    ? (openTabKeySeq--)
    : m.tabId
     ? m.tabId
     : (m.operation==='read_tab'||m.operation==='switch_tab'||m.operation==='close_tab'?(Number(m.value)||p.tab||0):(p.tab||0))
   const job=lane==='read'
    ? queues.enqueue(m.id,'read',tabKey,sig=>runParallelRead(m,sig))
    : queues.enqueue(m.id,lane,tabKey,sig=>runRemoteMutation(m,sig))
   void job.catch(err=>({
    success:false,
    message:(err as Error).message||'Browser busy or access disabled',
    errorCode:err instanceof BrowserActionError?err.code:'action_verification_failed',
    executionBackend:'expaibr_dom',
    extensionConnected:true,
    browserAuthorized:p.armed
   })).then(result=>send('reply',{id:m.id,result}))
  }
 }
)

ready.then(()=>ping(true))
chrome.commands.onCommand.addListener(c=>{if(c==='stop')stop(true)})
chrome.tabs.onRemoved.addListener(id=>{
 agentCreatedTabs.delete(id)
 lastObservationByTab.delete(id)
 if(p.tab===id){
  p.tab=0;p.origin=''
  if(!isAutopilot()&&s.steps[s.index]?.op!=='close')stop(true)
  else save()
 }
})
chrome.tabs.onActivated.addListener(({tabId})=>{
 if(task&&s.provider==='Windows capture'&&tabId!==p.tab)stop()
 void refreshCurrentTabStatus().then(()=>update())
})
chrome.tabs.onUpdated.addListener((id,d)=>{
 if(!p.armed||id!==p.tab)return
 if(task&&s.provider==='Windows capture'&&(d.url||d.status==='loading'))stop()
 if(d.url&&!allowed(p,id,d.url)){
  if(s.running&&isAutopilot()&&!site(d.url))return
  if(isAutopilot()){p.origin='';s.observed=undefined;void refreshCurrentTabStatus().then(()=>update());return}
  stop(true);return
 }
 if(d.status)s.loading=d.status==='loading'
 if(d.title)s.title=clean(d.title)
 if(d.status==='loading')s.observed=undefined
 update()
})
chrome.webNavigation.onCommitted.addListener(d=>{
 if(!d.frameId)bumpTabNavGen(d.tabId)
})
chrome.webNavigation.onHistoryStateUpdated.addListener(d=>{
 if(!d.frameId){
  bumpTabNavGen(d.tabId)
  if(d.tabId===p.tab&&p.armed)void chrome.tabs.sendMessage(p.tab,{kind:'route'}).catch(()=>{})
 }
})
chrome.permissions.onRemoved.addListener(()=>{
 void hasBroadPermission().then(ok=>{
  p.autopilotGranted=ok
  if(p.mode==='Browser Autopilot'&&!ok){
   stop(true)
   s.error='Broad HTTP/HTTPS permission was revoked.'
  }else if(p.mode!=='Browser Autopilot'){
   stop(true)
  }
 })
})

async function handle(m:any){
 await ready
 switch(m.kind){
  case 'get':
   await refreshCurrentTabStatus()
   if(p.armed&&p.tab&&!s.running){
    try{
     const t=await check(p,p.tab)
     s.title=clean(t.title||'')
    }catch{
     if(isAutopilot()){
      // Only clear p.tab when the tab was actually closed, never during transient navigation loads.
      try{await chrome.tabs.get(p.tab)}
      catch{p.tab=0;p.origin='';save()}
     }
     else stop(true)
    }
   }
   break
  case 'reconnect':reconnect();ping(true);probeCapabilities();break
  case 'probe':probeCapabilities();break
  case 'arm':
   if(s.running||s.taskActive)throw Error('Cancel the task before switching access mode.')
   s.title=await arm(p,z.enum(['Restricted','Trusted sites','Browser Autopilot']).parse(m.mode))
   s.observed=undefined;s.result='';s.error='';save();break
  case 'settings':
   if(s.running||s.taskActive)throw Error('Stop the task before changing settings.')
   Object.assign(p,z.strictObject({overlay:z.boolean(),share:z.boolean(),capture:z.enum(['Off','On demand','Change-gated'])}).parse(m.value))
   save();break
  case 'run':{
   if(s.running)throw Error('A task is running')
   const pending=restored&&m.text==='resume checkpoint'?plan.parse(s.steps.slice(s.index)):undefined
   restored=false
   void start(pending?s.objective:z.string().trim().min(1).max(400).parse(m.text),undefined,pending).catch(e=>{s.error=e.message;update()})
   break}
  case 'approve':confirmAction?.();break
  case 'pause':if(task&&!confirmAction){send('halt');phase('Paused')}break
  case 'resume':if(s.phase==='Paused'){phase('Observing');resume?.();resume=undefined}break
  case 'cancel':stop();break
  case 'stop':stop(true);break
  case 'revoke':
   stop(true);Object.assign(p,defaults,{origins:[],autopilotGranted:false});save()
   await chrome.permissions.remove({origins:(await chrome.permissions.getAll()).origins||[]})
   await chrome.storage.local.remove(['patterns','settings'])
   s.history=[];await chrome.storage.session.remove('history')
   await refreshCurrentTabStatus();update();break
 }
 return s
}

chrome.runtime.onMessage.addListener((m,sender,reply)=>{
 if(sender.id!==chrome.runtime.id||sender.tab&&!sender.url?.startsWith(chrome.runtime.getURL(''))||m.kind==='update')return
 handle(m).then(reply,e=>reply({failure:e.message}))
 return true
})
