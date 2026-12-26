let host:HTMLElement|undefined,root:ShadowRoot|undefined,owner=''
const ownNodes=new WeakSet<Node>()
export function ownMutation(record:MutationRecord){
 return ownNodes.has(record.target)||record.type==='childList'&&
  [...record.addedNodes,...record.removedNodes].every(node=>ownNodes.has(node))
}
let expiry:ReturnType<typeof setTimeout>|undefined
export function settle(run?:string){
 if(run&&owner!==run)return
 clearTimeout(expiry)
 const old=host
 if(root?.querySelector('aside')&&run){
  root.querySelector('section')?.remove()
  root.querySelector('span')?.remove()
  setTimeout(()=>old?.remove(),550)
 }else old?.remove()
 host=root=undefined
 owner=''
}
export function glow(run:string,label:string){
 if(!host?.isConnected){
  host=document.createElement('div')
  ownNodes.add(host)
  host.setAttribute('aria-hidden','true')
  host.style.cssText='all:initial!important;position:fixed!important;inset:0!important;z-index:2147483647!important;pointer-events:none!important;contain:strict!important'
  root=host.attachShadow({mode:'closed'})
  root.innerHTML=`<style>
   *{pointer-events:none}
   section{position:absolute;inset:0;border:2px solid;border-image:linear-gradient(125deg,#50dfff,#9986ff,#f394e0,#66e9eb) 1;animation:breathe 1.6s infinite alternate}
   span{position:absolute;right:18px;bottom:18px;display:flex;align-items:center;gap:9px;padding:8px 14px;border-radius:20px;color:#f4f4ff;background:#19162eef;border:1px solid #c1baff50;box-shadow:0 4px 18px #07032329;font:500 12px system-ui}
   i{width:13px;height:13px;border-radius:50%;background:conic-gradient(cyan,#786bff,#ff99ee,cyan);animation:spin 1.6s linear infinite}
   aside{position:absolute;width:0;height:0}
   svg{position:absolute;filter:drop-shadow(0 2px 3px #24134b80);transform-origin:0 0;animation:tap .54s both}
   aside:before{content:"";position:absolute;inset:-16px;border:2px solid #8feaff;box-shadow:0 0 6px #896eff;border-radius:50%;animation:ring .5s both}
   @keyframes spin{to{transform:rotate(360deg)}}@keyframes breathe{from{opacity:.45}to{opacity:.9}}
   @keyframes tap{0%{transform:translate(5px,6px)}28%{transform:scale(.78)}60%{transform:scale(1.08)}100%{opacity:0}}
   @keyframes ring{from{transform:scale(.15)}to{transform:scale(1.25);opacity:0}}
   @media(prefers-reduced-motion:reduce){*,:before{animation:none!important}}
  </style><section></section><span><i></i><b></b></span>`
  document.documentElement.append(host)
 }
 owner=run
 root!.querySelector('b')!.textContent=label
 clearTimeout(expiry)
 expiry=setTimeout(()=>settle(run),190000) // orphaned worker
}
export function showClick(el:Element){
 if(!root)return
 const box=el.getBoundingClientRect()
 let x=box.left+box.width/2,y=box.top+box.height/2
 for(let frame=el.ownerDocument.defaultView?.frameElement;frame;frame=frame.ownerDocument.defaultView?.frameElement){
  const r=frame.getBoundingClientRect()
  x+=r.left+frame.clientLeft;y+=r.top+frame.clientTop
 }
 const marker=document.createElement('aside')
 marker.style.cssText='left:'+x+'px;top:'+y+'px'
 marker.innerHTML='<svg width="23" height="27" viewBox="-2 -2 25 30"><path d="M0 1Q0 -1 2 0L20 13Q22 15 19 15L12 15L8 23Q7 25 6 22Z" fill="#8970ff" stroke="white" stroke-width="2" stroke-linejoin="round"/><path d="M6 9v2m4-3v2" stroke="white" stroke-width="2" stroke-linecap="round"/></svg>'
 root.append(marker)
 setTimeout(()=>marker.remove(),550)
}
