import {z} from 'zod'
export const sensitive=/(?:password|passcode|secret|one.time.code|token|sessionid|credit.card|card.number|authorization|api.?key|cvv|otp\b|cookie|sign.in|log.in|billing|payment|bank.account|\d(?:[ -]?\d){12,})/i
export const danger=/\b(delete|remove|buy|send|purchase|pay|order|transfer|checkout|confirm|submit|save|publish|subscribe|agree|(?:delete|close|remove|deactivate)\s+account|install|upload|grant|allow|accept|reset|unsubscribe)\b/i
export function site(raw=''){
 try{const u=new URL(raw);if(/^https?:$/.test(u.protocol)&&!u.username&&!u.password&&!sensitive.test(decodeURIComponent(raw))&&!['chromewebstore.google.com','microsoftedge.microsoft.com'].includes(u.hostname))return u.origin}catch{}
 return ''
}
export function clean(s:string,n=100){return sensitive.test(s)?'':s.replace(/https?:\/\/\S+/g,'[link]').replace(/\S+@\S+\.\S+/g,'[email]').replace(/[\w-]{32,}/g,'[redacted]').replace(/\s+/g,' ').trim().slice(0,n)}
const name=z.string().min(1).max(160).refine(v=>!sensitive.test(v))
const url=z.string().max(512).refine(v=>!!site(v))
export type BrowserErrorCode=
 |'extension_disconnected'
 |'browser_authorization_missing'
 |'target_tab_unavailable'
 |'unsupported_operation'
 |'permission_denied'
 |'dom_element_not_found'
 |'page_loading'
 |'document_unavailable'
 |'region_loading'
 |'action_verification_failed'
 |'transport_timeout'
 |'action_outcome_unknown'
 |'sensitive_field_blocked'
 |'stale_observation'

export type ReadinessState='ready'|'document_loading'|'region_loading'|'document_unavailable'

export class BrowserActionError extends Error{
 code:BrowserErrorCode
 constructor(code:BrowserErrorCode,message:string){
  super(message)
  this.name='BrowserActionError'
  this.code=code
 }
}

export const allowedKey=z.enum(['Enter','Escape','Tab','ArrowDown','ArrowUp','ArrowLeft','ArrowRight','Space','PageDown','PageUp','Home','End'])
export const waitCondition=z.enum(['settled','url_changed','text_appears','control_appears','dialog_closed','media_ready','profile_ready','profile_list'])
export const step=z.union([
 z.strictObject({op:z.enum(['article','title','check_playback','paragraphs','tables','links','controls','status','observe','tabs','reload','back','forward','close','snapshot','capture_tab','awareness_snapshot'])}),
 z.strictObject({op:z.literal('capture_region'),rect:z.strictObject({x:z.number(),y:z.number(),width:z.number().positive(),height:z.number().positive()}).optional(),target:name.optional(),elementId:name.optional()}),
 z.strictObject({op:z.literal('read'),offset:z.number().int().min(0).max(50000).optional(),limit:z.number().int().min(100).max(4000).optional()}),
 z.strictObject({op:z.literal('headings'),limit:z.number().int().min(1).max(50).optional()}),
 z.strictObject({op:z.literal('extract_structured'),target:name.optional(),offset:z.number().int().min(0).max(500).optional(),limit:z.number().int().min(1).max(30).optional()}),
 z.strictObject({op:z.enum(['navigate','open']),url}),
 z.strictObject({op:z.literal('switch'),tab:z.number().int().positive()}),
 z.strictObject({op:z.literal('switch'),target:name}),
 z.strictObject({op:z.literal('read_tab'),tab:z.number().int().positive(),mode:z.enum(['observe','extract','text']).optional()}),
 z.strictObject({op:z.literal('close_tab'),tab:z.number().int().positive()}),
 z.strictObject({op:z.literal('scroll'),value:z.enum(['up','down','top','bottom'])}),
 z.strictObject({op:z.literal('scroll_to'),target:name.optional(),elementId:name.optional()}).refine(v=>!!(v.target||v.elementId),{message:'target or elementId required'}),
 z.strictObject({op:z.enum(['click','expand','focus','hover','inspect']),profile:z.string().min(1).max(100).optional(),target:name.optional(),elementId:name.optional(),group:name.optional()}).refine(v=>!!(v.target||v.elementId),{message:'target or elementId required'}),
 z.strictObject({op:z.enum(['play','pause','wait','section','select_profile']),target:name}),
 z.strictObject({op:z.literal('play_media'),target:name.optional(),detailsTitle:name.optional()}),
 z.strictObject({op:z.literal('open_result'),target:name}),
 z.strictObject({op:z.literal('set_playback_rate'),rate:z.number().min(0.25).max(4)}),
 z.strictObject({op:z.enum(['insert','select']),target:name.optional(),elementId:name.optional(),group:name.optional(),value:name}).refine(v=>!!(v.target||v.elementId),{message:'target or elementId required'}),
 z.strictObject({op:z.literal('search'),value:name}),
 z.strictObject({op:z.literal('find_in_page'),query:name}),
 z.strictObject({op:z.literal('press_key'),key:allowedKey}),
 z.strictObject({op:z.literal('wait_condition'),condition:waitCondition,target:name.optional(),timeoutMs:z.number().int().min(100).max(12000).optional()})
])
export const plan=z.array(step).min(1).max(8)
export type Step=z.infer<typeof step>
export type ControlKind='search_input'|'search_trigger'|'profile'|'play'
export type ControlLayer='dialog'|'menu'|'popover'
export type ControlState={
 focused?:boolean
 selected?:boolean
 expanded?:boolean
 checked?:boolean
 disabled?:boolean
 value?:string
}
export type ControlRegion='main'|'chrome'|'aside'|'dialog'
export type AwarenessSnapshot={
 mousePos?:{x:number,y:number}
 hovered?:{name:string,role:string,id?:string,elementIdentity?:string,region?:ControlRegion}
 focused?:{name:string,role:string,editable:boolean,elementIdentity?:string}
 selectedText?:string
 dialogs:number
 loading:boolean
 loadingIndicators?:string[]
 updatedAt:number
}
export type Control={
 profilePosition?:{x:number,y:number}
 hovered?:boolean
 ambiguous?:boolean
 id:string
 elementIdentity?:string
 name:string
 role:string
 link?:string
 kind?:ControlKind
 searchScope?:'global'|'local_filter'
 region?:ControlRegion
 description?:string
 group?:string
 landmark?:string
 layer?:ControlLayer
 state?:ControlState
 isNew?:boolean
}
export type ScrollInfo={
 atTop:boolean
 atBottom:boolean
 scrollY:number
 maxScrollY:number
 scrollableContainers:number
}
export type StructuredItem={
 id?:string
 kind:'card'|'product'|'repo'|'profile'|'link'|'pagination'|'meta'|'article'|'table'|'form'|'doc'
 title:string
 value?:string
 meta?:string
 url?:string
 attrs?:Record<string,string>
 actionId?:string
 region?:ControlRegion
}
export type StructuredData={
 items:StructuredItem[]
 profileMetrics?:Record<string,string>
 pagination?:string[]
 metadata?:Record<string,string>
 totalCount?:number
 offset?:number
 truncated?:boolean
 rawElementCount?:number
 filteredElementCount?:number
}
export type LandmarkSummary={role:string,label:string,count:number}
export type ViewportInfo={width:number,height:number,scrollX:number,scrollY:number,pageWidth:number,pageHeight:number}
export type WorldStateSummary={
 observationId:string
 observationVersion?:number
 semanticStateVersion?:string
 navigationGeneration?:number
 awareness?:AwarenessSnapshot
 tabId?:number
 windowId?:number
 frameId:number
 documentId?:string
 generation?:number
 url:string
 title:string
 readyState:string
 loading:boolean
 loadingIndicators?:string[]
 readinessState?:ReadinessState
 readinessBlocker?:string
 observationComplete?:boolean
 dialogs:number
 dialogText?:string
 activeLayer?:string
 viewport?:ViewportInfo
 landmarks?:LandmarkSummary[]
 activeProfile?:string
 deltaCount:number
 stateHash:string
 timestamp:number
}
export type Heading={level:number,text:string}
export type TabSummary={id:number,title:string,origin:string,active:boolean}
export type FrameSnapshot={captureID:string,width:number,height:number,hash:string,image:string}
export type PlaybackState={
 playing:boolean,
 paused:boolean,
 readyState:number,
 currentTime:number,
 duration:number,
 advancing:boolean,
 srcPresent:boolean,
 playbackRate?:number
}
export type Evidence={
 controls:Control[],
 text:string,
 url:string,
 title:string,
 headings?:Heading[],
 sectionText?:string,
 tabs?:TabSummary[],
 playback?:PlaybackState,
 activeProfile?:string,
 frame?:FrameSnapshot,
 world?:WorldStateSummary,
 observationId?:string,
 observationVersion?:number,
 semanticStateVersion?:string,
 navigationGeneration?:number,
 awareness?:AwarenessSnapshot,
 documentId?:string,
 generation?:number,
 landmarks?:LandmarkSummary[],
 viewport?:ViewportInfo,
 dialogText?:string,
 inspected?:Record<string,unknown>,
 changed?:boolean,
 outcomeSummary?:string,
 alreadyCompleted?:boolean,
 observedQuery?:string,
 scrollInfo?:ScrollInfo,
 structuredData?:StructuredData,
 rawElementCount?:number,
 filteredElementCount?:number,
 contentOffset?:number,
 contentTotalLength?:number,
 contentTruncated?:boolean,
 tabId?:number,
 readyMs:number,
 queryMs:number,
 actionMs:number,
 verifyMs:number,
 transitionMs?:number,
 loading:boolean,
 loadingIndicators?:string[],
 readinessState?:ReadinessState,
 readinessBlocker?:string,
 observationComplete?:boolean,
 dialogs:number
}
export const phases=['Idle','Queued','Thinking','Observing','Executing','Waiting for page','Waiting for user','Recovering','Paused','Completed','Partially completed','Failed','Cancelled','Budget exhausted'] as const
export type Phase=typeof phases[number]
export type AccessMode='Restricted'|'Trusted sites'|'Browser Autopilot'
export const defaults={
 armed:false,
 mode:'Restricted' as AccessMode,
 autopilotGranted:false,
 origins:[] as string[],
 tab:0,
 origin:'',
 overlay:true,
 capture:'Off' as 'Off'|'On demand'|'Change-gated',
 share:true
}
export type Settings=typeof defaults
export function allowed(p:Settings,id:number,raw:string,privateTab=false){
 const origin=site(raw)
 if(!p.armed||privateTab||!origin)return false
 if(p.mode==='Browser Autopilot')return !!p.autopilotGranted
 if(p.mode==='Trusted sites')return p.origins.includes(origin)
 return p.tab===id&&origin===p.origin
}
