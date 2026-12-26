import {clean,danger,sensitive,site,step,BrowserActionError,type Evidence,type Control,type ControlKind,type ControlLayer,type ControlRegion,type ControlState,type Heading,type LandmarkSummary,type ViewportInfo,type WorldStateSummary,type PlaybackState,type ReadinessState,type ScrollInfo,type StructuredData,type StructuredItem} from '../browser/schema.ts'
import {accessibleName,getAriaRole,hitTarget,dispatch,isElementVisible} from 'virtual:playwright-dom'
import {glow,settle,showClick,ownMutation} from '../animations/overlay'
const world=globalThis as typeof globalThis & {expInstalled?:boolean}
const privateZone='[hidden],[inert],[aria-hidden=true],textarea,[contenteditable],input:not([type=search]):not([type=text]):not([type=button]):not([type=submit]),[autocomplete^=cc-],[autocomplete*=password],form:has(input[type=password],input[autocomplete^=cc-])'
const selector='a[href],a:not([href]),a:has(img[alt]),[role=link]:has(img[alt]),button,input,select,summary,video,audio,[role=button],[role=tab],[role=link],[role=searchbox],[role=combobox],[role=textbox],[role=menuitem],[role=option],[role=gridcell] a,[aria-expanded],[aria-haspopup],[tabindex="0"],[data-uia],[data-uia*="card" i],[data-uia*="title" i],[data-testid*="card" i],[data-testid*="title" i],[class*="title-card" i],[class*="slider-refocus" i]'
const searchTriggerRe=/\bsearch\b|search[-_ ]?(tab|btn|button|icon|launcher|toggle|trigger)|magnifying/i
const searchInputRe=/\b(search|find|query|titles?|genres?|filter)\b/i
const interactiveUiaRe=/(?:button|launcher|toggle|input|link|profile|search|play|tab|card|item|option|menu)/i
const genericProfileRe=/^(manage profiles|add profile|account|account menu|profile|profile menu|user menu|settings menu|who's watching\??|switch profiles?|sign out|log out|help center|transfer profile)$/i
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

// Reuse root traversal only during a synchronous, read-only observation.
let observationRoots:Array<Document|ShadowRoot>|undefined
function queryAllDeep<T extends Element=HTMLElement>(q:string,limit=500):T[]{
 const out:T[]=[]
 for(const root of observationRoots??collectRoots()){
  try{
   const nodes=root.querySelectorAll<T>(q)
   for(let i=0;i<nodes.length&&out.length<limit;i++)out.push(nodes[i])
  }catch{}
  if(out.length>=limit)break
 }
 return out
}

function visible(e:Element){
 if(!e.isConnected||e.closest(privateZone)||!e.checkVisibility({checkOpacity:true,checkVisibilityCSS:true}))return false
 const r=e.getBoundingClientRect()
 if(r.width<=0||r.height<=0)return false
 return !sensitive.test([e.id,e.getAttribute('name'),e.getAttribute('autocomplete'),e.getAttribute('placeholder'),e.getAttribute('aria-label'),e.getAttribute('data-uia'),e.getAttribute('data-testid')].join(' '))
}
function role(e:HTMLElement){
 return e.getAttribute('role')||({A:'link',BUTTON:'button',SELECT:'combobox',INPUT:e.getAttribute('type')||'textbox'} as Record<string,string>)[e.tagName]||getAriaRole(e)||e.localName
}
function humanizeHint(raw:string|null|undefined):string{
 if(!raw)return ''
 const trimmed=raw.trim()
 if(!trimmed||trimmed.length>64||sensitive.test(trimmed))return ''
 // Skip opaque generated hashes/IDs.
 if(/^[a-f0-9]{16,}$/i.test(trimmed)||/^[a-z0-9]{20,}$/i.test(trimmed))return ''
 if(/search.*(?:launcher|button|btn|icon|toggle|tab|trigger)/i.test(trimmed))return 'Search'
 if(/search.*input/i.test(trimmed))return 'Search input'
 if(/\bplay[-_ ]?button\b/i.test(trimmed))return 'Play'
 const words=trimmed.replace(/([a-z])([A-Z])/g,'$1 $2').replace(/[-_+.:]+/g,' ').replace(/\s+/g,' ').trim()
 if(!words||words.length<2||sensitive.test(words))return ''
 return words.charAt(0).toUpperCase()+words.slice(1)
}
function name(e:HTMLElement){
 const root=e.getRootNode() as Document|ShadowRoot
 const byId=(id:string)=>(root&&'getElementById' in root?root.getElementById(id):null)||document.getElementById(id)
 const labelledBy=e.getAttribute('aria-labelledby')?.split(/\s+/).map(id=>(byId(id) as HTMLElement|null)?.innerText).join(' ')
 const direct=clean(labelledBy||e.getAttribute('aria-label')||(e as HTMLInputElement).labels?.[0]?.innerText||e.getAttribute('placeholder')||(e instanceof HTMLSelectElement?'':e.innerText)||e.title||(e instanceof HTMLMediaElement?e.localName:''),100)
 if(direct)return direct
 const aria=clean(accessibleName(e),100)
 if(aria)return aria
 const fallbackText=e.querySelector('.fallback-text,[class*="fallback-text" i]')?.textContent
 const svgTitle=e.querySelector('svg title')?.textContent
 const childLabel=e.querySelector('svg[aria-label],[aria-label]')?.getAttribute('aria-label')
 const imgAlt=e.querySelector('img[alt]')?.getAttribute('alt')
 const fromChild=clean(fallbackText||svgTitle||childLabel||imgAlt||'',100)
 if(fromChild)return fromChild
 const srOnly=e.querySelector('.sr-only,.visually-hidden,[class*="sr-only"],[class*="visually-hidden"]')
 const srText=srOnly?clean(srOnly.textContent||'',80):''
 if(srText)return srText
 return clean(humanizeHint(e.getAttribute('data-uia'))||humanizeHint(e.getAttribute('data-testid'))||humanizeHint(e.getAttribute('name'))||humanizeHint(e.id),100)
}
function isInteractive(e:HTMLElement):boolean{
 const tag=e.tagName
 if(tag==='A'||tag==='BUTTON'||tag==='INPUT'||tag==='SELECT'||tag==='SUMMARY'||tag==='VIDEO'||tag==='AUDIO')return true
 const r=e.getAttribute('role')
 if(r==='button'||r==='tab'||r==='link'||r==='searchbox'||r==='combobox'||r==='textbox'||r==='menuitem'||r==='option')return true
 if(e.hasAttribute('aria-expanded')||e.hasAttribute('aria-haspopup'))return true
 if(e.getAttribute('tabindex')==='0')return true
 const uia=e.getAttribute('data-uia')
 if(uia&&interactiveUiaRe.test(uia))return true
 try{if(getComputedStyle(e).cursor==='pointer')return true}catch{}
 return false
}
function isEditableSearchInput(e:HTMLElement):boolean{
 if(!visible(e)||e.matches(':disabled,[aria-disabled=true]'))return false
 const isInput=e instanceof HTMLInputElement&&(e.type==='search'||e.type==='text'||!e.type)&&!e.readOnly
 const isRole=e.getAttribute('role')==='searchbox'||e.getAttribute('role')==='combobox'
 if(!isInput&&!isRole)return false
 if(e instanceof HTMLInputElement&&e.type==='search')return true
 if(e.getAttribute('role')==='searchbox')return true
 const hints=[
  name(e),
  e.getAttribute('placeholder'),
  e.getAttribute('aria-label'),
  e.getAttribute('name'),
  e.id,
  e.getAttribute('data-uia'),
  e.getAttribute('data-testid'),
  e.className
 ].join(' ')
 if(searchInputRe.test(hints))return true
 return !!e.closest('[role=search],[class*="search" i],[data-uia*="search" i],[data-testid*="search" i]')
}
function isSearchTrigger(e:HTMLElement):boolean{
 if(!visible(e)||e.matches(':disabled,[aria-disabled=true]'))return false
 if(e instanceof HTMLInputElement&&e.type!=='button'&&e.type!=='submit')return false
 if(e.getAttribute('role')==='searchbox'||e.getAttribute('role')==='textbox')return false
 const hints=[
  name(e),
  e.title,
  e.getAttribute('aria-label'),
  e.getAttribute('data-uia'),
  e.getAttribute('data-testid'),
  e.getAttribute('class'),
  e.querySelector('svg title')?.textContent,
  e.querySelector('svg[aria-label]')?.getAttribute('aria-label')
 ].join(' ')
 return searchTriggerRe.test(hints)
}
function controlKind(e:HTMLElement):ControlKind|undefined{
 if(isEditableSearchInput(e))return 'search_input'
 if(isSearchTrigger(e))return 'search_trigger'
 const n=name(e).toLowerCase()
 const uia=(e.getAttribute('data-uia')||'').toLowerCase()
 if(uia.includes('profile')||/\bprofile\b/.test(n)||e.closest('.profile-link,.profile-icon,.profiles-gate-container .profile,[data-profile-name]'))return 'profile'
 if(/^(play|resume|watch|watch now|next episode|play next episode|continue watching)$/.test(n)||/\bplay[-_ ]?(?:button|btn)\b/.test(uia))return 'play'
 return undefined
}
const localFilterRe=/\b(filter|find\s+a\s+repositor|find\s+in|your\s+repositor|filter\s+by|narrow|quick\s+filter)\b/i
function classifySearchScope(e:HTMLElement):'global'|'local_filter'|undefined{
 const k=isEditableSearchInput(e)?'search_input':isSearchTrigger(e)?'search_trigger':undefined
 if(!k)return undefined
 const hints=[
  name(e),
  e.getAttribute('placeholder'),
  e.getAttribute('aria-label'),
  e.getAttribute('data-testid'),
  e.getAttribute('name'),
  e.id
 ].join(' ')
 if(localFilterRe.test(hints))return 'local_filter'
 const inGlobalLandmark=!!e.closest('header,nav,[role=search],[role=banner]')
 const inAside=!!e.closest('aside,[role=complementary]')
 if(inAside&&!inGlobalLandmark)return 'local_filter'
 const nearHeading=e.closest('section,div,form')?.querySelector('h1,h2,h3,h4,[role=heading]')
 if(!inGlobalLandmark&&nearHeading&&/\b(top\s+repositories|your\s+repositories|recent|filter)\b/i.test(nearHeading.textContent||''))return 'local_filter'
 return inGlobalLandmark||e.getAttribute('role')==='searchbox'||(e instanceof HTMLInputElement&&e.type==='search')?'global':'local_filter'
}
function findSearchInput():HTMLInputElement|undefined{
 const all=queryAllDeep<HTMLElement>(selector,600)
 let localFallback:HTMLInputElement|undefined
 for(const e of all){
  if(!(e instanceof HTMLInputElement)||!isEditableSearchInput(e))continue
  if(classifySearchScope(e)==='global')return e
  if(!localFallback)localFallback=e
 }
 // Prefer a global header search trigger over a local sidebar/dashboard filter input.
 if(localFallback&&findSearchTrigger('global'))return undefined
 return localFallback
}
function findSearchTrigger(requiredScope?:'global'):HTMLElement|undefined{
 const all=queryAllDeep<HTMLElement>(selector,600)
 let fallback:HTMLElement|undefined
 for(const e of all){
  if(!isSearchTrigger(e))continue
  if(requiredScope&&classifySearchScope(e)!==requiredScope)continue
  if(e.tagName==='BUTTON'||e.getAttribute('role')==='button'||e.getAttribute('role')==='tab')return e
  if(!fallback)fallback=e
 }
 return fallback
}
function candidates(){
 const raw=queryAllDeep<HTMLElement>(selector,600).filter(e=>visible(e)&&!e.matches(':disabled,[aria-disabled=true]')&&isInteractive(e)&&name(e))
 const labels=new Map(raw.map(el=>[el,name(el).toLowerCase()]))
 const wrappers=new Set<Element>()
 for(const el of raw){
  for(let parent=el.parentElement;parent;parent=parent.parentElement){
   if(labels.get(parent)===labels.get(el))wrappers.add(parent)
  }
 }
 return raw.filter(el=>!wrappers.has(el))
}
function detectLayer(e:Element):ControlLayer|undefined{
 if(e.closest('dialog:modal,[aria-modal="true"],[role=dialog],[role=alertdialog]'))return 'dialog'
 if(e.closest('[role=menu],[role=menubar],[role=listbox]'))return 'menu'
 try{if(e.closest('[popover]:popover-open,[data-popover]'))return 'popover'}catch{}
 return undefined
}
function detectLandmark(e:Element):string|undefined{
 const node=e.closest('nav,main,header,aside,footer,form,[role=navigation],[role=main],[role=banner],[role=complementary],[role=contentinfo],[role=search],[role=dialog],[role=menu]')
 if(!node)return undefined
 const r=node.getAttribute('role')
 if(r)return r
 return ({NAV:'navigation',MAIN:'main',HEADER:'banner',ASIDE:'complementary',FOOTER:'contentinfo',FORM:'form'} as Record<string,string>)[node.tagName]
}
function detectGroup(e:Element):string|undefined{
 let cur:Element|null=e.parentElement
 let depth=0
 while(cur&&cur!==document.body&&depth++<8){
  if(cur.matches('section,article,form,fieldset,tr,[role=group],[role=region],[role=row],[role=listitem],[role=dialog],[role=menu]')){
   const aria=cur.getAttribute('aria-label')
   if(aria){const g=clean(aria,60);if(g)return g}
   const heading=cur.querySelector(':scope > legend,:scope > h1,:scope > h2,:scope > h3,:scope > h4,:scope > [role=heading],:scope > th[scope=row],:scope > [role=rowheader]')
   if(heading&&visible(heading)){
    const g=clean((heading as HTMLElement).innerText||heading.textContent||'',60)
    if(g)return g
   }
  }
  cur=cur.parentElement
 }
 return undefined
}
function isHoverPreviewCard(el:Element):boolean{
 if(el.matches('.bob-card,[class*="mini-modal" i],[data-uia*="mini-modal" i]'))return true
 if(el.matches('[class*="previewModal" i]')&&!el.matches('[class*="detail-modal" i]')&&!el.querySelector('[class*="detail-modal" i]'))return true
 if(!el.matches('dialog:modal')){
  const r=el.getBoundingClientRect()
  if(r.width<window.innerWidth*0.45&&r.height<window.innerHeight*0.55&&!!el.querySelector('button[aria-label*="expand" i],button[aria-label*="More info" i],button[data-uia*="expand" i]'))return true
 }
 return false
}
function activeModalRoot():Document|Element{
 let root:Document|Element=document
 for(const el of queryAllDeep<HTMLElement>('dialog:modal,[aria-modal="true"]:is(dialog,[role=dialog],[role=alertdialog])',20)){
  if(!visible(el)||isHoverPreviewCard(el))continue
  if(!el.matches('dialog:modal')){
   try{if(getComputedStyle(el).pointerEvents==='none')continue}catch{}
   const r=el.getBoundingClientRect()
   if(r.width<80||r.height<40)continue
  }
  if(root instanceof Document||root.contains(el))root=el
 }
 return root
}
function extractDialogText(el:Element):string|undefined{
 if(!(el instanceof HTMLElement))return undefined
 const parts:string[]=[]
 const label=el.getAttribute('aria-label')
 if(label)parts.push(clean(label,80))
 const walker=document.createTreeWalker(el,NodeFilter.SHOW_TEXT)
 let node:Node|null,seen=0,rem=200
 while((node=walker.nextNode())&&seen++<120&&rem>0){
  const pe=node.parentElement
  if(!pe||pe.closest('input[type=password],script,style,[hidden],[aria-hidden=true]')||!visible(pe))continue
  const t=clean(node.textContent||'',Math.min(rem,80))
  if(t&&!parts.includes(t)){parts.push(t);rem-=t.length+1}
 }
 const joined=parts.filter(Boolean).join(' ')
 return joined||undefined
}
const protectedDialogRe=/\b(?:sign\s*in|log\s*in|password|passcode|captcha|verify\s+you\s+are\s+human|payment|billing|credit\s*card|delete\s+account|are\s+you\s+sure|confirm\s+(?:purchase|order|delete|payment))\b/i
const safeModalCloseRe=/^(?:close|dismiss|not now|no thanks|skip|cancel|back|exit|close modal|close dialog|close preview|got it|ok)$/i
function isProtectedDialog(modal:Element):boolean{
 if(isProfileChooserActive())return true
 if(modal.querySelector('input[type="password"]'))return true
 const txt=extractDialogText(modal)||''
 return protectedDialogRe.test(txt)
}
function findSafeModalClose(modal:Element):HTMLElement|undefined{
 const btns=Array.from(modal.querySelectorAll<HTMLElement>('button,[role=button]'))
 for(const btn of btns){
  if(!visible(btn)||btn.matches(':disabled,[aria-disabled=true]'))continue
  const label=name(btn)
  const uia=(btn.getAttribute('data-uia')||'').toLowerCase()
  const aria=(btn.getAttribute('aria-label')||'').toLowerCase()
  if(sensitive.test(label)||danger.test(label))continue
  if(safeModalCloseRe.test(label)||uia.includes('close')||aria.includes('close'))return btn
 }
 return undefined
}
async function dismissStaleModal(modal:Element,signal:AbortSignal):Promise<boolean>{
 if(isProtectedDialog(modal))return false
 if(modal instanceof HTMLDialogElement&&modal.open){
  modal.close()
 }else{
  const closeBtn=findSafeModalClose(modal)
  if(closeBtn){
   const r=closeBtn.getBoundingClientRect()
   dispatch(closeBtn,'click',{clientX:r.left+r.width/2,clientY:r.top+r.height/2,detail:1})
  }else{
   for(const tgt of [modal,document] as EventTarget[]){
    tgt.dispatchEvent(new KeyboardEvent('keydown',{key:'Escape',code:'Escape',keyCode:27,which:27,bubbles:true,cancelable:true}))
    tgt.dispatchEvent(new KeyboardEvent('keyup',{key:'Escape',code:'Escape',keyCode:27,which:27,bubbles:true}))
   }
  }
 }
 try{await wait(()=>activeModalRoot()!==modal,signal,1200)}catch{}
 return !(activeModalRoot() instanceof Element)
}
function readControlState(e:HTMLElement):ControlState|undefined{
 const st:ControlState={}
 let any=false
 if(document.activeElement===e){st.focused=true;any=true}
 const sel=e.getAttribute('aria-selected')
 if(sel==='true'||sel==='false'){st.selected=sel==='true';any=true}
 const exp=e.getAttribute('aria-expanded')
 if(exp==='true'||exp==='false'){st.expanded=exp==='true';any=true}
 if(e instanceof HTMLInputElement&&(e.type==='checkbox'||e.type==='radio')){st.checked=e.checked;any=true}
 const chk=e.getAttribute('aria-checked')
 if(chk==='true'||chk==='false'){st.checked=chk==='true';any=true}
 if(e.matches(':disabled,[aria-disabled=true]')){st.disabled=true;any=true}
 if(e instanceof HTMLInputElement&&['text','search'].includes(e.type)&&e.value&&!sensitive.test(e.value)){
  st.value=clean(e.value,60);any=true
 }else if(e instanceof HTMLSelectElement&&e.selectedOptions[0]){
  const v=clean(e.selectedOptions[0].text||e.value,60)
  if(v){st.value=v;any=true}
 }
 return any?st:undefined
}
function readDescription(e:HTMLElement):string|undefined{
 const root=e.getRootNode() as Document|ShadowRoot
 const byId=(id:string)=>(root&&'getElementById' in root?root.getElementById(id):null)||document.getElementById(id)
 const desc=e.getAttribute('aria-describedby')?.split(/\s+/).map(id=>(byId(id) as HTMLElement|null)?.innerText).filter(Boolean).join(' ')
 const raw=clean(desc||e.title||'',100)
 if(!raw||raw.toLowerCase()===name(e).toLowerCase())return undefined
 return raw
}
function collectLandmarks():LandmarkSummary[]{
 const out:LandmarkSummary[]=[]
 const sel='nav,main,header,aside,footer,form,[role=navigation],[role=main],[role=banner],[role=complementary],[role=contentinfo],[role=search],[role=dialog],[role=menu]'
 for(const el of queryAllDeep<HTMLElement>(sel,40)){
  if(!visible(el))continue
  const roleName=el.getAttribute('role')||({NAV:'navigation',MAIN:'main',HEADER:'banner',ASIDE:'complementary',FOOTER:'contentinfo',FORM:'form'} as Record<string,string>)[el.tagName]||el.localName
  let label=clean(el.getAttribute('aria-label')||'',40)
  if(!label){
   const h=el.querySelector('h1,h2,h3,[role=heading]')
   if(h&&visible(h))label=clean((h as HTMLElement).innerText||h.textContent||'',40)
  }
  const count=el.querySelectorAll('a[href],button,input,select,[role=button],[role=link]').length
  out.push({role:roleName,label,count})
  if(out.length>=16)break
 }
 return out
}
function readViewport():ViewportInfo{
 return {
  width:innerWidth,
  height:innerHeight,
  scrollX:Math.round(scrollX),
  scrollY:Math.round(scrollY),
  pageWidth:Math.round(document.documentElement.scrollWidth),
  pageHeight:Math.round(document.documentElement.scrollHeight)
 }
}
function findScrollableContainers():HTMLElement[]{
 const out:HTMLElement[]=[]
 for(const el of queryAllDeep<HTMLElement>('main,section,article,div,[role=main],[role=region],[role=list],[role=feed]',300)){
  if(!visible(el))continue
  if(el.scrollHeight<=el.clientHeight+24)continue
  try{
   const ov=getComputedStyle(el).overflowY
   if(ov==='auto'||ov==='scroll'||ov==='overlay')out.push(el)
  }catch{}
  if(out.length>=12)break
 }
 return out.sort((a,b)=>(b.clientWidth*b.clientHeight)-(a.clientWidth*a.clientHeight))
}
function readScrollInfo():ScrollInfo{
 const maxScrollY=Math.max(0,Math.round(document.documentElement.scrollHeight-innerHeight))
 const curY=Math.round(scrollY)
 const containers=findScrollableContainers()
 return {
  atTop:curY<=4,
  atBottom:maxScrollY<=4||curY>=maxScrollY-8,
  scrollY:curY,
  maxScrollY,
  scrollableContainers:containers.length
 }
}
function extractObservedQuery(fallback?:string):string|undefined{
 try{
  const u=new URL(location.href)
  for(const key of ['q','k','query','search','search_query','term','phrase','keywords']){
   const val=u.searchParams.get(key)
   if(val&&val.trim())return clean(val.trim(),120)
  }
 }catch{}
 const input=findSearchInput()
 if(input?.value?.trim())return clean(input.value.trim(),120)
 return fallback?clean(fallback,120):undefined
}
function extractProfileMetrics():Record<string,string>{
 const metrics:Record<string,string>={}
 const re=/\b(\d[\d.,]*\s*[KMBkmb]?)\s+(followers?|following|posts?|subscribers?|stars?|forks?|watching|repositories|repos|likes?)\b/gi
 const sample=read('header,main,body',3200)
 let m:RegExpExecArray|null
 while((m=re.exec(sample))&&Object.keys(metrics).length<10){
  const rawKey=m[2].toLowerCase()
  const key=rawKey==='repos'?'repositories':rawKey.endsWith('s')||rawKey==='following'?rawKey:rawKey+'s'
  if(!metrics[key])metrics[key]=clean(m[1].trim(),24)
 }
 // Also handle label-first format e.g. "Followers: 132" or "Stars 71k"
 const rev=/\b(followers?|following|posts?|subscribers?|stars?|forks?|repositories)\s*[:\-–]?\s*(\d[\d.,]*\s*[KMBkmb]?)\b/gi
 while((m=rev.exec(sample))&&Object.keys(metrics).length<12){
  const rawKey=m[1].toLowerCase()
  const key=rawKey.endsWith('s')||rawKey==='following'?rawKey:rawKey+'s'
  if(!metrics[key])metrics[key]=clean(m[2].trim(),24)
 }
 return metrics
}
const trackingParamRe=/^(?:utm_[a-z0-9_]+|ref|ref_|pf_rd_[a-z0-9_]+|pd_rd_[a-z0-9_]+|qid|sr|sprefix|dib|dib_tag|crid|fbclid|gclid|mc_cid|mc_eid|tag|linkcode|camp|creative|creativeasin|th|psc|spm|s_kwcid|keywords)$/i
const noiseTextRe=/^(?:skip to (?:main )?content|keyboard shortcuts?|shift\s*\+\s*alt|alt\s*\+\s*[a-z/]|open menu|close menu|all departments|back to top|cookie (?:settings|preferences|policy)|accept all cookies|delivering to\b|select your address|hello,\s*sign in|account\s*&\s*lists|returns\s*&\s*orders|cart\s*\d*)$/i
const shortcutLineRe=/(?:shift\s*\+\s*alt\s*\+|press\s+(?:alt|ctrl|shift)\s*\+\s*[a-z]|keyboard\s+shortcuts?\s*(?:help|menu|opt))/i
const chromeRegionSel='header,nav,footer,[role=banner],[role=navigation],[role=contentinfo],#navbar,#navFooter,#shortcut-menu,.nav-a11y-shortcut,[data-component-type="s-header"]'
const mainRegionSel='main,[role=main],#search,.s-main-slot,[data-component-type="s-search-result"],#dp,#centerCol,#productDescription,#prodDetails,#technicalSpecifications_section_1,#productDetails_techSpec_section_1,.markdown-body,article,[role=article]'
const asideRegionSel='aside,[role=complementary],#ewc-content,#nav-flyout-ewc,#ewc-compact-body,[id*="ewc-"]'
const dialogRegionSel='dialog:modal,[aria-modal="true"],[role=dialog],[role=alertdialog]'
const alertRegionSel='[role=alert],[aria-invalid="true"],.error,.validation-error,.alert-danger,[data-testid*="error" i]'

function cleanUrl(raw:string):string{
 if(!raw||typeof raw!=='string')return ''
 const trimmed=raw.trim()
 if(!trimmed||trimmed.startsWith('javascript:')||trimmed.startsWith('#')||trimmed.startsWith('data:'))return ''
 if(!site(trimmed))return ''
 try{
  const u=new URL(trimmed)
  if(!/^https?:$/.test(u.protocol)||u.username||u.password)return ''
  // Reject Amazon/SPA redirect wrappers or CSS selector garbage in URLs.
  if(/[\s{}<>\\"]/.test(u.pathname))return ''
  if(u.pathname.includes('/gp/slredirect/')||u.pathname.includes('/sspa/click')){
   const embedded=u.searchParams.get('url')
   if(embedded){
    const decoded=decodeURIComponent(embedded)
    if(decoded.startsWith('/'))return cleanUrl(u.origin+decoded)
    return cleanUrl(decoded)
   }
  }
  const kept=new URLSearchParams()
  for(const [k,v] of u.searchParams.entries()){
   if(!trackingParamRe.test(k)&&!sensitive.test(k)&&!sensitive.test(v)&&v.length<=120){
    kept.append(k,v)
   }
  }
  const qs=kept.toString()
  // Normalize Amazon /dp/<ASIN>/ref=... paths cleanly.
  const path=u.pathname.replace(/\/ref=[^/]*.*$/i,'').slice(0,220)
  return (u.origin+path+(qs?'?'+qs:'')).slice(0,320)
 }catch{
  return ''
 }
}

function classifyRegion(el:Element):ControlRegion{
 if(el.closest(dialogRegionSel)||el.closest(alertRegionSel))return 'dialog'
 if(el.closest('#ewc-content,#nav-flyout-ewc,#ewc-compact-body,[id*="ewc-"]'))return 'aside'
 if(el.closest('[data-component-type="s-search-result"],#dp,#centerCol,#search,.s-main-slot,article,[role=article],main,[role=main],.markdown-body'))return 'main'
 if(el.closest(asideRegionSel))return 'aside'
 if(el.closest(chromeRegionSel))return 'chrome'
 return 'main'
}

function isNoiseText(text:string):boolean{
 const t=text.trim()
 if(!t)return true
 if(noiseTextRe.test(t))return true
 if(shortcutLineRe.test(t)&&t.length<180)return true
 if(/^[\d\s.,·|•\-–—:/()]+$/.test(t)&&t.length<=3)return true
 return false
}

const priceExtractRe=/(?:₹|Rs\.?|\$|€|£)\s?\d[\d,]*(?:\.\d{1,2})?(?![0-9])/i
const starExtractRe=/\b(\d[\d.,]*\s*[kKmM]?)\s*(?:stars?|★)/i
const ratingExtractRe=/\b([1-5](?:\.\d)?)\s*(?:out of 5|\/\s*5|stars?\b)/i
const vramExtractRe=/\b(\d{1,2}\s*GB\s*(?:GDDR\dX?|HBM\d?|DDR\d)?)\b/i
const coolingExtractRe=/\b((?:triple|dual|single|quad|2x?|3x?|two|three|one)[-\s]*(?:fan|axial(?:\s*-?\s*tech)?(?:\s*fan)?|torx(?:\s*fan)?)|windforce\s*\d*[xX]?\s*(?:cooling|fan)|liquid\s*cool(?:ed|er|ing)|aio\s*cool(?:ed|er)|blower\s*cool(?:ed|er)|vapor\s*chamber)\b/i
const specsExtractRe=/\b((?:PCIe?\s*\d\.\d|DisplayPort\s*\d\.\d[a-z]?|HDMI\s*\d\.\d[a-z]?|\d{3,4}\s*MHz|\d{2,3}\s*W\b|128[-\s]*bit|192[-\s]*bit|256[-\s]*bit|CUDA\s*Cores?\s*[:\-]?\s*\d{3,5}|DLSS\s*\d(?:\.\d)?))\b/gi

function readSpacedText(el:Element,maxLen=1600):string{
 const parts:string[]=[]
 let rem=maxLen,seen=0
 const walker=document.createTreeWalker(el,NodeFilter.SHOW_TEXT)
 let node:Node|null
 while((node=walker.nextNode())&&rem>0&&seen++<400){
  const pe=node.parentElement
  if(!pe||pe.closest('script,style,noscript,[hidden],[aria-hidden=true]'))continue
  const t=(node.textContent||'').replace(/\s+/g,' ').trim()
  if(!t)continue
  parts.push(t)
  rem-=t.length+1
 }
 return parts.join(' ').slice(0,maxLen)
}

function extractItemAttrs(text:string,extraText=''):Record<string,string>{
 const combined=(text+' '+extraText).slice(0,2200)
 const attrs:Record<string,string>={}
 const p=combined.match(priceExtractRe)
 if(p)attrs.price=clean(p[0],32)
 const v=combined.match(vramExtractRe)
 if(v)attrs.memory=clean(v[1],32)
 const c=combined.match(coolingExtractRe)
 if(c)attrs.cooling=clean(c[1],48)
 const r=combined.match(ratingExtractRe)
 if(r)attrs.rating=clean(r[1]+'/5',16)
 const st=combined.match(starExtractRe)
 if(st&&!r)attrs.stars=clean(st[1],24)
 const specHits:string[]=[]
 const seenSpec=new Set<string>()
 let sm:RegExpExecArray|null
 specsExtractRe.lastIndex=0
 while((sm=specsExtractRe.exec(combined))&&specHits.length<6){
  const tok=clean(sm[1],32)
  const k=tok.toLowerCase()
  if(tok&&!seenSpec.has(k)){seenSpec.add(k);specHits.push(tok)}
 }
 if(specHits.length)attrs.specs=specHits.join(', ')
 return attrs
}

function matchActionIdForRecord(controls:Control[],recordUrl:string,title:string):string|undefined{
 if(recordUrl){
  const byUrl=controls.find(c=>c.link&&cleanUrl(c.link)===recordUrl)
  if(byUrl)return byUrl.id
 }
 const tLower=title.toLowerCase().slice(0,60)
 if(tLower.length>=4){
  const byName=controls.find(c=>{
   const cn=c.name.toLowerCase()
   return c.role==='link'&&(cn===tLower||cn.includes(tLower)||tLower.includes(cn))
  })
  if(byName)return byName.id
 }
 return undefined
}

function extractStructuredData(target?:string,offset=0,limit=18,controls:Control[]=[]):StructuredData{
 const rawItems:StructuredItem[]=[]
 const needle=(target||'').toLowerCase().trim()
 const wantsChrome=/\b(account|cart|basket|sign\s*in|nav|menu|footer|header|orders?)\b/i.test(needle)
 const inMainRoot=document.querySelector('main,[role=main],#search,.s-main-slot,#dp,#centerCol,article,[role=article]')
 const rawNodes=queryAllDeep<HTMLElement>(
  '[data-component-type="s-search-result"],[data-asin]:not([data-asin=""]),article,[role=article],.product,.card,[data-result],[data-testid*="result" i],main li,[role=main] li,[role=listitem],table,form',
  260
 )
 const rawElementCount=rawNodes.length
 let filteredElementCount=0
 const seen=new Set<string>()
 const idCounters:Record<string,number>={}
 const nextId=(kind:StructuredItem['kind'])=>{
  const prefix=({product:'p',repo:'r',article:'a',table:'t',form:'f',doc:'d',card:'c',link:'l',profile:'u',pagination:'g',meta:'m'} as Record<string,string>)[kind]||'i'
  idCounters[prefix]=(idCounters[prefix]||0)+1
  return prefix+idCounters[prefix]
 }

 // 1. Product/detail page primary record (e.g. Amazon #dp/#centerCol or single item page with h1 + price/spec table).
 const detailRoot=document.querySelector<HTMLElement>('#dp,#centerCol,[itemtype*="Product" i]')
 if(detailRoot&&visible(detailRoot)&&!needle){
  const h1=detailRoot.querySelector<HTMLElement>('h1,#productTitle')||document.querySelector<HTMLElement>('main h1,h1')
  const h1Title=h1?clean((h1.innerText||h1.textContent||'').slice(0,160),140):''
  if(h1Title){
   const specContainer=document.querySelector<HTMLElement>('#productDetails_techSpec_section_1,#technicalSpecifications_section_1,#prodDetails,#productDescription,#feature-bullets,main')
   const detailText=clean(readSpacedText(detailRoot,1600),1600)
   const specText=specContainer?clean(readSpacedText(specContainer,1800),1800):''
   const attrs=extractItemAttrs(detailText,specText)
   const canonical=cleanUrl(location.href)
   const metaParts:string[]=[]
   for(const [k,v] of Object.entries(attrs)){if(k!=='price')metaParts.push(k+'='+v)}
   if(Object.keys(attrs).length>0){
    rawItems.push({
     id:nextId('product'),
     kind:'product',
     title:h1Title,
     ...(attrs.price?{value:attrs.price}:{}),
     ...(metaParts.length?{meta:clean(metaParts.join(' | '),180)}:{}),
     ...(canonical?{url:canonical}:{}),
     attrs,
     region:'main'
    })
    seen.add(canonical||h1Title.toLowerCase())
   }
  }
 }

 // 2. Repeated semantic cards, results, repos, articles, tables, forms.
 for(const el of rawNodes){
  if(!visible(el)){filteredElementCount++;continue}
  const region=classifyRegion(el)
  if(!wantsChrome&&(region==='chrome'||region==='aside')){filteredElementCount++;continue}
  if(inMainRoot&&!wantsChrome&&el.tagName==='LI'&&!el.closest(mainRegionSel)){filteredElementCount++;continue}
  // Skip tiny nav/icon items or nested wrappers whose parent is already captured as a search result card.
  if(el.hasAttribute('data-asin')&&el.closest('[data-component-type="s-search-result"]')&&el.getAttribute('data-component-type')!=='s-search-result'){filteredElementCount++;continue}
  const rawText=readSpacedText(el,600)
  if(!rawText||rawText.length<4||isNoiseText(rawText)||sensitive.test(rawText)){filteredElementCount++;continue}
  if(needle&&!rawText.toLowerCase().includes(needle)){filteredElementCount++;continue}

  if(el.tagName==='TABLE'){
   const headers=Array.from(el.querySelectorAll('th')).slice(0,8).map(th=>clean(th.innerText||'',32)).filter(Boolean)
   const rows=el.querySelectorAll('tr').length
   const cap=clean((el.querySelector('caption')?.innerText||headers.join(' | ')||'Table'),100)
   if(rows>=2&&!seen.has('table:'+cap.toLowerCase())){
    seen.add('table:'+cap.toLowerCase())
    const attrs=extractItemAttrs(rawText)
    if(headers.length)attrs.columns=headers.join(', ')
    attrs.rows=String(rows)
    rawItems.push({id:nextId('table'),kind:'table',title:cap,meta:clean(rawText.slice(0,180),180),attrs,region})
   }
   continue
  }
  if(el.tagName==='FORM'){
   const fields=Array.from(el.querySelectorAll<HTMLElement>('input:not([type=hidden]):not([type=password]),select,textarea'))
    .slice(0,10).map(f=>clean(name(f)||f.getAttribute('name')||f.getAttribute('placeholder')||f.localName,32)).filter(Boolean)
   if(fields.length===0){filteredElementCount++;continue}
   const fTitle=clean(el.getAttribute('aria-label')||el.querySelector('legend,h1,h2,h3')?.textContent||('Form: '+fields.slice(0,3).join(', ')),100)
   if(!seen.has('form:'+fTitle.toLowerCase())){
    seen.add('form:'+fTitle.toLowerCase())
    rawItems.push({
     id:nextId('form'),kind:'form',title:fTitle,
     meta:clean('Fields: '+fields.join(', '),160),
     attrs:{fields:fields.join(', ')},region
    })
   }
   continue
  }

  const text=clean(rawText.slice(0,480),280)
  if(!text||text.length<6){filteredElementCount++;continue}
  const link=el.querySelector<HTMLAnchorElement>('h1 a[href],h2 a[href],h3 a[href],a[href*="/dp/"],a[href]:not([href^="#"])')
  const titleEl=el.querySelector<HTMLElement>('h1,h2,h3,h4,[role=heading],[data-cy="title-recipe"] span,a[href*="/dp/"]')||link
  const title=clean((titleEl?.innerText||text.split(/[\n·|]/)[0]||'').slice(0,140),130)
  if(!title||title.length<3||isNoiseText(title)){filteredElementCount++;continue}
  const safeHref=link?cleanUrl(link.href):''
  const dedupeKey=safeHref||title.toLowerCase()
  if(seen.has(dedupeKey)){filteredElementCount++;continue}
  seen.add(dedupeKey)
  const attrs=extractItemAttrs(rawText)
  let kind:StructuredItem['kind']='card'
  if(attrs.price)kind='product'
  else if(attrs.stars)kind='repo'
  else if(el.tagName==='ARTICLE'||el.getAttribute('role')==='article')kind='article'
  else if(safeHref&&text.length<120)kind='link'
  const val=attrs.price?attrs.price:attrs.stars?attrs.stars+' stars':undefined
  const actionId=matchActionIdForRecord(controls,safeHref,title)
  rawItems.push({
   id:nextId(kind),
   kind,
   title,
   ...(val?{value:val}:{}),
   ...(text!==title?{meta:clean(text,180)}:{}),
   ...(safeHref?{url:safeHref}:{}),
   ...(Object.keys(attrs).length?{attrs}:{}),
   ...(actionId?{actionId}:{}),
   region
  })
 }

 const totalCount=rawItems.length
 const safeOffset=Math.max(0,Math.min(offset||0,totalCount))
 const safeLimit=Math.max(1,Math.min(limit||18,30))
 const items=rawItems.slice(safeOffset,safeOffset+safeLimit)
 const truncated=safeOffset+items.length<totalCount

 const profileMetrics=extractProfileMetrics()
 const pagination:string[]=[]
 for(const p of queryAllDeep<HTMLElement>('nav[aria-label*="pag" i] a,nav[aria-label*="pag" i] button,a[rel="next"],a[rel="prev"],a.s-pagination-next,button,a',180)){
  if(pagination.length>=6||!visible(p))continue
  const lbl=clean(name(p),40)
  if(/^(next|previous|prev|load more|show more|more results)$/i.test(lbl)||p.getAttribute('rel')==='next'){
   if(lbl&&!pagination.includes(lbl))pagination.push(lbl)
  }
 }
 const metadata:Record<string,string>={}
 for(const meta of document.querySelectorAll('meta[name="description"],meta[property="og:title"],meta[property="og:description"]')){
  const k=meta.getAttribute('name')||meta.getAttribute('property')||''
  const v=clean(meta.getAttribute('content')||'',160)
  if(k&&v)metadata[k]=v
 }
 return {
  items,
  totalCount,
  offset:safeOffset,
  truncated,
  rawElementCount,
  filteredElementCount,
  ...(Object.keys(profileMetrics).length?{profileMetrics}:{}),
  ...(pagination.length?{pagination}:{}),
  ...(Object.keys(metadata).length?{metadata}:{})
 }
}
function hashSummary(s:string):string{
 let h=2166136261
 for(let i=0;i<s.length;i++){h^=s.charCodeAt(i);h=Math.imul(h,16777619)}
 return (h>>>0).toString(16).padStart(8,'0')
}
function computeElementIdentity(e:HTMLElement):string{
 const anchor=e.closest('a[href]') as HTMLAnchorElement|null
 const rawHref=anchor?cleanUrl(anchor.href):''
 return hashSummary([
  role(e),
  name(e).toLowerCase(),
  classifyRegion(e),
  detectGroup(e)||'',
  detectLandmark(e)||'',
  detectLayer(e)||'',
  rawHref
 ].join('|'))
}
let lastMainItems:HTMLElement[]=[]
function isOccluded(e:HTMLElement):boolean{
 const r=e.getBoundingClientRect()
 const cx=r.x+r.width/2,cy=r.y+r.height/2
 if(r.width<3||r.height<3||cx<0||cy<0||cx>=innerWidth||cy>=innerHeight)return false
 return !hitTarget(e,cx,cy)
}
function buildControls():{controls:Control[],deltaCount:number,rawElementCount:number,filteredElementCount:number}{
 refs.clear()
 const modal=activeModalRoot()
 const all=candidates()
 const chooser=isProfileChooserActive()
 const rawElementCount=all.length
 let filteredElementCount=0
 const rank=(e:HTMLElement):number=>{
  const layer=detectLayer(e)
  if(modal instanceof Element&&modal.contains(e))return 0
  if(layer==='dialog'||e.closest(alertRegionSel))return 0
  if(layer==='menu'||layer==='popover')return 1
  const k=controlKind(e)
  const region=classifyRegion(e)
  const scope=k?classifySearchScope(e):undefined
  if(k==='search_input'&&scope==='global')return 2
  if(k==='search_input')return 3
  if(k==='search_trigger'&&scope==='global')return 3
  if(k==='search_trigger')return 4
  if(k==='play')return 4
  if(k==='profile'&&chooser)return 5
  if(k==='profile'&&region==='chrome')return 11
  const n=name(e)
  if(/^(next|previous|prev|load more|show more|more results)$/i.test(n)||e.getAttribute('rel')==='next')return 5
  if(region==='main'){
   if(e.tagName==='INPUT'||e.tagName==='SELECT'||e.getAttribute('role')==='searchbox')return 6
   if(e.tagName==='BUTTON'||e.getAttribute('role')==='button'||e.getAttribute('role')==='tab')return 7
   return 8
  }
  if(region==='aside')return 10
  return 11
 }
 const sorted=all.map((e,i)=>({e,r:rank(e),i})).sort((a,b)=>a.r-b.r||a.i-b.i).map(x=>x.e)
 const nextKeys=new Set<string>()
 const controls:Control[]=[]
 const duplicates=new Map<string,Control>()
 const nextMainItems:HTMLElement[]=[]
 let deltaCount=0
 for(const e of sorted){
  const n=name(e),r=role(e)
  const k=profileOption(e,chooser)?'profile':controlKind(e)
  const region=classifyRegion(e)
  // Filter pure keyboard-shortcut/decorative chrome controls unless inside a dialog or global search.
  if(region==='chrome'&&!k&&isNoiseText(n)){filteredElementCount++;continue}
  const layer=detectLayer(e),landmark=detectLandmark(e),group=detectGroup(e)
  const cleanHref=e instanceof HTMLAnchorElement?cleanUrl(e.href):''
  const dedupeKey=[r,n.toLowerCase(),group||'',layer||'',cleanHref].join('|')
  const duplicate=duplicates.get(dedupeKey)
  if(duplicate){
   duplicate.ambiguous=true
   filteredElementCount++
   continue
  }
  const id='e'+(controls.length+1)
  const elId=computeElementIdentity(e)
  const searchScope=k?classifySearchScope(e):undefined
  const desc=readDescription(e),st=readControlState(e)
  const key=[r,n.toLowerCase(),group||'',layer||''].join('|')
  nextKeys.add(key)
  const isNew=previousControlUrl===location.href&&previousControlKeys.size>0&&!previousControlKeys.has(key)
  if(isNew)deltaCount++
  if(region==='main'&&(r==='link'||r==='button')&&!danger.test(n)&&nextMainItems.length<20)nextMainItems.push(e)
  refs.set(id,{e,name:n,role:r,url:location.href,href:e.getAttribute('href'),group,layer,kind:controlKind(e),region,elementIdentity:elId})
  const rect=profileOption(e,chooser)?e.getBoundingClientRect():undefined
  controls.push({
   id,elementIdentity:elId,name:n,role:r,
   ...(rect?{profilePosition:{x:rect.left,y:rect.top}}:{}),
   ...(e.matches(':hover')?{hovered:true}:{}),
   ...(k?{kind:k}:{}),
   ...(searchScope?{searchScope}:{}),
   region,
   ...(desc?{description:desc}:{}),
   ...(group?{group}:{}),
   ...(landmark?{landmark}:{}),
   ...(layer?{layer}:{}),
   ...(st?{state:st}:{}),
   ...(isNew?{isNew:true}:{}),
   ...(cleanHref?{link:cleanHref}:{})
  })
  duplicates.set(dedupeKey,controls[controls.length-1])
  if(controls.length>=64)break
 }
 lastMainItems=nextMainItems
 previousControlUrl=location.href
 previousControlKeys=nextKeys
 return {controls,deltaCount,rawElementCount,filteredElementCount}
}
function normalizeProfileLabel(raw:string):string|undefined{
 let s=clean(raw,64)
 if(!s)return undefined
 s=s.replace(/\s*[-–—|:]\s*(?:account|settings|profile|menu|switch).*$/i,'').trim()
 s=s.replace(/^(?:profile|active profile|current profile|account)\s*[:\-–—]\s*/i,'').trim()
 s=s.replace(/\s+profile$/i,'').trim()
 if(!s||s.length>40||genericProfileRe.test(s)||sensitive.test(s))return undefined
 return s
}
function detectActiveProfile():string|undefined{
 // 1. Explicit status badge (e.g. "Profile: AMIYA")
 for(const el of queryAllDeep<HTMLElement>('[role=status],[data-active-profile]',60)){
  if(!visible(el))continue
  const attr=el.getAttribute('data-active-profile')
  if(attr){const p=normalizeProfileLabel(attr);if(p)return p}
  const m=(el.innerText||el.textContent||'').match(/^\s*profile\s*:\s*([^\n|]{1,40})/i)
  if(m){const p=normalizeProfileLabel(m[1]);if(p)return p}
 }
 // 2. Profile/account header controls (e.g. aria-label="AMIYA - Account & Settings" or avatar img[alt="AMIYA"])
 if(isProfileChooserActive())return undefined
 for(const el of queryAllDeep<HTMLElement>('[aria-label*="Account" i],[aria-label*="Profile" i],[data-uia*="profile" i],[class*="account-menu" i],[class*="profile-button" i]',60)){
  if(!visible(el))continue
  const aria=el.getAttribute('aria-label')
  if(aria){const p=normalizeProfileLabel(aria);if(p)return p}
  const imgAlt=el.querySelector('img[alt]')?.getAttribute('alt')
  if(imgAlt){const p=normalizeProfileLabel(imgAlt);if(p)return p}
  const text=el.getAttribute('data-profile-name')
  if(text){const p=normalizeProfileLabel(text);if(p)return p}
 }
 return undefined
}
function profileOption(e:HTMLElement,chooser:boolean){
 if(!chooser||!e.matches('button,a,[role=button],[role=option],[role=link],[data-profile-name],[data-uia*="profile" i]'))return false
 if(e.closest('header,nav,footer')||genericProfileRe.test(name(e))||danger.test(name(e))||/^(?:back|next|cancel|close|skip|help|continue|edit|done)$/i.test(name(e)))return false
 return controlKind(e)==='profile'||!!e.closest('[role=dialog],dialog,[role=list],main,section,[data-profiles]')&&!controlKind(e)
}
function isProfileChooserActive():boolean{
 const title=(document.title||'').toLowerCase()
 if(/who[’']?s watching/.test(title)&&Array.from(document.querySelectorAll('[data-profile-name],[data-uia*="profile-link" i]')).some(visible))return true
 for(const el of queryAllDeep<HTMLElement>('dialog[open],[role=dialog],h1,h2,[data-uia*="profile-gate" i]',40)){
  if(!visible(el))continue
  const t=(el.innerText||el.textContent||'').toLowerCase()
  if(/who[’']?s watching|(?:choose|select|pick) (?:a |your )?profile|manage profiles/.test(t))return true
 }
 return false
}
const readOnlyOps=new Set(['observe','status','controls','read','article','title','headings','paragraphs','tables','links','section','inspect','check_playback','extract_structured','awareness_snapshot','capture_region'])
const regionContainerSel='dialog,[role=dialog],form,section,article,main,[role=region],[role=list],[role=grid]'
function indicatorLabel(el:Element):string{
 const roleAttr=el.getAttribute('role')
 const tag=el.localName
 if(el.getAttribute('aria-busy')==='true')return 'aria-busy:'+tag
 if(roleAttr==='progressbar')return 'progressbar'
 if(el.getAttribute('data-loading')==='true')return 'data-loading:'+tag
 if(el.classList?.contains('loading'))return 'loading:'+tag
 if((el.getAttribute('class')||'').toLowerCase().includes('spinner'))return 'spinner'
 return 'busy:'+tag
}
function inspectLoading():{docLoading:boolean,indicators:string[],readinessState:ReadinessState}{
 const docLoading=document.readyState==='loading'
 const indicators:string[]=[]
 const busySel='[aria-busy=true],[role=progressbar],.loading,[data-loading=true],[class*="spinner"]'
 const seen=new Set<string>()
 const light=document.querySelectorAll(busySel)
 for(let i=0;i<light.length&&indicators.length<6;i++){
  if(!visible(light[i]))continue
  const label=indicatorLabel(light[i])
  if(!seen.has(label)){seen.add(label);indicators.push(label)}
 }
 const readinessState:ReadinessState=docLoading?'document_loading':indicators.length>0?'region_loading':'ready'
 return {docLoading,indicators,readinessState}
}
function isRegionBusy(el:Element):boolean{
 if(el.getAttribute('aria-busy')==='true'||el.getAttribute('data-loading')==='true')return true
 const region=el.closest(regionContainerSel)
 if(!region)return false
 return region.getAttribute('aria-busy')==='true'||region.getAttribute('data-loading')==='true'
}
function readFromRoot(root:Document|ShadowRoot,q:string,limit:number,skipChrome=false){
 const body=root instanceof Document?root.body:root
 if(!body)return ''
 const lines:string[]=[]
 const seenLine=new Set<string>()
 const walker=document.createTreeWalker(body,NodeFilter.SHOW_TEXT)
 const shown=new Map<Element,boolean>()
 let node:Node|null,remaining=limit,count=0
 while((node=walker.nextNode())&&remaining>0&&count++<5000){
  let e=node.parentElement
  if(!e||!node.textContent?.trim()||e.closest('script,style,noscript,form,input,select,textarea,[contenteditable],[role=textbox],details:not([open]),[aria-hidden=true],[hidden]')||!e.closest(q))continue
  if(skipChrome&&e.closest(chromeRegionSel+','+asideRegionSel)&&!e.closest(dialogRegionSel+','+alertRegionSel))continue
  // Unwrap display:contents so text shown via its boxed ancestor is kept, while opacity:0 hidden banners are dropped.
  while(e.parentElement&&getComputedStyle(e).display==='contents')e=e.parentElement
  if(!shown.has(e))shown.set(e,e.checkVisibility({checkOpacity:true,checkVisibilityCSS:true}))
  if(!shown.get(e))continue
  const text=clean(node.textContent,Math.min(remaining,480))
  if(!text)continue
  if(skipChrome&&isNoiseText(text)&&!e.closest(dialogRegionSel+','+alertRegionSel))continue
  const dedupe=text.toLowerCase()
  if(seenLine.has(dedupe))continue
  seenLine.add(dedupe)
  lines.push(text);remaining-=text.length+1
 }
 return lines.join('\n')
}
function read(q:string,limit=2600,skipChrome=false){
 const parts:string[]=[]
 let remaining=limit
 if(skipChrome){
  // Always keep visible alert/validation/error text regardless of chrome filtering.
  for(const al of queryAllDeep<HTMLElement>(alertRegionSel,6)){
   if(!visible(al)||remaining<=0)continue
   const t=clean(al.innerText||al.textContent||'',Math.min(remaining,200))
   if(t&&!parts.includes(t)){parts.push(t);remaining-=t.length+1}
  }
 }
 for(const root of observationRoots??collectRoots()){
  if(remaining<=0)break
  const chunk=readFromRoot(root,q==='body'?'body, :host':q,remaining,skipChrome)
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
function readChunked(q:string,offset=0,limit=2600,skipChrome=true):{text:string,offset:number,totalLength:number,truncated:boolean}{
 const full=read(q,12000,skipChrome)
 const totalLength=full.length
 const safeOff=Math.max(0,Math.min(offset||0,totalLength))
 const safeLim=Math.max(100,Math.min(limit||2600,4000))
 const text=full.slice(safeOff,safeOff+safeLim)
 return {text,offset:safeOff,totalLength,truncated:safeOff+text.length<totalLength}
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
  for(const root of observationRoots??collectRoots()){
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

// A search page can have a playing trailer, a hidden carousel and the
// requested details dialog at once. Only the top layer owns its actions.
const detailSelector='dialog[open],[role=dialog],[aria-modal=true],[data-uia*="preview-modal" i],.previewModal--container,[data-media-details]'
const previewSelector='[data-preview],[data-uia*="trailer" i],[aria-label*="trailer" i],[data-uia*="preview-player" i]'
function detailLayer(){
 const modal=activeModalRoot()
 if(modal instanceof HTMLElement)return modal
 return Array.from(document.querySelectorAll<HTMLElement>(detailSelector)).filter(visible).at(-1)
}
function matchesDetails(root:HTMLElement,title:string){
 const labels=[root.getAttribute('aria-label'),root.getAttribute('data-title')]
 for(const id of (root.getAttribute('aria-labelledby')||'').split(/\s+/))if(id)labels.push(document.getElementById(id)?.textContent||'')
 for(const el of Array.from(root.querySelectorAll<HTMLElement>('h1,h2,[role=heading],img[alt],[data-title],[class*="title-logo" i]')).slice(0,25)){
  if(!visible(el)||el.closest('button,[role=listitem],[role=gridcell]'))continue
  if(el.closest('a')&&!el.matches('img[class*="titleTreatment" i],img[class*="title-logo" i]'))continue
  labels.push(el.getAttribute('alt'),el.getAttribute('data-title'),el.getAttribute('aria-label'),el.innerText)
 }
 return labels.some(label=>label&&titleScore(title,label)>0)
}
function playbackOption(title?:string){
 const layer=detailLayer()
 if(title&&!matchesDetails(layer||document.querySelector<HTMLElement>('main,[role=main]')||document.body,title))return
 const root=layer||document
 const options:Array<{el:HTMLElement,label:string,rank:number}>=[]
 for(const el of Array.from(root.querySelectorAll<HTMLElement>('button,a[href],[role=button],[role=link]')).slice(0,180)){
  if(!visible(el)||el.matches(':disabled,[aria-disabled=true]')||el.closest('form,[inert],'+previewSelector)||isOccluded(el))continue
  if(el instanceof HTMLAnchorElement&&(site(el.href)!==location.origin||el.hasAttribute('download')||el.target&&el.target!=='_self'))continue
  const labels=[name(el),clean(el.innerText||'',80),el.title,humanizeHint(el.dataset.uia)]
  if(labels.some(l=>danger.test(l)||sensitive.test(l)||/\b(trailer|preview|teaser|rent|buy|shuffle|restart|from beginning)\b/i.test(l)))continue
  const label=labels.find(l=>/^(?:resume(?: playing| watching)?|continue (?:watching|playing)|next episode|play next episode|play(?: episode| now)?|watch(?: now)?)$/i.test(l.trim()))
  if(!label)continue
  // Prefer continuing a series over restarting or choosing an arbitrary episode.
  const rank=/^(resume|continue)/i.test(label)?0:/next episode/i.test(label)?1:2
  options.push({el,label,rank})
 }
 options.sort((a,b)=>a.rank-b.rank)
 if(options.length&&options[0].rank!==options[1]?.rank)return options[0]
}

function readBestMedia():HTMLMediaElement|undefined{
 const layer=detailLayer()
 const media=queryAllDeep<HTMLMediaElement>('video,audio',20).filter(e=>visible(e)&&!e.closest(previewSelector)&&(!layer||layer.contains(e)))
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
  srcPresent,
  playbackRate:Number((el.playbackRate||1).toFixed(2))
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
 signal.throwIfAborted()
 if(!mediaEl.isConnected||readBestMedia()!==mediaEl)throw new BrowserActionError('action_verification_failed','Player changed during verification.')
 return mediaSnapshot(mediaEl,advancing)
}

function wait(check:()=>boolean,signal:AbortSignal,timeoutMs=10000,errorCode:import('../browser/schema.ts').BrowserErrorCode='action_verification_failed',errorMessage='Action postcondition was not satisfied.',pollMs=100){
 return new Promise<void>((resolve,reject)=>{
  let done=false,scheduled=false
  const finish=(error?:Error)=>{
   if(done)return
   done=true
   observer.disconnect();clearTimeout(timer);clearInterval(poller);signal.removeEventListener('abort',cancel)
   for(const t of events)window.removeEventListener(t,tick,true)
   error?reject(error):resolve()
  }
  const cancel=()=>finish(Error('Stopped'))
  const evaluate=()=>{
   scheduled=false
   if(done)return
   try{if(signal.aborted)cancel();else if(check())finish()}catch(err){finish(err as Error)}
  }
  const tick=()=>{if(done||scheduled)return;scheduled=true;queueMicrotask(evaluate)}
  const events=['DOMContentLoaded','load','popstate','hashchange','transitionend','scroll','toggle','playing','pause','timeupdate','exp-route']
  const timer=setTimeout(()=>finish(new BrowserActionError(errorCode,errorMessage)),timeoutMs)
  const poller=setInterval(tick,Math.max(20,Math.min(pollMs,250)))
  const observer=new MutationObserver(tick)
  observer.observe(document.documentElement,{attributes:true,childList:true,characterData:true,subtree:true})
  for(const t of events)window.addEventListener(t,tick,true)
  signal.addEventListener('abort',cancel);evaluate()
 })
}

let mutatingController:AbortController|undefined,latest=''
const readControllers=new Map<string,AbortController>()
const refs=new Map<string,{e:HTMLElement,name:string,role:string,url:string,href:string|null,group?:string,layer?:ControlLayer,kind?:ControlKind,region:ControlRegion,elementIdentity:string}>()
let domVersion=0,lastMutationAt=performance.now()
let observationVersion=0,navigationGeneration=1,lastNavKey=location.origin+location.pathname,lastSemanticStateVersion=''
let previousControlUrl='',previousControlKeys=new Set<string>()
let lastObs:{id:string,url:string,domVersion:number,observationVersion:number,semanticStateVersion:string,navigationGeneration:number}|undefined
const liveAwareness:{
 mousePos?:{x:number,y:number}
 hoveredEl?:WeakRef<HTMLElement>
 hovered?:{name:string,role:string,id?:string,elementIdentity?:string,region?:ControlRegion}
 hoveredAt:number
 focused?:{name:string,role:string,editable:boolean,elementIdentity?:string}
 selectedText:string
 updatedAt:number
}={hoveredAt:0,selectedText:'',updatedAt:Date.now()}
function syncNavigationGeneration(){
 const navKey=location.origin+location.pathname
 if(navKey!==lastNavKey){
  lastNavKey=navKey
  navigationGeneration++
  lastMainItems=[]
 }
}
function snapshotAwareness():import('../browser/schema.ts').AwarenessSnapshot{
 const loadInfo=inspectLoading()
 const dialogs=queryAllDeep('dialog[open],[role=dialog],[aria-modal=true]',20).filter(el=>visible(el)&&!isHoverPreviewCard(el)).length
 return {
  ...(liveAwareness.mousePos?{mousePos:liveAwareness.mousePos}:{}),
  ...(liveAwareness.hovered?{hovered:liveAwareness.hovered}:{}),
  ...(liveAwareness.focused?{focused:liveAwareness.focused}:{}),
  ...(liveAwareness.selectedText?{selectedText:liveAwareness.selectedText}:{}),
  dialogs,
  loading:loadInfo.docLoading,
  ...(loadInfo.indicators.length?{loadingIndicators:loadInfo.indicators}:{}),
  updatedAt:Date.now()
 }
}
function findByElementIdentity(targetIdentity:string):HTMLElement[]{
 const out:HTMLElement[]=[]
 for(const el of candidates()){
  if(computeElementIdentity(el)===targetIdentity)out.push(el)
 }
 return out
}
let lastPointerAt=0,selectionTimer:ReturnType<typeof setTimeout>|undefined
const styleDebouncer=new WeakMap<Element,number>()
const keyMap:Record<string,{code:string,vk:number}>={
 Enter:{code:'Enter',vk:13},Escape:{code:'Escape',vk:27},Tab:{code:'Tab',vk:9},
 ArrowDown:{code:'ArrowDown',vk:40},ArrowUp:{code:'ArrowUp',vk:38},
 ArrowLeft:{code:'ArrowLeft',vk:37},ArrowRight:{code:'ArrowRight',vk:39},
 Space:{code:'Space',vk:32},PageDown:{code:'PageDown',vk:34},
 PageUp:{code:'PageUp',vk:33},Home:{code:'Home',vk:36},End:{code:'End',vk:35}
}

async function run(m:any,signal:AbortSignal){
 syncNavigationGeneration()
 const a=step.parse(m.action),start=performance.now()
 const valid=()=>{signal.throwIfAborted();if(!m.origin||site(location.href)!==m.origin||window!==top)throw new BrowserActionError('permission_denied','Page authorization changed')}
 valid()
 // Fast <5ms awareness snapshot without scanning 600 DOM nodes.
 if(a.op==='awareness_snapshot'){
  const awareness=snapshotAwareness()
  const safeUrl=location.origin+location.pathname.slice(0,160)
  const now=performance.now()
  return {
   controls:[],
   text:[awareness.hovered?`Hovered: ${awareness.hovered.role} "${awareness.hovered.name}"`:'',awareness.focused?`Focused: ${awareness.focused.role} "${awareness.focused.name}"`:'',awareness.selectedText?`Selected: ${awareness.selectedText}`:''].filter(Boolean).join('\n')||clean(document.title),
   title:clean(document.title),
   url:safeUrl,
   observationId:lastObs?.id||crypto.randomUUID(),
   observationVersion,
   semanticStateVersion:lastSemanticStateVersion||undefined,
   navigationGeneration,
   awareness,
   loading:awareness.loading,
   loadingIndicators:awareness.loadingIndicators,
   dialogs:awareness.dialogs,
   readyMs:0,queryMs:now-start,actionMs:0,verifyMs:0
  }
 }
 const mutatingOps=new Set(['click','expand','focus','hover','insert','select','search','press_key','play','pause','scroll'])
 if(m.overlay&&!readOnlyOps.has(a.op))glow(m.run,'EXPaiBr · Working')
 else if(m.overlay&&a.op==='observe')glow(m.run,'EXPaiBr · Working')
 else if(!m.overlay)settle()
 const sameNavGen=typeof m.navigationGeneration==='number'&&m.navigationGeneration>0&&m.navigationGeneration===navigationGeneration
 const requestedIdentity=typeof m.elementIdentity==='string'&&m.elementIdentity?m.elementIdentity:undefined
 if(m.observationId&&(mutatingOps.has(a.op)||a.op==='scroll_to')&&m.observationId!==lastObs?.id){
  // Allow same-navigationGeneration actions with an elementIdentity to rebind locally below (<300ms).
  if(!(sameNavGen&&requestedIdentity))
   throw new BrowserActionError('stale_observation','Observation ID is stale; reobserve before acting.')
 }
 const find=(target:string,group?:string)=>{
  const needle=target.toLowerCase()
  const gNeedle=group?.toLowerCase().trim()
  return candidates().filter(e=>{
   if(name(e).toLowerCase()!==needle)return false
   if(gNeedle){
    const eg=(detectGroup(e)||'').toLowerCase()
    if(!eg||(!eg.includes(gNeedle)&&!gNeedle.includes(eg)))return false
   }
   return true
  })
 }
 const maxWait=typeof m.waitMs==='number'&&m.waitMs>0?Math.min(m.waitMs,15000):10000
 const isReadOnly=readOnlyOps.has(a.op)
 let readinessBlocker:string|undefined
 if(a.op==='wait_condition'){
  const wMs=a.timeoutMs??Math.min(maxWait,8000)
  const beforeUrl=location.href
  const beforeDlg=queryAllDeep('dialog:modal,[aria-modal="true"],[role=dialog]',20).filter(visible).length
  const targetStr=(a.target||'').toLowerCase()
  if(a.condition==='settled'){
   await wait(()=>!!document.body&&(performance.now()-lastMutationAt>=60),signal,wMs,'page_loading','Page did not settle before timeout.')
  }else if(a.condition==='url_changed'){
   await wait(()=>location.href!==beforeUrl,signal,wMs,'page_loading','URL did not change before timeout.')
  }else if(a.condition==='text_appears'){
   await wait(()=>read('body',4000).toLowerCase().includes(targetStr),signal,wMs,'page_loading','Expected text did not appear before timeout.')
  }else if(a.condition==='control_appears'){
   await wait(()=>candidates().some(e=>name(e).toLowerCase().includes(targetStr)||titleScore(targetStr,name(e))>0),signal,wMs,'dom_element_not_found','Target control "'+targetStr+'" did not appear before timeout.')
  }else if(a.condition==='profile_list'){
   await wait(()=>isProfileChooserActive()&&candidates().some(el=>profileOption(el,true)),signal,wMs,'dom_element_not_found','No profile choices appeared.')
  }else if(a.condition==='profile_ready'){
   await wait(()=>!!detectActiveProfile()&&!isProfileChooserActive()&&!!(findSearchInput()||findSearchTrigger()),signal,wMs,'action_verification_failed','Profile and browse controls did not appear.')
  }else if(a.condition==='media_ready'){
   await wait(()=>!!a.target&&!!playbackOption(a.target),signal,wMs,'dom_element_not_found','Could not match a playback action to the requested title. Open the title details or select an episode.')
  }else if(a.condition==='dialog_closed'){
   await wait(()=>queryAllDeep('dialog:modal,[aria-modal="true"],[role=dialog]',20).filter(visible).length<beforeDlg,signal,wMs,'page_loading','Dialog did not close before timeout.')
  }
 }else{
  // Non-blocking perception: wait only for document.body — never block on global spinners/progressbars.
  await wait(()=>!!document.body,signal,Math.min(maxWait,2000),'document_unavailable','Document body is unavailable.')
  if(a.op==='wait'){
   const needle=a.target.toLowerCase()
   const matchAny=()=>find(a.target).length>0||candidates().some(e=>name(e).toLowerCase().includes(needle))
   await wait(matchAny,signal,maxWait,'dom_element_not_found','Target control "'+a.target+'" is unavailable.')
  }
 }
 valid()
 const ready=performance.now()
 let target:HTMLElement|undefined
 let localRecovered=false
 const resolvedId=m.id||('elementId'in a?a.elementId:undefined)
 const tryRebindByIdentity=async(identity:string)=>{
  if(!identity||!sameNavGen)return undefined
  let hits=findByElementIdentity(identity)
  if(hits.length===0){
   try{
    await wait(()=>findByElementIdentity(identity).length>0,signal,250)
    hits=findByElementIdentity(identity)
   }catch{
    signal.throwIfAborted()
   }
  }
  if(hits.length!==1)return undefined
  const cand=hits[0]
  if(danger.test(name(cand)))return undefined
  localRecovered=true
  return cand
 }
 // Fast local "click this"/"click that" using live hovered control (skips 600-node DOM scan).
 if(!resolvedId&&a.op==='click'&&'target'in a&&a.target&&/^(this|that)( button| link)?$/i.test(a.target)){
  const hEl=liveAwareness.hoveredEl?.deref()
  if(hEl&&hEl.isConnected&&visible(hEl)&&isInteractive(hEl)&&!danger.test(name(hEl))&&(performance.now()-liveAwareness.hoveredAt<=2500||hEl.matches(':hover'))){
   target=hEl
  }else if(document.activeElement instanceof HTMLElement&&visible(document.activeElement)&&isInteractive(document.activeElement)&&!danger.test(name(document.activeElement))){
   target=document.activeElement
  }
 }
 // Fast local "insert this"/"focused" targeting document.activeElement directly.
 if(!resolvedId&&!target&&a.op==='insert'&&'target'in a&&a.target&&/^(this|that|focused|here)$/i.test(a.target)){
  const ae=document.activeElement
  if(ae instanceof HTMLElement&&visible(ae)&&!ae.matches(':disabled,[aria-disabled=true],[type=password]'))target=ae
 }
 // Fast local ordinal resolution ("ordinal:1", "ordinal:2", ...) from cached main items.
 if(!resolvedId&&!target&&'target'in a&&a.target&&/^ordinal:(\d+)$/i.test(a.target)){
  const idx=parseInt(a.target.split(':')[1],10)-1
  if(idx>=0){
   if(lastMainItems.length<=idx||!lastMainItems[idx]?.isConnected)buildControls()
   const ord=lastMainItems[idx]
   if(ord&&ord.isConnected&&visible(ord)&&!danger.test(name(ord)))target=ord
   else throw new BrowserActionError('dom_element_not_found','Ordinal item #'+(idx+1)+' was not found.')
  }
 }
 if(target){
  // Already resolved via zero-scan fast path.
 }else if(resolvedId){
  const ref=refs.get(resolvedId)
  const fallbackIdentity=requestedIdentity||ref?.elementIdentity
  if(!ref||ref.url!==location.href){
   const rebound=fallbackIdentity?await tryRebindByIdentity(fallbackIdentity):undefined
   if(rebound)target=rebound
   else throw new BrowserActionError('stale_observation','Document changed. Refresh controls.')
  }else{
   const pointed=a.op==='click'&&/^(this|that)( button| link)?$/i.test(a.target||'')
   const matchesRef=(el:HTMLElement)=>(!pointed||!document.hidden&&document.hasFocus()&&el.matches(':hover'))&&visible(el)&&el.matches(selector)&&isInteractive(el)&&
    ref.name===name(el)&&ref.role===role(el)&&ref.href===el.getAttribute('href')&&ref.group===detectGroup(el)&&
    ref.layer===detectLayer(el)&&ref.kind===controlKind(el)&&ref.region===classifyRegion(el)
   const fresh=()=>refs.get(resolvedId)===ref&&ref.url===location.href&&matchesRef(ref.e)
   if(!fresh()){
    const rebound=fallbackIdentity?await tryRebindByIdentity(fallbackIdentity):undefined
    if(rebound)target=rebound
    else throw new BrowserActionError('stale_observation','Observed control is stale; reobserve before acting.')
   }else{
    target=ref.e
   }
  }
  if(mutatingOps.has(a.op)&&isRegionBusy(target)){
   await wait(()=>!target!.isConnected||!isRegionBusy(target!),signal,Math.min(maxWait,2000),'region_loading','Target region is still loading.')
   valid()
   if(!target.isConnected||!visible(target)){
    const rebound=fallbackIdentity?await tryRebindByIdentity(fallbackIdentity):undefined
    if(rebound)target=rebound
    else throw new BrowserActionError('stale_observation','Control changed during the readiness wait.')
   }
  }
 }else if('target'in a&&a.target&&['click','expand','focus','hover','inspect','insert','select','capture_region'].includes(a.op)){
  const grp='group'in a?a.group:undefined
  const resolveTarget=()=>{
   let matches=find(a.target!,grp)
   if(!matches.length){
    const needle=a.target!.toLowerCase()
    const gNeedle=grp?.toLowerCase().trim()
    matches=candidates().filter(e=>{
     if(!name(e).toLowerCase().includes(needle))return false
     if(gNeedle){
      const eg=(detectGroup(e)||'').toLowerCase()
      if(!eg||(!eg.includes(gNeedle)&&!gNeedle.includes(eg)))return false
     }
     return true
    })
   }
   return matches
  }
  let matches=resolveTarget()
  if(!matches.length&&!isReadOnly){
   try{
    await wait(()=>resolveTarget().length>0,signal,Math.min(maxWait,3500),'dom_element_not_found','Control "'+a.target+'" was not found'+(grp?' in group "'+grp+'"':'')+'.')
    matches=resolveTarget()
   }catch(e){
    signal.throwIfAborted()
    if(e instanceof BrowserActionError)throw e
    throw new BrowserActionError('dom_element_not_found','Control "'+a.target+'" was not found'+(grp?' in group "'+grp+'"':'')+'.')
   }
  }
  if(!matches.length)throw new BrowserActionError('dom_element_not_found','Control "'+a.target+'" was not found'+(grp?' in group "'+grp+'"':'')+'.')
  if(matches.length!==1&&!isReadOnly)throw new BrowserActionError('dom_element_not_found','Multiple controls match. Specify a group.')
  target=matches[0]
  if(!isReadOnly&&isRegionBusy(target)){
   await wait(()=>!isRegionBusy(target!),signal,Math.min(maxWait,2000),'region_loading','Target region for "'+a.target+'" is still loading.')
  }
 }
 const actionable=async(node:HTMLElement)=>{
  const label=name(node),url=location.href,link=node.closest('a[href]') as HTMLAnchorElement|null
  const href=link?.href,group=detectGroup(node)
  const rect=node.getBoundingClientRect()
  if(rect.bottom<=0||rect.top>=innerHeight||rect.right<=0||rect.left>=innerWidth)
   node.scrollIntoView({behavior:'instant',block:'center',inline:'nearest'})
  const ready=()=>!node.isConnected||(!isRegionBusy(node)&&!node.matches(':disabled,[aria-disabled=true]')&&
   visible(node)&&isElementVisible(node)&&!isOccluded(node))
  if(!ready())await wait(ready,signal,Math.min(maxWait,2200),'region_loading','Control is still disabled or covered.')
  valid()
  if(!node.isConnected||name(node)!==label||detectGroup(node)!==group||url!==location.href||node.closest('a[href]')!==link||link?.href!==href)
   throw new BrowserActionError('stale_observation','Control changed before dispatch.')
  if(link&&(!site(link.href)||link.hasAttribute('download')||link.target&&link.target!=='_self'||site(link.href)!==m.origin))
   throw new BrowserActionError('permission_denied','Use an authorized navigation for this link.')
  const modal=activeModalRoot()
  if(modal instanceof Element&&!modal.contains(node))throw new BrowserActionError('region_loading','Handle the open dialog first.')
 }
 const click=(node:HTMLElement)=>{
  valid()
  if(!node.isConnected||!visible(node)||isOccluded(node))throw new BrowserActionError('stale_observation','Control changed before click.')
  if(m.overlay)showClick(node)
  const r=node.getBoundingClientRect()
  dispatch(node,'click',{clientX:r.left+r.width/2,clientY:r.top+r.height/2,detail:1})
 }
 try{
  if(target&&!isReadOnly){
   await actionable(target)
   if(a.op==='click'&&/^(this|that)( button| link)?$/i.test(a.target||'')&&
      (document.hidden||!document.hasFocus()||!target.matches(':hover')))
    throw new BrowserActionError('stale_observation','Pointer moved. Point at the intended control again.')
  }
  const began=performance.now()
  let post:(()=>boolean)|undefined
  let playback:PlaybackState|undefined
  let alreadyCompleted=false
  let inspected:Record<string,unknown>|undefined
  let findMatches:Array<{el:HTMLElement,text:string,context?:string,score:number}>=[]
  let findQuery=''
  let outcomeSummary:string|undefined=a.op==='wait_condition'&&a.condition==='media_ready'?'Playback available for '+a.target:undefined
  let el=target as HTMLElement
  if(a.op==='search'&&!el){
   const openModal=activeModalRoot()
   if(openModal instanceof Element){
    const modalInput=findSearchInput()
    const modalTrigger=findSearchTrigger()
    const searchInsideModal=(!!modalInput&&openModal.contains(modalInput))||(!!modalTrigger&&openModal.contains(modalTrigger))
    if(!searchInsideModal){
     if(isProtectedDialog(openModal))
      throw new BrowserActionError('region_loading','A sign-in, profile, or confirmation dialog is open. Handle it first.')
     await dismissStaleModal(openModal,signal)
    }
   }
   // MutationObserver-driven search discovery: wait for either an editable search input
   // or an icon-only expandable search trigger, then activate the trigger if needed.
   try{
    await wait(()=>!!findSearchInput()||!!findSearchTrigger(),signal,4500)
   }catch{
    signal.throwIfAborted()
    throw new BrowserActionError('dom_element_not_found','No visible search input or expandable search button found on the current page.')
   }
   valid()
   let searchInput=findSearchInput()
   if(!searchInput){
    const trigger=findSearchTrigger()
    if(!trigger)throw new BrowserActionError('dom_element_not_found','No visible search input or expandable search button found on the current page.')
    if(danger.test(name(trigger)))throw new BrowserActionError('permission_denied','Local confirmation required')
    await actionable(trigger)
    click(trigger)
    const isActiveEditable=(node:Element|null):node is HTMLInputElement=>{
     if(!(node instanceof HTMLInputElement))return false
     if(!['text','search',''].includes(node.type)||node.readOnly||node.disabled)return false
     return visible(node)
    }
    try{
     await wait(()=>!!findSearchInput()||isActiveEditable(document.activeElement),signal,3500)
    }catch{
     signal.throwIfAborted()
     throw new BrowserActionError('dom_element_not_found','Clicked search trigger, but no editable search input appeared.')
    }
    valid()
    searchInput=findSearchInput()||(isActiveEditable(document.activeElement)?document.activeElement:undefined)
   }
   if(!searchInput)throw new BrowserActionError('dom_element_not_found','No editable search input became visible.')
   await actionable(searchInput)
   el=searchInput
  }
  if(['click','focus','hover','inspect','insert','search','select','expand','play','pause'].includes(a.op)&&!el)throw new BrowserActionError('dom_element_not_found','Observe a target first')
  if(a.op==='capture_region'){
   const rect=a.rect||(el?(()=>{const r=el.getBoundingClientRect();return {x:Math.round(r.x),y:Math.round(r.y),width:Math.max(1,Math.round(r.width)),height:Math.max(1,Math.round(r.height))}})():undefined)
   inspected=rect?{rect}:{}
   outcomeSummary=rect?'Located region for cropped capture':'No target bounds for cropped capture'
  }else if(a.op==='inspect'&&el){
   const r=el.getBoundingClientRect()
   inspected={
    name:name(el),
    role:role(el),
    kind:controlKind(el),
    description:readDescription(el),
    group:detectGroup(el),
    landmark:detectLandmark(el),
    layer:detectLayer(el),
    state:readControlState(el),
    bounds:{x:Math.round(r.x),y:Math.round(r.y),width:Math.round(r.width),height:Math.round(r.height)},
    nearbyText:clean((el.parentElement?.innerText||'').slice(0,200),200)
   }
   outcomeSummary='Inspected '+name(el)
  }else if(el){
   if(a.op!=='hover'&&a.op!=='focus'&&danger.test(name(el))&&!m.approved)throw new BrowserActionError('permission_denied','Local confirmation required')
   if(a.op==='hover'){
    el.scrollIntoView({behavior:'instant',block:'center'})
    const beforeVer=domVersion
    for(const type of ['pointerover','pointerenter','mouseover','mouseenter']){
     dispatch(el,type,{bubbles:!type.endsWith('enter'),cancelable:true})
    }
    try{await wait(()=>domVersion!==beforeVer,signal,800)}catch{}
    outcomeSummary='Hovered '+name(el)
   }else if(a.op==='click'||a.op==='expand'){
    const href=location.href,expanded=el.getAttribute('aria-expanded'),pressed=el.getAttribute('aria-pressed'),dialog=el.closest('dialog,[role=dialog]'),details=el.closest('details'),label=name(el),origRole=role(el)
    if(a.op==='expand'&&(expanded!=='false'&&(!details||details.open)))throw new BrowserActionError('action_verification_failed','No collapsed control')
    const selected=el.getAttribute('aria-selected'),checked=el.getAttribute('aria-checked')
    const profile=detectActiveProfile()
    const beforeFocus=document.activeElement
    const snapshot=()=>read('[role=status],[role=alert],main h1,main h2,[role=heading]',800)
    const old=snapshot()
    const hadInput=!!findSearchInput()
    const layers=()=>queryAllDeep(detailSelector+',[role=menu],[role=listbox],[popover]:popover-open',40).filter(visible)
    const priorLayers=new Set(layers())
    const playing=()=>queryAllDeep<HTMLMediaElement>('video,audio',10).find(m=>!m.paused&&!m.ended&&m.readyState>=2)
    const hadPlaying=playing()
    const priorMedia=readBestMedia()
    const priorTime=priorMedia?.currentTime??0
    const priorReady=priorMedia?.readyState??0
    const priorMuted=priorMedia?.muted
    const priorSrc=priorMedia?.currentSrc??''
    const beforeDetails=details?.open
    const region=el.closest('article,section,main,[role=region]')||el.parentElement
    const exposed=()=>Array.from(region?.querySelectorAll<HTMLElement>('button,a[href],[role=button],[role=tab],input,[role=option]')??[])
      .slice(0,100).filter(visible).map(node=>role(node)+'|'+name(node))
    const priorControls=new Set(exposed())
    click(el)
    post=()=>{
     if(a.op==='expand')return el.getAttribute('aria-expanded')==='true'||!!details?.open
     if(a.profile)return !isProfileChooserActive()&&!!detectActiveProfile()
     if(href!==location.href||!!dialog&&!visible(dialog)||beforeDetails!==details?.open)return true
     if(el.isConnected&&(expanded!==el.getAttribute('aria-expanded')||pressed!==el.getAttribute('aria-pressed')||
        selected!==el.getAttribute('aria-selected')||checked!==el.getAttribute('aria-checked')||name(el)!==label))return true
     if(layers().some(layer=>!priorLayers.has(layer))||snapshot()!==old||detectActiveProfile()!==profile)return true
     if(!hadInput&&!!findSearchInput()||playing()!==hadPlaying)return true
     const curMedia=readBestMedia()
     if(curMedia&&((priorReady<2&&!curMedia.paused&&!curMedia.ended&&curMedia.readyState>=2&&curMedia.currentTime>priorTime+0.05)||(!!priorSrc&&curMedia.currentSrc!==priorSrc)||(!!priorMedia&&curMedia===priorMedia&&curMedia.muted!==priorMuted)))return true
     if(beforeFocus!==document.activeElement&&document.activeElement instanceof HTMLInputElement&&visible(document.activeElement))return true
     if(!visible(el)&&!find(label).some(c=>role(c)===origRole)&&!!region?.isConnected&&!!region.textContent?.trim())return true
     return exposed().some(key=>!priorControls.has(key))
    }
    outcomeSummary='Activated '+label
   }else if(a.op==='focus'||a.op==='insert'||a.op==='search'){
    if(!(el instanceof HTMLInputElement)||!['text','search',''].includes(el.type)||el.readOnly)throw new BrowserActionError('unsupported_operation','Only plain text and search fields are supported')
    if(a.op==='focus'){el.focus();post=()=>document.activeElement===el;outcomeSummary='Focused '+name(el)}
    else{
     if(!('value' in a))throw new BrowserActionError('unsupported_operation','Missing input')
     const results='[role=list], [role=grid], [role=listbox], [role=status], [data-results], [data-uia*="search" i], .results, article, main',before=read(results,4000)
     const beforeHref=location.href
     const tokens=a.value.toLowerCase().split(/\s+/).filter(t=>t.length>=2)
     const matchingLinks=()=>queryAllDeep<HTMLAnchorElement>('a[href]',200)
      .filter(link=>visible(link)&&tokens.length>0&&tokens.every(t=>name(link).toLowerCase().includes(t)))
      .map(link=>link.href+'|'+name(link))
     const priorLinks=new Set(a.op==='search'?matchingLinks():[])
     if(el.value&&el.value!==a.value&&!m.approved)throw new BrowserActionError('permission_denied','Local confirmation required')
     const setter=Object.getOwnPropertyDescriptor(HTMLInputElement.prototype,'value')!.set!
     setter.call(el,a.value)
     try{el.dispatchEvent(new InputEvent('input',{bubbles:true,data:a.value,inputType:'insertText'}))}catch{el.dispatchEvent(new Event('input',{bubbles:true}))}
     el.dispatchEvent(new Event('change',{bubbles:true}))
     if(a.op==='search'&&el.value!==a.value){
      setter.call(el,a.value)
      el.dispatchEvent(new Event('input',{bubbles:true}))
      el.dispatchEvent(new Event('change',{bubbles:true}))
     }
     if(a.op==='search'){
      valid()
      if(el.form){
       if(typeof el.form.requestSubmit==='function')el.form.requestSubmit()
       else el.form.dispatchEvent(new Event('submit',{bubbles:true,cancelable:true}))
      }else{
       el.dispatchEvent(new KeyboardEvent('keydown',{key:'Enter',code:'Enter',bubbles:true,cancelable:true}))
       el.dispatchEvent(new KeyboardEvent('keyup',{key:'Enter',code:'Enter',bubbles:true}))
      }
      const searchRegionBusy=()=>el.closest('[aria-busy="true"],[data-loading="true"]')!==null||document.body?.getAttribute('aria-busy')==='true'
      post=()=>{
       const text=read(results,4000)
       if(text!==before){
        const lower=text.toLowerCase()
        if(lower.includes(a.value.toLowerCase())||(tokens.length>0&&tokens.every(t=>lower.includes(t))))return true
       }
       if(matchingLinks().some(key=>!priorLinks.has(key)))return true
       if(location.href!==beforeHref&&!searchRegionBusy())return true
       return false
      }
      outcomeSummary='Searched for '+a.value
     }else{
      post=()=>el.isConnected&&el.value===a.value
      outcomeSummary='Entered text into '+name(el)
     }
    }
   }else if(a.op==='select'&&el instanceof HTMLSelectElement){
    const needle=a.value.toLowerCase()
    const option=Array.from(el.options).find(o=>!o.disabled&&(o.text===a.value||o.text.toLowerCase()===needle||o.value===a.value))
    if(!option)throw new BrowserActionError('dom_element_not_found','Option unavailable')
    el.value=option.value;el.dispatchEvent(new Event('change',{bubbles:true}));post=()=>el.isConnected&&el.selectedOptions[0]===option
    outcomeSummary='Selected '+option.text
   }else if((a.op==='play'||a.op==='pause')&&el instanceof HTMLMediaElement){
    if(a.op==='play')void el.play().catch(()=>{});else el.pause()
    post=()=>el.paused===(a.op==='pause')
   }else throw new BrowserActionError('unsupported_operation','Incompatible control')
  }else if(a.op==='press_key'){
   const meta=keyMap[a.key]
   const targetEl=(document.activeElement instanceof HTMLElement?document.activeElement:document.body)
   const keyStr=a.key==='Space'?' ':a.key
   const beforeVer=domVersion
   targetEl.dispatchEvent(new KeyboardEvent('keydown',{key:keyStr,code:meta.code,keyCode:meta.vk,which:meta.vk,bubbles:true,cancelable:true}))
   if(a.key==='Escape'){
    const modal=activeModalRoot()
    if(modal instanceof Element){
     for(const tgt of [modal,document] as EventTarget[]){
      tgt.dispatchEvent(new KeyboardEvent('keydown',{key:'Escape',code:'Escape',keyCode:27,which:27,bubbles:true,cancelable:true}))
      tgt.dispatchEvent(new KeyboardEvent('keyup',{key:'Escape',code:'Escape',keyCode:27,which:27,bubbles:true}))
     }
     if(modal instanceof HTMLDialogElement&&modal.open){
      modal.close()
     }else if(!isProtectedDialog(modal)){
      const closeBtn=findSafeModalClose(modal)
      if(closeBtn){
       const r=closeBtn.getBoundingClientRect()
       dispatch(closeBtn,'click',{clientX:r.left+r.width/2,clientY:r.top+r.height/2,detail:1})
      }
     }
    }
   }
   targetEl.dispatchEvent(new KeyboardEvent('keyup',{key:keyStr,code:meta.code,keyCode:meta.vk,which:meta.vk,bubbles:true}))
   try{await wait(()=>domVersion!==beforeVer,signal,350)}catch{}
   outcomeSummary='Pressed '+a.key
  }else if(a.op==='find_in_page'){
   findQuery=a.query.trim()
   const normQ=findQuery.toLowerCase().replace(/[:\-–—'’!?.,]+/g,' ').replace(/\s+/g,' ').trim()
   const qTokens=normQ.split(' ').filter(t=>t.length>=2)
   const seenEls=new Set<Element>()
   const scored:Array<{el:HTMLElement,text:string,score:number}>=[]
   const scanSel='a,button,[role=button],[role=link],[role=option],[role=tab],[data-uia*="card" i],[class*="title-card" i],img[alt],[aria-label],h1,h2,h3,h4,article,section,p,span,li'
   for(const node of queryAllDeep<HTMLElement>(scanSel,2000)){
    if(node.closest(privateZone))continue
    const raw=(node.getAttribute('aria-label')||(node instanceof HTMLImageElement?node.alt:'')||node.textContent||'').trim()
    if(!raw||raw.length>240||sensitive.test(raw))continue
    const normRaw=raw.toLowerCase().replace(/[:\-–—'’!?.,]+/g,' ').replace(/\s+/g,' ').trim()
    if(!normRaw)continue
    let score=0
    if(normQ&&normRaw===normQ)score=100
    else if(normQ&&normRaw.includes(normQ))score=80
    else if(qTokens.length>0){
     let hits=0
     for(const tok of qTokens)if(normRaw.includes(tok))hits++
     if(hits===qTokens.length)score=60
     else if(hits>0&&hits>=Math.ceil(qTokens.length/2))score=20+hits*10
    }
    if(score<=0)continue
    const clickable=node.closest<HTMLElement>('a[href],button,[role=button],[role=link],[role=option],[role=tab],[tabindex="0"]')
    const targetNode=clickable||node
    if(seenEls.has(targetNode))continue
    seenEls.add(targetNode)
    const display=clean(raw,110)
    if(!display)continue
    scored.push({el:targetNode,text:display,score:score+(clickable?5:0)})
   }
   scored.sort((x,y)=>y.score-x.score||x.text.length-y.text.length)
   findMatches=scored.slice(0,8).map((item,idx)=>{
    if(idx>=3)return item
    const block=item.el.closest('p,li,dd,blockquote,article,section,tr')||item.el.parentElement
    const ctxRaw=block?((block as HTMLElement).innerText||block.textContent||'').trim():''
    const ctx=clean(ctxRaw,240)
    return ctx&&ctx!==item.text?{...item,context:ctx}:item
   })
   if(findMatches.length>0){
    const best=findMatches[0].el
    try{best.scrollIntoView({behavior:'instant',block:'center',inline:'nearest'})}catch{}
    if(m.overlay)showClick(best)
    outcomeSummary=`Found ${findMatches.length} match(es) for "${clean(findQuery,60)}"`
   }else{
    outcomeSummary=`No DOM matches for "${clean(findQuery,60)}"`
   }
  }else if(a.op==='scroll'){
   const y=scrollY
   const maxWinY=Math.max(0,document.documentElement.scrollHeight-innerHeight)
   const canWinScroll=a.value==='top'?y>2:a.value==='bottom'?y<maxWinY-2:a.value==='up'?y>2:y<maxWinY-2
   if(canWinScroll){
    window.scrollTo({top:a.value==='top'?0:a.value==='bottom'?document.documentElement.scrollHeight:y+(a.value==='up'?-1:1)*innerHeight*.8,behavior:'instant'})
    post=()=>scrollY!==y
   }else{
    const nested=findScrollableContainers()[0]
    if(nested){
     const ny=nested.scrollTop
     nested.scrollTo({top:a.value==='top'?0:a.value==='bottom'?nested.scrollHeight:ny+(a.value==='up'?-1:1)*nested.clientHeight*.8,behavior:'instant'})
     post=()=>nested.scrollTop!==ny
     outcomeSummary='Scrolled nested container '+a.value
    }else{
     outcomeSummary=a.value==='down'||a.value==='bottom'?'Already at bottom of page':'Already at top of page'
    }
   }
  }else if(a.op==='scroll_to'){
   let scrollTarget:Element|undefined=el
   if(!scrollTarget&&'target'in a&&a.target){
    const needle=a.target.toLowerCase()
    scrollTarget=queryAllDeep<HTMLElement>('h1,h2,h3,h4,section,article,a,button,[role=button]',200).find(n=>visible(n)&&(n.innerText||n.textContent||'').toLowerCase().includes(needle))
   }
   if(!scrollTarget)throw new BrowserActionError('dom_element_not_found','Scroll target not found.')
   scrollTarget.scrollIntoView({behavior:'instant',block:'center'})
   outcomeSummary='Scrolled target into view'
  }else if(a.op==='set_playback_rate'){
   const targetRate=Math.max(0.25,Math.min(4,Number(a.rate)||1))
   let media=readBestMedia()
   if(!media){
    try{await wait(()=>!!readBestMedia(),signal,1500,'dom_element_not_found','No video/audio element found to change playback speed.')}catch{}
    media=readBestMedia()
   }
   if(!media)throw new BrowserActionError('dom_element_not_found','No video/audio element found to set playback speed.')
   signal.throwIfAborted()
   const wasPlaying=!media.paused&&!media.ended
   try{media.playbackRate=targetRate}catch{
    throw new BrowserActionError('unsupported_operation','This player does not support the requested playback rate.')
   }
   playback=wasPlaying?await verifyPlayback(signal,900):mediaSnapshot(media)
   if(media!==readBestMedia()||Math.abs(media.playbackRate-targetRate)>.005||wasPlaying&&!playback.advancing)throw new BrowserActionError('action_verification_failed','Player did not sustain the requested speed.')
   outcomeSummary='Set playback speed to '+playback.playbackRate+'x'
  }else if(a.op==='check_playback'){
   const best=readBestMedia()
   const waitMs=(inspectLoading().indicators.length>0||!best||best.readyState<2)?3000:600
   playback=await verifyPlayback(signal,waitMs)
  }else if(a.op==='play_media'){
   const title=a.detailsTitle
   // Re-resolve after hydration. Authorization and content may have changed
   // since the details panel was observed.
   await wait(()=>!!playbackOption(title)||!title&&!detailLayer()&&!!readBestMedia(),signal,3500,'dom_element_not_found','No unambiguous playback control is available. Check the title or select an episode.')
   valid()
   const option=playbackOption(title)
   const current=readBestMedia()
   const panel=detailLayer()
   const previousSource=current?.currentSrc
   if(option&&(panel||!current||current.paused)){
    const button=option.el
    if(!button.isConnected||isRegionBusy(button))throw new BrowserActionError('stale_observation','Playback control changed. Check the player.')
    await actionable(button)
    if(playbackOption(title)?.el!==button)throw new BrowserActionError('stale_observation','Playback option changed.')
    click(button)
    outcomeSummary='Activated '+option.label
    // A refreshed preview in an open details panel is not an episode.
    await wait(()=>{
     const player=readBestMedia()
     return !!player&&(!panel||(!detailLayer()&&(player!==current||player.currentSrc!==previousSource)))
    },signal,5500,'action_verification_failed','Playback control activated, but no episode player appeared. Check the tab for a prompt.')
   }else if(current&&!panel&&!title){
    if(current.paused)void current.play().catch(()=>{})
    else alreadyCompleted=true
   }else throw new BrowserActionError('dom_element_not_found','Playback context changed. Check the active title.')
   valid()
   playback=await verifyPlayback(signal,3500)
   if(!playback.playing)throw new BrowserActionError('action_verification_failed','Playback did not advance. Check the player for a required user gesture.')
   outcomeSummary=(outcomeSummary||'Player ready')+' - playback advancing'
  }
  const acted=performance.now()
  if(post){
   await wait(()=>post!(),signal,Math.min(maxWait,a.op==='click'&&a.profile?4300:8000),a.op==='click'?'action_outcome_unknown':'action_verification_failed','No verified change after '+a.op+'. The action was not repeated.')

  }
  valid()
  const checked=performance.now()
  observationRoots=collectRoots()
  const {controls,deltaCount,rawElementCount,filteredElementCount}=buildControls()
  const activeProfile=detectActiveProfile()
  const landmarks=collectLandmarks()
  const viewport=readViewport()
  const modalRoot=activeModalRoot()
  const dialogText=modalRoot instanceof Element?extractDialogText(modalRoot):undefined
  const activeLayer=modalRoot instanceof Element?'dialog':(controls.find(c=>c.layer)?.layer)
  let headings:Heading[]|undefined
  let sectionText:string|undefined
  let structuredData:StructuredData|undefined
  let contentOffset:number|undefined
  let contentTotalLength:number|undefined
  let contentTruncated:boolean|undefined
  let text=''
  const pageTitle=clean(document.title)
  const scrollInfo=readScrollInfo()
  const observedQuery=extractObservedQuery(a.op==='search'&&'value'in a?a.value:undefined)
  if(a.op==='status'||a.op==='observe'){
   headings=extractHeadings(12)
   const extracted=extractStructuredData(undefined,0,18,controls)
   if((extracted.profileMetrics&&Object.keys(extracted.profileMetrics).length>0)||extracted.items.length>0||(extracted.pagination&&extracted.pagination.length>0)){
    structuredData=extracted
   }
   if(a.op==='observe'){
    const obsRoot=modalRoot instanceof Element?'dialog,[role=dialog],main,[role=main],#dp,#centerCol,#search,.s-main-slot,article,body':'main,[role=main],#dp,#centerCol,#search,.s-main-slot,article,body'
    text=read(obsRoot,1800,true)
    if(modalRoot instanceof Element&&text.length<120){
     const mainText=read('main,[role=main],#dp,#centerCol,#search,.s-main-slot,article,body',1800,true)
     if(mainText.length>text.length)text=text?`${text}\n${mainText}`.slice(0,1800):mainText
    }
    if(!text)text=read('body',1200,false)
   }else{
    text=pageTitle
   }
  }else if(a.op==='extract_structured'){
   structuredData=extractStructuredData('target'in a?a.target:undefined,'offset'in a?a.offset:0,'limit'in a?a.limit:18,controls)
   headings=extractHeadings(10)
   const lines:string[]=[]
   if(structuredData.profileMetrics){
    lines.push('Metrics: '+Object.entries(structuredData.profileMetrics).map(([k,v])=>k+'='+v).join(', '))
   }
   for(const it of structuredData.items.slice(0,18)){
    const attrStr=it.attrs?Object.entries(it.attrs).filter(([k])=>k!=='price'&&k!=='stars').map(([k,v])=>k+'='+v).join(', '):''
    lines.push(`[${it.id||it.kind}] ${it.title}${it.value?' ('+it.value+')':''}${attrStr?' {'+attrStr+'}':''}${it.url?' '+it.url:''}`)
   }
   if(structuredData.truncated)lines.push(`More records available (offset=${(structuredData.offset||0)+structuredData.items.length}, total=${structuredData.totalCount})`)
   if(structuredData.pagination?.length)lines.push('Pagination: '+structuredData.pagination.join(', '))
   text=lines.join('\n')||pageTitle
  }else if(a.op==='scroll_to'||a.op==='scroll'){
   headings=extractHeadings(8)
   text=outcomeSummary||(`Scroll ${scrollInfo.scrollY}/${scrollInfo.maxScrollY}${scrollInfo.atBottom?' (at bottom)':''}`)
  }else if(a.op==='inspect'){
   text=JSON.stringify(inspected||{})
  }else if(a.op==='title'){
   text=pageTitle
  }else if(a.op==='headings'){
   headings=extractHeadings(a.limit)
   text=(pageTitle?'Title: '+pageTitle+'\n':'')+headings.map(h=>'H'+h.level+': '+h.text).join('\n')
  }else if(a.op==='section'){
   sectionText=extractSection(a.target)
   if(!sectionText)throw new BrowserActionError('dom_element_not_found','Section "'+a.target+'" was not found on this page.')
   text=sectionText
  }else if(a.op==='check_playback'||a.op==='play_media'||a.op==='set_playback_rate'){
   text=a.op==='set_playback_rate'
    ?`Playback speed: ${playback?.playbackRate??1}x`
    :playback?.playing
     ?`Playing (${playback.currentTime}s${playback.duration?' / '+playback.duration+'s':''}, ${playback.playbackRate??1}x, readyState=${playback.readyState})`
     :`Not playing (paused=${playback?.paused??true}, readyState=${playback?.readyState??0})`
  }else if(a.op==='find_in_page'){
   const refByEl=new Map<HTMLElement,string>()
   for(const [id,info] of refs.entries())refByEl.set(info.e,id)
   const lines=findMatches.map(mItem=>{
    const rid=refByEl.get(mItem.el)
    const head=(rid?rid+' ':'')+mItem.text
    return mItem.context?`${head}\n  Context: ${mItem.context}`:head
   })
   text=lines.length?`Ctrl+F "${clean(findQuery,60)}" (${lines.length} match(es)):\n`+lines.join('\n'):`Ctrl+F "${clean(findQuery,60)}": no matches in DOM.`
  }else if(a.op==='hover'||a.op==='press_key'||a.op==='wait_condition'){
   headings=extractHeadings(6)
   text=outcomeSummary||pageTitle
  }else if(a.op==='read'){
   const rootSel=document.querySelector('main,[role=main],#dp,#centerCol,#search,.s-main-slot,article,[role=article]')?'main,[role=main],#dp,#centerCol,#search,.s-main-slot,article,[role=article]':'body'
   const chunk=readChunked(rootSel,a.offset??0,a.limit??2600,true)
   text=chunk.text||read('body',a.limit??2600,false)
   contentOffset=chunk.offset
   contentTotalLength=chunk.totalLength
   contentTruncated=chunk.truncated
   if(!text)throw new BrowserActionError('dom_element_not_found','No matching visible content')
  }else{
   const q=({article:document.querySelector('article')?'article':'main,[role=main],#dp,#centerCol,body',paragraphs:'p',tables:'th,td'} as Record<string,string>)[a.op]
   const readLinks=()=>{
    const mainRoot=document.querySelector('main,[role=main],#search,.s-main-slot,article,[role=article]')
    const extract=(root:ParentNode)=>Array.from(root.querySelectorAll<HTMLAnchorElement>('a[href]')).filter(l=>visible(l)&&cleanUrl(l.href)).slice(0,35).map(l=>clean(l.textContent||'')+' '+cleanUrl(l.href)).join('\n')
    if(mainRoot){
     const scoped=extract(mainRoot)
     if(scoped)return scoped
    }
    return queryAllDeep<HTMLAnchorElement>('a[href]',200).filter(l=>visible(l)&&cleanUrl(l.href)).slice(0,35).map(l=>clean(l.textContent||'')+' '+cleanUrl(l.href)).join('\n')
   }
   text=q?read(q,2600,a.op==='article'):a.op==='links'?readLinks():''
   if((q||a.op==='links')&&!text)throw new BrowserActionError('dom_element_not_found','No matching visible content')
  }
  const loadInfo=inspectLoading()
  if(!readinessBlocker&&loadInfo.docLoading)readinessBlocker='document_loading'
  if(!readinessBlocker&&loadInfo.indicators.length>0)readinessBlocker=loadInfo.indicators[0]
  const observationComplete=document.readyState==='complete'&&!loadInfo.docLoading
  const observationId=crypto.randomUUID()
  observationVersion++
  const safeUrl=location.origin+location.pathname.slice(0,160)
  const dialogsCount=queryAllDeep('dialog[open],[role=dialog],[aria-modal=true]',50).filter(el=>visible(el)&&!isHoverPreviewCard(el)).length
  const interactiveRoles=new Set(['button','link','textbox','searchbox','menuitem','tab','option','combobox','checkbox','radio','switch'])
  const semanticStateVersion=hashSummary([safeUrl,pageTitle,dialogsCount,dialogsCount>0?(dialogText||''):'',activeProfile||'',loadInfo.docLoading?'loading':'ready',controls.filter(c=>interactiveRoles.has(c.role)).map(c=>c.role+':'+c.name+':'+(c.state?.expanded??'')).join('|')].join('\n'))
  lastSemanticStateVersion=semanticStateVersion
  const stateHash=semanticStateVersion
  const awareness=snapshotAwareness()
  lastObs={id:observationId,url:location.href,domVersion,observationVersion,semanticStateVersion,navigationGeneration}
  if(localRecovered&&outcomeSummary)outcomeSummary+=' (recovered locally)'
  const worldState:WorldStateSummary={
   observationId,
   observationVersion,
   semanticStateVersion,
   navigationGeneration,
   awareness,
   frameId:0,
   url:safeUrl,
   title:pageTitle,
   readyState:document.readyState,
   loading:loadInfo.docLoading,
   loadingIndicators:loadInfo.indicators.length?loadInfo.indicators:undefined,
   readinessState:loadInfo.readinessState,
   readinessBlocker,
   observationComplete,
   dialogs:dialogsCount,
   dialogText,
   activeLayer,
   viewport,
   landmarks,
   activeProfile,
   deltaCount,
   stateHash,
   timestamp:Date.now()
  }
  const result:Evidence={
   controls,
   text,
   title:pageTitle,
   url:safeUrl,
   headings,
   sectionText,
   playback,
   activeProfile,
   world:worldState,
   observationId,
   observationVersion,
   semanticStateVersion,
   navigationGeneration,
   awareness,
   landmarks,
   viewport,
   dialogText,
   inspected,
   outcomeSummary,
   alreadyCompleted:alreadyCompleted||undefined,
   observedQuery,
   scrollInfo,
   structuredData,
   rawElementCount:structuredData?.rawElementCount??rawElementCount,
   filteredElementCount:structuredData?.filteredElementCount??filteredElementCount,
   contentOffset,
   contentTotalLength,
   contentTruncated,
   loading:loadInfo.docLoading,
   loadingIndicators:loadInfo.indicators.length?loadInfo.indicators:undefined,
   readinessState:loadInfo.readinessState,
   readinessBlocker,
   observationComplete,
   dialogs:dialogsCount,
   readyMs:ready-start,
   queryMs:performance.now()-checked,
   actionMs:acted-began,
   verifyMs:checked-acted
  }
  return result
 }finally{observationRoots=undefined}
}
if(!world.expInstalled){
 world.expInstalled=true
 // Noise-filtered DOM mutation probe (ignores no-op attribute rewrites and debounces 200ms style animations).
 new MutationObserver(records=>{
  const now=performance.now()
  let real=false
  for(const r of records){
   if(ownMutation(r))continue
   if(r.attributeName&&r.target instanceof Element&&r.oldValue===r.target.getAttributeNS(r.attributeNamespace,r.attributeName))continue
   if(r.attributeName!=='style'){real=true}
   else if(r.target instanceof Element&&now-(styleDebouncer.get(r.target)??-1e9)>200){real=true}
   if(r.attributeName==='style'&&r.target instanceof Element)styleDebouncer.set(r.target,now)
  }
  if(real){domVersion++;lastMutationAt=now}
 }).observe(document.documentElement,{subtree:true,childList:true,attributes:true,attributeOldValue:true,characterData:true})
 // Zero-jank passive environmental awareness listeners.
 document.addEventListener('pointermove',ev=>{
  const now=performance.now()
  if(now-lastPointerAt<100)return
  lastPointerAt=now
  liveAwareness.mousePos={x:Math.round(ev.clientX),y:Math.round(ev.clientY)}
  liveAwareness.updatedAt=Date.now()
 },{passive:true})
 document.addEventListener('mouseover',ev=>{
  const raw=ev.target
  if(!(raw instanceof HTMLElement))return
  const el=(raw.matches(selector)?raw:raw.closest(selector)) as HTMLElement|null
  if(!el||!visible(el)||!isInteractive(el))return
  const label=name(el)
  if(!label||sensitive.test(label))return
  liveAwareness.hoveredEl=new WeakRef(el)
  liveAwareness.hovered={name:label,role:role(el),elementIdentity:computeElementIdentity(el),region:classifyRegion(el)}
  liveAwareness.hoveredAt=performance.now()
  liveAwareness.updatedAt=Date.now()
 },{passive:true})
 document.addEventListener('focusin',ev=>{
  const el=ev.target
  if(!(el instanceof HTMLElement)||el.closest(privateZone))return
  const editable=el instanceof HTMLInputElement&&['text','search',''].includes(el.type)&&!el.readOnly&&!el.disabled||el.getAttribute('role')==='textbox'||el.getAttribute('role')==='searchbox'
  const label=name(el)
  if(sensitive.test(label))return
  liveAwareness.focused={name:label,role:role(el),editable,elementIdentity:computeElementIdentity(el)}
  liveAwareness.updatedAt=Date.now()
 },{passive:true})
 document.addEventListener('focusout',()=>{
  liveAwareness.focused=undefined
  liveAwareness.updatedAt=Date.now()
 },{passive:true})
 document.addEventListener('selectionchange',()=>{
  clearTimeout(selectionTimer)
  selectionTimer=setTimeout(()=>{
   const ae=document.activeElement
   if(ae instanceof HTMLElement&&ae.closest(privateZone)){liveAwareness.selectedText='';return}
   const raw=window.getSelection()?.toString()||''
   liveAwareness.selectedText=clean(raw,200)
   liveAwareness.updatedAt=Date.now()
  },80)
 },{passive:true})
 window.addEventListener('exp-route',()=>{syncNavigationGeneration()})
 window.addEventListener('pagehide',()=>settle())
 window.addEventListener('pageshow',e=>{
  if(e.persisted){
   refs.clear()
   lastObs=undefined
   lastMainItems=[]
   previousControlKeys.clear()
   previousControlUrl=''
   domVersion++
   navigationGeneration++
   window.dispatchEvent(new Event('exp-route'))
  }
 })
 chrome.runtime.onMessage.addListener((m,sender,reply)=>{
  if(sender.id!==chrome.runtime.id)return
  if(m.kind==='route'){syncNavigationGeneration();window.dispatchEvent(new Event('exp-route'));return}
  if(m.kind==='settle'){settle(m.run);return}
  if(m.kind==='stop'){
   if(!m.run||latest===m.run)mutatingController?.abort()
   for(const [,c] of readControllers)c.abort()
   readControllers.clear()
   return
  }
  if(m.kind!=='dom')return
  const op=m.action?.op
  const isRead=readOnlyOps.has(op)
  const localCtrl=new AbortController()
  const reqKey=m.run+':'+Math.random().toString(36).slice(2,8)
  if(isRead){
   readControllers.set(reqKey,localCtrl)
  }else{
   mutatingController?.abort()
   mutatingController=localCtrl
   latest=m.run
  }
  run(m,localCtrl.signal).then(
   data=>reply({data}),
   e=>reply({error:e.message,errorCode:e instanceof BrowserActionError?e.code:undefined})
  ).finally(()=>{
   if(isRead)readControllers.delete(reqKey)
   else if(mutatingController===localCtrl)mutatingController=undefined
  })
  return true
 })
}
import {titleScore} from '../intelligence/media'
