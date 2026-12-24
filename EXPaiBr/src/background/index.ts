import {z} from 'zod'
import {arm,check,list,hasBroadPermission,resolveTargetTab,active,describeTabStatus} from '../permissions/access'
import {clean,defaults,plan,site,allowed,danger,type Step,type Phase,type Control,type Evidence} from '../browser/schema.ts'
import {ask,send,connect,ping,probeCapabilities,type Request} from '../bridge/native'
import {dom,transition,frame,digest} from '../browser/observe'
import {parse,enforce} from '../intelligence/plan'
import {initial} from './state'
import {Workflow} from '../intelligence/workflows'

const s=initial(),p=s.p
let restored=false

const ready=(async()=>{
 const [local,session]=await Promise.all([
  chrome.storage.local.get(['settings']),
  chrome.storage.session.get(['checkpoint','history'])
 ])
 if(local.settings)Object.assign(p,local.settings)
 // Reconcile persisted Autopilot state with actual Chrome host permissions.
 const broadOK=await hasBroadPermission()
 p.autopilotGranted=broadOK
 if(p.mode==='Browser Autopilot'&&!broadOK){
  p.armed=false
  p.mode='Restricted'
  s.error='Broad HTTP/HTTPS permission was revoked. Re-enable Browser Autopilot to resume.'
 }
 if(Array.isArray(session.history))s.history=session.history
 if(session.checkpoint&&p.armed){
  Object.assign(s,session.checkpoint,{phase:'Partially completed',error:'Worker restarted. Inspect the last verified step. Type "resume checkpoint" to retry remaining steps.'})
  restored=s.index<s.steps.length
 }
 await refreshCurrentTabStatus()
})()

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

let task:AbortController|undefined,run='',remote='',confirmAction:(()=>void)|undefined,resume:(()=>void)|undefined

function phase(value:Phase){
 s.phase=value
 if(s.events.at(-1)!==value)s.events.push(value)
 s.elapsed=Date.now()-s.started
 send('state',{phase:value,mode:p.mode,autopilot:p.armed&&p.mode==='Browser Autopilot'&&p.autopilotGranted,running:s.running,run})
 update()
}

function stop(disarm=false){
 task?.abort()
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

async function observe(a:Step,signal:AbortSignal,id?:string,approved=false){
 const evidence=await dom(p,a,run,signal,id,approved)
 await boundary(signal)
 s.observed=evidence;s.title=evidence.title
 if(evidence.text)s.result=evidence.text
 return evidence
}

function isAutopilot(){
 return p.armed&&p.mode==='Browser Autopilot'&&p.autopilotGranted
}

async function execute(a:Step,signal:AbortSignal){
 if(a.op==='tabs'){
  const tabs=await list(p)
  s.observed={controls:[],text:tabs.map(t=>t.id+' · '+t.title+' '+t.origin).join('\n'),url:p.origin,title:s.title,tabs,readyMs:0,queryMs:0,actionMs:0,verifyMs:0,loading:false,dialogs:0}
  s.result=s.observed.text||'No authorized tabs open.'
  return
 }
 const allowCreate=a.op==='open'||a.op==='navigate'
 const t=await resolveTargetTab(p,allowCreate)
 const tab=t.id!
 await boundary(signal)
 s.provider='Native DOM'
 if(a.op==='switch'){
  const dest=await check(p,a.tab);signal.throwIfAborted()
  await chrome.tabs.update(a.tab,{active:true})
  if(!(await check(p,a.tab)).active)throw Error('Tab switch not verified')
  p.tab=a.tab;p.origin=site(dest.url);save()
  return
 }else if(a.op==='close'){
  await waitForUser('Close '+p.origin+'?',signal)
  await check(p,tab);signal.throwIfAborted()
  await chrome.tabs.remove(tab)
  if((await chrome.tabs.query({})).some(x=>x.id===tab))throw Error('Tab still open')
  s.observed=undefined;s.title=''
  if(!isAutopilot())p.armed=false
  p.tab=0;p.origin=''
  save();s.result='Tab closed';return
 }else if(a.op==='open'||a.op==='navigate'||a.op==='back'||a.op==='forward'||a.op==='reload'){
  if('url'in a&&p.mode!=='Browser Autopilot'&&!allowed(p,tab,a.url))throw Error('Destination outside authorized origins')
  if('url'in a&&p.mode==='Browser Autopilot'&&!p.autopilotGranted)throw Error('Browser Autopilot host permission is not granted')
  let navigating=tab
  if(a.op==='open'){
   if(p.mode==='Restricted')throw Error('Opening another tab needs Trusted sites or Browser Autopilot access')
   const created=await chrome.tabs.create({active:false,url:'about:blank'})
   navigating=created.id!
  }
  phase('Waiting for page')
  const transitionMs=await transition(navigating,signal,async()=>{
   if('url'in a)return chrome.tabs.update(navigating,{url:a.url})
   if(a.op==='reload')return chrome.tabs.reload(tab)
   return a.op==='back'?chrome.tabs.goBack(tab):chrome.tabs.goForward(tab)
  },'url' in a?a.url:undefined)
  const dest=await check(p,navigating)
  if(['back','forward'].includes(a.op)&&t.url===dest.url)throw Error('History navigation did not change the URL')
  signal.throwIfAborted()
  p.tab=navigating;p.origin=site(dest.url);save()
  const ev=await observe({op:'status'},signal)
  ev.transitionMs=transitionMs
  s.result=ev.title+' · '+ev.url
  return
 }else if(a.op==='snapshot'){
  await waitForUser('Capture the visible tab locally?',signal)
  await capture(signal);return
 }
 phase('Observing')
 if(a.op==='wait')phase('Waiting for page')
 if(a.op==='search'||('target'in a&&a.op!=='wait'&&a.op!=='section')){
  const pre=await observe({op:'controls'},signal)
  const candidates=pre.controls
  let options=a.op==='search'
   ?candidates.filter(c=>/^(search|searchbox)$/.test(c.role)||(/search/i.test(c.name)&&/text|search/.test(c.role)))
   :candidates.filter(c=>c.name.toLowerCase()===a.target.toLowerCase())
  if(!options.length&&'target'in a)options=candidates.filter(c=>c.name.toLowerCase().includes(a.target.toLowerCase()))
  const hint=await workflow.choose(pre.url,candidates,options,a.op)
  let target=hint?.target||options[0]
  if(options.length>1&&!hint?.target){
   if(options.length>12)throw Error('Too many matches. Use a more specific name.')
   const choice=await assist('choose',signal,options,{url:pre.url,title:pre.title})
   target=options[choice.index??-1]
  }
  if(!target)throw Error('No matching control found. Use "controls" to inspect visible elements.')
  hint?.record(target)
  // In persistent Browser Autopilot mode, routine non-dangerous operations execute automatically.
  const isRisky=danger.test(target.name)
  let approved=isAutopilot()&&!isRisky
  if(isRisky||(!isAutopilot()&&(remote||options.length>1||a.op==='search'||a.op==='insert'||a.op==='select'||a.op==='click'||a.op==='expand'))){
   await waitForUser(a.op+' '+target.name+('value'in a?' · '+a.value:'')+' on '+p.origin+'?',signal)
   approved=true
  }
  await boundary(signal);phase('Executing')
  let after:Evidence
  if(a.op==='click'&&target.link&&target.link!==t.url){
   const expected=target.link
   const tMs=await transition(tab,signal,async()=>{
    try{await dom(p,a,run,signal,target.id,approved)}
    catch(e){if(!/message channel closed|port closed/i.test(String(e)))throw e}
   },expected)
   after=await observe({op:'status'},signal)
   after.transitionMs=tMs
  }else{
   after=await observe(a,signal,target.id,approved)
  }
  s.result='Verified '+a.op+' · '+target.name+(after.title?' ('+after.title+')':'')
  if(p.capture==='Change-gated'){
   const next=await digest(after.url+after.controls.map(c=>c.name).join('|'))
   if(next!==lastSignature){lastSignature=next;try{await capture(signal)}catch(e){s.events.push(String(e))}}
  }
  return
 }
 if(a.op==='scroll')phase('Executing')
 const evidence=await observe(a,signal)
 if(a.op==='controls')s.result=evidence.controls.map(c=>c.role+' · '+c.name).join('\n')||'No controls found'
 if(!evidence.text&&a.op!=='controls')s.result=evidence.title+' · '+evidence.url
}

function remotePlan(m:Request):Step[]{
 switch(m.operation){
  case 'find_elements':return [{op:'controls'}]
  case 'wait_transition':return [{op:'status'}]
  case 'read_visible_text':return [{op:'read'}]
  case 'read_article':return [{op:'article'}]
  case 'read_headings':return [{op:'headings'}]
  case 'read_tables':return [{op:'tables'}]
  case 'read_links':return [{op:'links'}]
  case 'find_section':return [{op:'section',target:m.target||''}]
  case 'list_tabs':return [{op:'tabs'}]
  case 'switch_tab':return [{op:'switch',tab:Number(m.value||m.target||0)}]
  case 'open_tab':return [{op:'open',url:m.url||''}]
  case 'go_back':return [{op:'back'}]
  case 'go_forward':return [{op:'forward'}]
  case 'scroll':return [{op:'scroll',value:(m.direction||m.query||m.target||'down') as 'up'|'down'|'top'|'bottom'}]
  case 'select_option':return [{op:'select',target:m.target||'',value:m.query||''}]
  case 'insert_text':return [{op:'insert',target:m.target||'',value:m.query||''}]
  case 'search':return [{op:'search',value:m.query||''}]
  case 'navigate':return [{op:'navigate',url:m.url||''}]
  default:return [{op:'click',target:m.target||''}]
 }
}

async function start(text:string,m?:Request,remaining?:Step[]){
 if(s.running)throw Error('A browser task is already running.')
 if(!p.armed)throw Error('Authorize a tab or enable Browser Autopilot first.')
 task=new AbortController();const signal=task.signal
 run=crypto.randomUUID();remote=m?.id||'';calls=0;lastFrame=lastSignature='';workflow=new Workflow()
 Object.assign(s,{running:true,started:Date.now(),objective:text,error:'',result:'',index:0,steps:[],events:[],usage:[],frames:0,learned:false,observed:undefined,provider:'Native DOM'})
 phase('Queued')
 try{
  const allowCreate=!!(m&&(m.operation==='navigate'||m.operation==='open_tab'))
  const original=await resolveTargetTab(p,allowCreate)
  await boundary(signal)
  enforce(text,[])
  if(/^watch$/i.test(text)&&!m){
   if(!s.connected||!original.active||p.capture==='Off')throw Error('Connect ExperienceAI, select the authorized tab and enable capture.')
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
    const riskyPlan=s.steps.some(st=>st.op==='close'||st.op==='snapshot'||('target'in st&&danger.test(st.target)))
    if(riskyPlan||!isAutopilot()){
     await waitForUser('Run suggested plan? '+s.steps.map(x=>x.op).join(' → '),signal)
    }
   }
   enforce(text,s.steps)
   const persist=!m&&!s.steps.some(x=>'value'in x||'url'in x)&&!text.includes('://')
   const checkpoint=async()=>{if(persist)await chrome.storage.session.set({checkpoint:{steps:s.steps,index:s.index,objective:s.objective}})}
   await checkpoint()
   const startOrigin=site(original.url||'')
   if(startOrigin)await workflow.load(startOrigin,s.steps)
   for(const a of s.steps){
    await boundary(signal)
    if(a.op==='close'&&s.index!==s.steps.length-1)throw Error('Close must be the final step')
    await execute(a,signal)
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
  s.phase=signal.aborted?'Cancelled':s.error.includes('Budget')?'Budget exhausted':s.index?'Partially completed':'Failed'
 }finally{
  s.running=false;remote='';task=undefined;resume=undefined
  const summary=!m&&!/insert|search|select|https?:/i.test(text)&&clean(text)===text?text:s.steps.map(x=>x.op).join(' → ')
  s.history=[s.phase+' · '+summary,...s.history].slice(0,8)
  void chrome.storage.session.remove('checkpoint')
  void chrome.storage.session.set({history:s.history})
  phase(s.phase)
 }
 const ev=s.observed
 const timings=ev?{readyMs:ev.readyMs,queryMs:ev.queryMs,actionMs:ev.actionMs,verifyMs:ev.verifyMs,transitionMs:ev.transitionMs??0,elapsedMs:s.elapsed}:undefined
 return {
  success:s.phase==='Completed',
  message:s.error||s.result||('EXPaiBr verified '+(m?.operation||'task')),
  pageTitle:ev?.title,
  pageURL:ev?.url,
  visibleText:ev?.text,
  headings:ev?.headings,
  sectionText:ev?.sectionText,
  tabs:ev?.tabs,
  timings,
  loading:ev?.loading??false,
  elements:ev?.controls.map(c=>({name:c.name,role:c.role,automationId:c.id,enabled:true}))
 }
}

const reconnect=connect(
 ()=>({armed:p.armed,autopilot:isAutopilot()}),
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
  if(!h.connected&&remote)stop()
  update()
 },
 m=>{
  if(m.kind==='stop')stop(true)
  if(m.kind==='cancel'&&m.id===remote)stop()
  if(m.kind==='execute'){
   const text=m.operation+' '+(m.target||m.query||'')
   void start(text,m).catch(err=>({success:false,message:(err as Error).message||'Browser busy or access disabled'})).then(result=>send('reply',{id:m.id,result}))
  }
 }
)

ready.then(()=>ping(true))
chrome.commands.onCommand.addListener(c=>{if(c==='stop')stop(true)})
chrome.tabs.onRemoved.addListener(id=>{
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
  if(isAutopilot()){p.origin='';s.observed=undefined;void refreshCurrentTabStatus().then(()=>update());return}
  stop(true);return
 }
 if(d.status)s.loading=d.status==='loading'
 if(d.title)s.title=clean(d.title)
 if(d.status==='loading')s.observed=undefined
 update()
})
chrome.webNavigation.onHistoryStateUpdated.addListener(d=>{
 if(!d.frameId&&d.tabId===p.tab&&p.armed)void chrome.tabs.sendMessage(p.tab,{kind:'route'}).catch(()=>{})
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
   if(p.armed&&p.tab){
    try{
     const t=await check(p,p.tab)
     s.title=clean(t.title||'')
    }catch{
     if(isAutopilot()){p.tab=0;p.origin='';save()}
     else stop(true)
    }
   }
   break
  case 'reconnect':reconnect();ping(true);probeCapabilities();break
  case 'probe':probeCapabilities();break
  case 'arm':
   if(s.running)throw Error('Cancel the task before switching access mode.')
   s.title=await arm(p,z.enum(['Restricted','Trusted sites','Browser Autopilot']).parse(m.mode))
   s.observed=undefined;s.result='';s.error='';save();break
  case 'settings':
   if(s.running)throw Error('Stop the task before changing settings.')
   Object.assign(p,z.strictObject({overlay:z.boolean(),share:z.boolean(),capture:z.enum(['Off','On demand','Change-gated'])}).parse(m.value))
   save();break
  case 'run':{
   if(s.running)throw Error('A task is running')
   const pending=restored&&m.text==='resume checkpoint'?plan.parse(s.steps.slice(s.index)):undefined
   restored=false
   void start(pending?s.objective:z.string().trim().min(1).max(400).parse(m.text),undefined,pending).catch(e=>{s.error=e.message;update()})
   break}
  case 'approve':confirmAction?.();break
  case 'pause':if(task&&!confirmAction){send('halt');phase('Paused');void chrome.tabs.sendMessage(p.tab,{kind:'settle'}).catch(()=>{})}break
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
