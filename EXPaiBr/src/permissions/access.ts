import {site,allowed,clean,type Settings,type AccessMode} from '../browser/schema.ts'
export const host=(origin:string)=>new URL(origin).protocol+'//'+new URL(origin).hostname+'/*'
export const broad=['http://*/*','https://*/*']

export async function hasBroadPermission(){
 try{return await chrome.permissions.contains({origins:broad})}catch{return false}
}

export async function check(p:Settings,id:number){
 const t=await chrome.tabs.get(id)
 if(!allowed(p,id,t.url||'',t.incognito))throw Error('Tab is outside your permissions. Authorize it from the toolbar.')
 return t
}

export async function list(p:Settings){
 const tabs=await chrome.tabs.query({})
 return tabs
  .filter(t=>t.id!=null&&allowed(p,t.id,t.url||'',t.incognito))
  .map(t=>({id:t.id!,title:clean(t.title||''),origin:site(t.url),active:!!t.active}))
}

export async function findAuthorizedTabByTarget(p:Settings,targetOrUrl:string){
 const raw=targetOrUrl.trim()
 if(!raw)return undefined
 const needle=raw.toLowerCase()
 const wantOrigin=site(raw)
 let wantHost=''
 try{if(wantOrigin)wantHost=new URL(wantOrigin).hostname.replace(/^www\./i,'').toLowerCase()}catch{}
 const tabs=await chrome.tabs.query({})
 const auth=tabs.filter(t=>t.id!=null&&allowed(p,t.id,t.url||'',t.incognito))
 if(wantOrigin){
  const byOrigin=auth.find(t=>site(t.url)===wantOrigin)
  if(byOrigin)return byOrigin
  if(wantHost){
   const byHost=auth.find(t=>{
    try{return new URL(t.url||'').hostname.replace(/^www\./i,'').toLowerCase()===wantHost}catch{return false}
   })
   if(byHost)return byHost
  }
 }
 const exactTitle=auth.find(t=>clean(t.title||'').toLowerCase()===needle)
 if(exactTitle)return exactTitle
 return auth.find(t=>{
  const title=clean(t.title||'').toLowerCase()
  const origin=site(t.url).toLowerCase()
  let host=''
  try{if(origin)host=new URL(origin).hostname.replace(/^www\./i,'')}catch{}
  return title.includes(needle)||host===needle||host.startsWith(needle+'.')||origin.includes(needle)
 })
}

export async function active(){
 return (await chrome.tabs.query({active:true,lastFocusedWindow:true}))[0]
}

export function describeTabStatus(p:Settings,tab?:chrome.tabs.Tab){
 if(!tab)return 'No tab selected'
 if(tab.incognito)return 'Incognito blocked'
 const origin=site(tab.url||'')
 if(!origin)return 'Not a web page'
 if(!p.armed)return 'Permission required'
 if(p.mode==='Browser Autopilot')return p.autopilotGranted?'Authorized':'Permission required'
 if(p.mode==='Trusted sites')return p.origins.includes(origin)?'Authorized':'Restricted'
 return p.tab===tab.id&&p.origin===origin?'Authorized':'Restricted'
}

export async function resolveTargetTab(p:Settings,allowCreateBackground=false,preferVisible=false){
 if(p.mode==='Restricted'){
  if(!p.tab)throw Error('Authorize a tab from the EXPaiBr toolbar icon first.')
  return check(p,p.tab)
 }
 if(p.tab){
  try{
   const current=await chrome.tabs.get(p.tab)
   if(current.id&&allowed(p,current.id,current.url||'',current.incognito))return current
  }catch{}
 }
 const focused=await active()
 if(focused?.id&&allowed(p,focused.id,focused.url||'',focused.incognito)){
  p.tab=focused.id;p.origin=site(focused.url)
  return focused
 }
 const all=await chrome.tabs.query({})
 const candidate=all.find(t=>t.id&&allowed(p,t.id,t.url||'',t.incognito))
 if(candidate?.id){
  p.tab=candidate.id;p.origin=site(candidate.url)
  return candidate
 }
 if(allowCreateBackground&&p.mode==='Browser Autopilot'&&p.autopilotGranted){
  if(preferVisible&&focused?.id&&!focused.incognito&&!site(focused.url||'')&&(!focused.url||/^(about:blank|(chrome|brave|edge|vivaldi|opera):\/\/newtab\/?)/i.test(focused.url))){
   p.tab=focused.id;p.origin=''
   return focused
  }
  const created=await chrome.tabs.create({active:preferVisible,url:'about:blank'})
  p.tab=created.id!;p.origin=''
  return created
 }
 throw Error('No authorized HTTP/HTTPS tab is open. Open a website or enable Browser Autopilot.')
}

export async function arm(p:Settings,mode:AccessMode){
 const t=await active()
 const origin=t&&!t.incognito?site(t.url):''
 if(mode==='Browser Autopilot'){
  const granted=await hasBroadPermission()
  if(!granted)throw Error('Broad HTTP/HTTPS host access was not granted by the browser.')
  Object.assign(p,{armed:true,mode:'Browser Autopilot',autopilotGranted:true})
  if(t?.id&&origin){p.tab=t.id;p.origin=origin}
  else{p.tab=0;p.origin=''}
  return origin?clean(t?.title||''):''
 }
 if(!t?.id||!origin||t.incognito)throw Error('Open a normal HTTP/HTTPS website and click the EXPaiBr toolbar icon first.')
 if(mode==='Trusted sites'&&!await chrome.permissions.contains({origins:[host(origin)]}))throw Error('Host access for '+origin+' was not granted.')
 Object.assign(p,{armed:true,mode,tab:t.id,origin,autopilotGranted:await hasBroadPermission()})
 if(mode==='Trusted sites')p.origins=[...new Set([...p.origins,origin])]
 return clean(t.title||'')
}
