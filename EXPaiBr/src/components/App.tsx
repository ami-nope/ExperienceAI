import {useEffect,useState} from 'react'
import {createRoot} from 'react-dom/client'
import {motion,MotionConfig} from 'motion/react'
import {ArrowUp,PanelRightOpen,ShieldCheck,Settings2,OctagonX,Pause,Play,X,Globe2,Check,ChevronRight,History,Activity,Unplug,Link2,RefreshCw,Eye,AlertTriangle,Terminal} from 'lucide-react'
import {initial,type State} from '../background/state'
import {Orb} from '../animations/Orb'
import {active,broad,host} from '../permissions/access'
import {site,type AccessMode} from '../browser/schema'
import '../styles/app.css'

function App({panel}:{panel:boolean}){
 const [s,set]=useState(initial),[error,report]=useState(''),[text,input]=useState(''),[settings,show]=useState(false)
 const {p}=s
 const [mode,choose]=useState<AccessMode>(p.mode),[origin,current]=useState('')
 async function act(kind:string,extra:object={}){
  try{
   report('')
   const reply=await chrome.runtime.sendMessage({kind,...extra})
   if(reply?.failure)throw Error(reply.failure)
   if(reply&&!reply.failure){
    set(reply)
    if(kind==='get'||kind==='arm'||kind==='revoke')choose(reply.p.mode)
   }
  }catch(e){report((e as Error).message)}
 }
 useEffect(()=>{
  const receive=(m:{kind:string,state:State})=>{
   if(m.kind==='update'){
    set(m.state)
   }
  }
  chrome.runtime.onMessage.addListener(receive)
  const refresh=()=>{
   void active().then(t=>current(site(t?.url)))
   document.documentElement.classList.toggle('hidden-ui',document.hidden||!document.hasFocus())
  }
  refresh();void act('get')
  for(const name of ['focus','blur','visibilitychange'])window.addEventListener(name,refresh)
  return ()=>{
   chrome.runtime.onMessage.removeListener(receive)
   for(const name of ['focus','blur','visibilitychange'])window.removeEventListener(name,refresh)
  }
 },[])
 async function authorize(targetMode:AccessMode=mode){
  try{
   report('')
   if(targetMode==='Trusted sites'){
    if(!origin)throw Error('Open an HTTP/HTTPS website to add it to Trusted sites.')
    if(!await chrome.permissions.request({origins:[host(origin)]}))throw Error('Host permission declined.')
   }else if(targetMode==='Browser Autopilot'){
    if(!await chrome.permissions.request({origins:broad}))throw Error('Broad HTTP/HTTPS permission declined.')
   }
   await act('arm',{mode:targetMode})
  }catch(e){report((e as Error).message)}
 }
 function config(change:object){void act('settings',{value:{share:p.share,overlay:p.overlay,capture:p.capture,...change}})}
 const working=s.running||s.taskActive
 const inactive=!p.armed||working
 const phase=s.taskActive&&!s.running?'Thinking':s.phase
 const stepLabel=(op:string)=>op.replaceAll('_',' ').replace(/^./,c=>c.toUpperCase())
 const ev=s.observed
 const autopilotActive=p.armed&&p.mode==='Browser Autopilot'&&p.autopilotGranted
 const assistLabel=!s.connected?'Local offline':!s.vpsConnected?'VPS offline':!s.vpsProtocolCompatible?'Update VPS':s.serverAssistance?'Available':'No AI key'
 const topBadge=s.serverAssistance?'Connected':s.vpsConnected&&!s.vpsProtocolCompatible?'Update VPS':s.connected?'Local only':'Reconnect'
 const providerList=Object.entries(s.providers||{}).filter(([,ok])=>ok).map(([k])=>k)

 return <MotionConfig reducedMotion="user"><main className={panel?'panel':'popup'}>
  <header className="flex items-center gap-2"><span className="mark">✳</span><strong>EXPaiBr</strong><div className="grow"/>
   <button title="Reconnect & probe VPS" onClick={()=>act('reconnect')} className={'connection '+(s.serverAssistance?'live':s.connected?'warn':'')}>
    {s.connected?<Link2 size={13}/>:<Unplug size={13}/>}{topBadge}
   </button>
   <button title="Permissions" className="icon" onClick={()=>show(!settings)}><Settings2/></button>
   {!panel&&<button className="icon" title="Open side panel" onClick={()=>chrome.windows.getCurrent().then(w=>chrome.sidePanel.open({windowId:w.id!})).catch(()=>report('Side panel unavailable. Use the browser sidebar menu.'))}><PanelRightOpen/></button>}
  </header>

  <section className="hero"><Orb phase={working?'Executing':phase}/>
   <motion.h1 aria-live="polite" initial={{opacity:.6,y:3}} animate={{opacity:1,y:0}}>{phase==='Idle'?(autopilotActive?'Autopilot ready':p.armed?'Ready to assist':'Browser Autopilot'):phase}</motion.h1>
   <div className="caption">{s.taskActive?'Working with ExperienceAI':s.objective||(p.armed?p.mode:'Authorize a tab to get started')}</div>
   {working&&<div className="task-progress" role="status">
    <span>{s.steps[s.index]?stepLabel(s.steps[s.index].op):'Working'}</span>
    {!s.taskActive&&s.steps.length>1&&<span>Step {Math.min(s.steps.length,s.index+1)} of {s.steps.length}</span>}
    <div className="progress-track"><i/></div>
   </div>}
   {s.objective&&<small>{s.provider}{s.elapsed>0?' · '+s.elapsed+' ms':''}</small>}
  </section>

  <section className="glass">
   <div className="flex items-center gap-3">
    <span className="glyph"><Globe2/></span>
    <div className="min-w-0 grow">
     <h3 className="truncate">{p.armed?(s.title||p.origin||'All HTTP/HTTPS tabs'):'Browser access'}</h3>
     <p className="truncate">{origin||p.origin||'Open a web page to begin'}</p>
    </div>
    <button role="switch" aria-label="Browser Autopilot" aria-checked={p.armed} className="toggle" onClick={()=>p.armed?act('stop'):authorize('Browser Autopilot')}><i/></button>
   </div>
   {!s.connected&&<p className="local-note">Desktop offline · {p.armed?'Local commands available':'Connect for Siri and desktop tasks'}</p>}
   {(s.connected||p.armed)&&<div className="status-grid">
    {s.connected&&<><div><span>Local</span><b className={s.connected?'ok':'bad'}>{s.connected?'Connected'+(s.nativeMs?' ('+s.nativeMs+' ms)':''):'Disconnected'}</b></div>
    <div><span>VPS</span><b className={s.vpsConnected?'ok':'bad'}>{s.vpsConnected?'Connected'+(s.vpsMs?' ('+s.vpsMs+' ms)':''):'Disconnected'}</b></div>
    <div><span>AI Assist</span><b className={s.serverAssistance?'ok':s.vpsConnected&&!s.vpsProtocolCompatible?'warn':'bad'}>{assistLabel}</b></div></>}
    <div><span>Access</span><b className={autopilotActive?'ok':p.armed?'warn':'muted'}>{autopilotActive?'Autopilot':p.armed?p.mode:'Disabled'}</b></div>
    <div><span>Current tab</span><b className={s.currentTabStatus==='Authorized'?'ok':'muted'}>{s.currentTabStatus}</b></div>
   </div>}
   {s.connected&&s.serverDiagnostic&&<div className="diag-note"><AlertTriangle size={13}/>{s.serverDiagnostic}</div>}
  </section>

  {(settings||panel)&&<details open={settings} onToggle={e=>show(e.currentTarget.open)}>
   <summary><ShieldCheck/> Permissions & privacy <ChevronRight/></summary>
   <div className="stack">
    <label>Access mode
     <select value={mode} onChange={e=>choose(e.target.value as AccessMode)}>
      {(['Restricted','Trusted sites','Browser Autopilot'] as AccessMode[]).map(v=><option key={v} value={v}>{v}</option>)}
     </select>
    </label>
    <p>{mode==='Restricted'?'One pinned tab on its current origin.':mode==='Trusted sites'?'Persistent access for selected origins.':'Persistent broad HTTP/HTTPS access for routine Siri and ExperienceAI browser tasks.'}</p>
    {mode!==p.mode&&<p className="pending-mode">Selected: {mode} · Active: {p.armed?p.mode:'Disabled'}. Click Apply to update Chrome permissions.</p>}
    <button disabled={working} onClick={()=>authorize(mode)}>{mode==='Browser Autopilot'?'Enable & Authorize Browser Autopilot':'Apply '+mode}</button>
    {p.origins.length>0&&<div className="chips">{p.origins.map(o=><span key={o}>{o}</span>)}</div>}
    <label>Task glow and click cursor<input type="checkbox" checked={p.overlay} onChange={()=>config({overlay:!p.overlay})}/></label>
    <label>Share commands & labels with AI<input type="checkbox" checked={p.share} onChange={()=>config({share:!p.share})}/></label>
    <label>Tab capture<select value={p.capture} onChange={e=>config({capture:e.target.value})}>{['Off','On demand','Change-gated'].map(v=><option key={v}>{v}</option>)}</select></label>
    <button onClick={()=>act('revoke')}>Revoke all sites & clear history</button>
   </div>
  </details>}

  <form onSubmit={e=>{e.preventDefault();if(!inactive&&text.trim()){void act('run',{text});input('')}}}>
   <input disabled={inactive} value={text} onChange={e=>input(e.target.value)} maxLength={400} placeholder="Ask EXPaiBr or type a command…" aria-label="Command"/>
   <button title="Execute" disabled={inactive||!text.trim()}><ArrowUp/></button>
  </form>

  {s.approval&&<div className="notice">{s.approval}<button onClick={()=>act('approve')}>Approve once</button></div>}
  {(error||s.error)&&<div className="notice">{error||s.error}{s.error&&<p>Backend: {s.executionBackend}{s.lastErrorCode?' · Error: '+s.lastErrorCode:''} · Last verified: {s.steps[s.index-1]?.op||'none'} · Remaining: {s.steps.slice(s.index).map(a=>a.op).join(', ')||s.objective}</p>}</div>}

  {(working||p.armed)&&<nav className="flex items-center gap-2">
   <button disabled={!s.running||!!s.approval} onClick={()=>act(s.phase==='Paused'?'resume':'pause')}>{s.phase==='Paused'?<><Play/> Resume</>:<><Pause/> Pause</>}</button>
   <button disabled={!s.running} onClick={()=>act('cancel')}><X/>Cancel</button>
   <button className="stop" onClick={()=>act('stop')} title="Emergency stop"><OctagonX/>Stop</button>
  </nav>}

  {s.result&&!s.taskActive&&<pre>{s.result}</pre>}

  {panel&&<>
   <article><h2><Activity/>Execution timeline</h2>
    {!s.steps.length&&!s.events.length&&<p>Verified steps will appear here when Siri or ExperienceAI runs a browser task.</p>}
    {s.steps.map((a,i)=><motion.div className={'step '+(i<s.index?'done':'')} key={i} animate={{opacity:i>s.index?.48:1,x:i<s.index?3:0}}>{i<s.index?<Check/>:<span>{i+1}</span>}{stepLabel(a.op)} {'target'in a?a.target:''}<small>{i<s.index?'Verified':i===s.index?s.phase:'Planned'}</small></motion.div>)}
    {s.events.length>0&&<p>{s.events.slice(-10).join(' → ')}</p>}
    {s.learned&&<p>Workflow signature revalidated</p>}
   </article>
   <article><h2><Eye/>Browser observation</h2>
    <p>{ev?.url||p.origin||'No active observation'}</p>
    {ev&&<><p>{s.loading?'Loading':'Ready'} · {ev.dialogs} dialogs · DOM · Capture {p.capture} ({s.frames})</p>
     <div className="chips">{ev.controls.slice(0,10).map(c=><span key={c.id}>{c.role} · {c.name}</span>)}</div>
     <p>Query {ev.queryMs.toFixed(1)} ms · Ready {ev.readyMs.toFixed(1)} ms · Action {ev.actionMs.toFixed(1)} ms · Verify {ev.verifyMs.toFixed(1)} ms{ev.transitionMs?' · Transition '+ev.transitionMs+' ms':''}</p></>}
   </article>
   <article><h2><RefreshCw/>Providers</h2>
    <p>Protocol: {s.protocolVersion?'v'+s.protocolVersion:'Not verified'} · Active: {providerList.length?providerList.join(', '):'none'}</p>
    <p>Last provider: {s.provider}</p>
    {s.usage.map((u,i)=><p key={i}>{u.provider} · {u.ms} ms · {u.tokens} tokens{u.cost?' · ₹'+u.cost.toFixed(4):''}</p>)}
   </article>
   <details><summary><Terminal/> Advanced diagnostics <ChevronRight/></summary>
    <div className="stack">
     <p>Local host: {s.connected?'Connected ('+s.nativeMs+' ms)':'Disconnected'}</p>
     <p>VPS WebSocket: {s.vpsConnected?'Connected ('+s.vpsMs+' ms)':'Disconnected'}</p>
     <p>Protocol compatible: {s.vpsProtocolCompatible?'Yes (v'+s.protocolVersion+')':'No'}</p>
     <p>Broad host permission: {p.autopilotGranted?'Granted':'Not granted'}</p>
     <p>Active mode: {p.mode} · Armed: {String(p.armed)}</p>
     <p>Execution backend: {s.executionBackend}{s.lastErrorCode?' · Last error code: '+s.lastErrorCode:''}</p>
     <p>Diagnostic: {s.serverDiagnostic||'Healthy'}</p>
     <button onClick={()=>act('probe')}>Re-probe VPS capabilities</button>
    </div>
   </details>
   <article><h2><History/>Recent tasks</h2>{s.history.length?s.history.map((v,i)=><p key={i}>{v}</p>):<p>No tasks in this session.</p>}</article>
  </>}
 </main></MotionConfig>
}
export function mount(panel:boolean){createRoot(document.getElementById('root')!).render(<App panel={panel}/>)}
