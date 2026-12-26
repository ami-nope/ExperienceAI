import {z} from 'zod'

export const PROTOCOL_VERSION=2
const base={v:z.literal(1),id:z.string().max(64)}
const providersSchema=z.record(z.string(),z.boolean()).nullish()
const healthFields={
 online:z.boolean(),
 vpsConnected:z.boolean().nullish(),
 vpsProtocolCompatible:z.boolean().nullish(),
 serverAssistance:z.boolean().nullish(),
 protocolVersion:z.number().int().nullish(),
 providers:providersSchema,
 diagnostic:z.string().nullish(),
 vpsMs:z.number().nullish(),
 browserAuthorized:z.boolean().nullish()
}
const executeOps=z.enum([
 'navigate','select_profile','search','click_element','read_visible_text','find_elements','wait_transition',
 'read_article','read_title','read_headings','find_section','list_tabs','switch_tab','open_tab',
 'scroll','select_option','insert_text','go_back','go_forward','read_tables','read_links',
 'check_playback','play_media','set_playback_rate','capture_tab','find_in_page',
 'observe','find_controls','inspect_element','read_content','read_section',
 'hover_element','expand_element','focus_element','press_allowed_key','wait_for_condition',
 'extract_structured','scroll_to','read_tab','close_tab','awareness_snapshot','capture_region'
])
const message=z.discriminatedUnion('kind',[
 z.object({...base,kind:z.literal('pong'),...healthFields}),
 z.object({...base,kind:z.literal('health'),...healthFields}),
 z.object({...base,kind:z.literal('capabilities'),protocolVersion:z.number().int().optional(),serverAssistance:z.boolean().optional(),providers:providersSchema}),
 z.object({...base,kind:z.literal('answer'),protocolVersion:z.number().int().optional(),provider:z.string().optional(),error_code:z.string().optional(),error:z.string().optional(),plan:z.unknown().optional(),index:z.number().int().optional(),state:z.string().optional(),confidence:z.number().optional(),text:z.string().optional(),tokens:z.number().optional(),ms:z.number().optional(),cost:z.number().optional()}),
 z.object({...base,kind:z.literal('task_end'),phase:z.string()}),
 z.object({...base,kind:z.literal('execute'),taskId:z.string().max(64).nullish(),tabId:z.number().int().positive().nullish(),operation:executeOps,target:z.string().nullish(),query:z.string().nullish(),url:z.string().nullish(),browser:z.string().nullish(),direction:z.string().nullish(),value:z.number().nullish(),rate:z.number().min(0.25).max(4).nullish(),limit:z.number().int().positive().max(4000).nullish(),offset:z.number().int().min(0).max(50000).nullish(),elementId:z.string().nullish(),elementIdentity:z.string().nullish(),group:z.string().nullish(),key:z.string().nullish(),condition:z.string().nullish(),observationId:z.string().nullish(),semanticStateVersion:z.string().nullish(),navigationGeneration:z.number().int().nullish(),timeoutMs:z.number().int().min(100).max(12000).nullish()}),
 z.object({...base,kind:z.literal('cancel')}),
 z.object({...base,kind:z.literal('auth'),authorized:z.boolean()}),
 z.object({v:z.literal(1),kind:z.literal('stop'),disarm:z.boolean().optional()})
])
type Msg=z.infer<typeof message>
export type Request=Extract<Msg,{kind:'execute'}>
type Answer=Extract<Msg,{kind:'answer'}>
export type HealthUpdate={
 connected:boolean
 vpsConnected:boolean
 vpsProtocolCompatible:boolean
 serverAssistance:boolean
 protocolVersion:number
 providers:Record<string,boolean>
 diagnostic:string
 nativeMs:number
 vpsMs:number
 browserAuthorized?:boolean
}

type PendingEntry={
 done:(a:Answer)=>void
 fail:(e:Error)=>void
 timer:ReturnType<typeof setTimeout>
 stop:()=>void
 signal:AbortSignal
}

let port:chrome.runtime.Port|undefined
let interval:ReturnType<typeof setInterval>|undefined
let pingAt=0
let last=0
const pending=new Map<string,PendingEntry>()
let statusFlags:()=>({armed:boolean,autopilot:boolean,mode:string})=()=>({armed:false,autopilot:false,mode:'Restricted'})

export function send(kind:string,body:object={}){
 try{port?.postMessage({v:1,kind,id:crypto.randomUUID(),...body})}catch{port?.disconnect()}
}

export function ping(hello=false){
 pingAt=Date.now()
 const flags=statusFlags()
 send(hello?'hello':'ping',{armed:flags.armed,autopilot:flags.autopilot,mode:flags.mode})
}

export function probeCapabilities(){
 send('probe',{protocolVersion:PROTOCOL_VERSION})
}

export function connect(
 enabled:()=>({armed:boolean,autopilot:boolean,mode:string}),
 onHealth:(h:HealthUpdate)=>void,
 dispatch:(m:Exclude<Msg,{kind:'answer'|'pong'|'health'|'capabilities'}>)=>void
){
 statusFlags=enabled
 function emitHealth(raw:{online:boolean,vpsConnected?:boolean|null,vpsProtocolCompatible?:boolean|null,serverAssistance?:boolean|null,protocolVersion?:number|null,providers?:Record<string,boolean>|null,diagnostic?:string|null,vpsMs?:number|null,browserAuthorized?:boolean|null},nativeMs:number){
  const vpsConnected=raw.vpsConnected??raw.online
  const compat=raw.vpsProtocolCompatible??(raw.protocolVersion!=null?raw.protocolVersion>=PROTOCOL_VERSION:raw.online)
  const assist=raw.serverAssistance??(vpsConnected&&compat&&raw.online)
  onHealth({
   connected:true,
   vpsConnected,
   vpsProtocolCompatible:compat,
   serverAssistance:assist,
   protocolVersion:raw.protocolVersion??0,
   providers:raw.providers??{},
   diagnostic:raw.diagnostic??'',
   nativeMs,
   vpsMs:raw.vpsMs??0,
   browserAuthorized:raw.browserAuthorized??undefined
  })
 }
 function dial(){
  if(port)return
  port=chrome.runtime.connectNative('com.experienceai.expaibr')
  const original=port
  function reset(){
   if(port!==original)return
   clearInterval(interval)
   port=undefined
   original.disconnect()
   for(const [id,entry] of pending){
    clearTimeout(entry.timer)
    entry.signal.removeEventListener('abort',entry.stop)
    pending.delete(id)
    entry.fail(Error('ExperienceAI native host disconnected.'))
   }
   onHealth({
    connected:false,vpsConnected:false,vpsProtocolCompatible:false,serverAssistance:false,
    protocolVersion:0,providers:{},diagnostic:'ExperienceAI desktop client is not connected.',
    nativeMs:0,vpsMs:0
   })
   void chrome.alarms.create('reconnect',{delayInMinutes:1})
  }
  port.onDisconnect.addListener(()=>{void chrome.runtime.lastError;reset()})
  port.onMessage.addListener(raw=>{
   const parsed=message.safeParse(raw)
   if(!parsed.success){console.warn('EXPaiBr ignored invalid native message',parsed.error.issues);return}
   const m=parsed.data
   if(m.kind==='pong'){
    last=Date.now()
    emitHealth(m,Math.max(0,last-pingAt))
   }else if(m.kind==='health'){
    emitHealth(m,Math.max(0,Date.now()-last))
   }else if(m.kind==='capabilities'){
    const compat=(m.protocolVersion??0)>=PROTOCOL_VERSION
    onHealth({
     connected:true,vpsConnected:true,vpsProtocolCompatible:compat,
     serverAssistance:compat&&!!m.serverAssistance,
     protocolVersion:m.protocolVersion??0,
     providers:m.providers??{},
     diagnostic:compat?(m.serverAssistance?'':'VPS connected, but no AI assistance provider is configured.'):'VPS server is running an older protocol. Deploy the updated Go server.',
     nativeMs:Math.max(0,Date.now()-last),vpsMs:0
    })
   }else if(m.kind==='answer'){
    const entry=pending.get(m.id)
    if(entry)entry.done(m)
   }else{
    dispatch(m)
   }
  })
  last=Date.now()
  ping(true)
  interval=setInterval(()=>Date.now()-last>39000?reset():ping(),20000)
 }
 chrome.alarms.onAlarm.addListener(a=>{if(a.name==='reconnect')dial()})
 dial()
 return dial
}

export function ask(body:object,signal:AbortSignal,burst=false){
 signal.throwIfAborted()
 if(!port)throw Error('ExperienceAI desktop client is disconnected.')
 const id=crypto.randomUUID()
 return new Promise<Answer>((resolve,reject)=>{
  let settled=false
  const finish=(error?:Error,a?:Answer)=>{
   if(settled)return
   settled=true
   clearTimeout(timer)
   signal.removeEventListener('abort',stop)
   pending.delete(id)
   if(error)reject(error)
   else resolve(a!)
  }
  const stop=()=>{
   send(burst?'halt':'cancelAI',{id})
   finish(Error(signal.aborted?'Request cancelled.':'Server assistance timed out waiting for a reply. Check VPS connection and server version.'))
  }
  const timer=setTimeout(stop,30000)
  signal.addEventListener('abort',stop)
  pending.set(id,{
   signal,timer,stop,
   done:a=>finish(a.error?Error(a.error):undefined,a),
   fail:e=>finish(e)
  })
  send(burst?'burst':'assist',{...body,id})
 })
}
