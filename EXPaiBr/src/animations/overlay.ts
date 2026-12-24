export function glow(label:string,el?:Element){
 const host=document.createElement('div')
 host.style.cssText='all:initial!important;position:fixed!important;inset:0!important;z-index:2147483647!important;pointer-events:none!important;contain:strict!important'
 const root=host.attachShadow({mode:'closed'})
 root.innerHTML='<style>*{pointer-events:none}section{position:absolute;inset:0;border:2px solid;border-image:linear-gradient(125deg,#4eebff,#987bff,#ef87ea,#63f0e3) 1;animation:b 1.6s infinite alternate}span{position:absolute;right:18px;bottom:18px;padding:8px 14px;border-radius:20px;color:white;background:#17132fee;font:13px system-ui}i{display:inline-block;vertical-align:middle;margin-right:7px;width:17px;height:17px;border-radius:50%;background:conic-gradient(cyan,#6e63ff,#ff99ee,cyan);animation:r 2s linear infinite}div{position:absolute;box-shadow:0 0 15px #6becff;border-radius:6px;outline:2px solid #91e4ff;animation:b .5s both}@keyframes r{to{transform:rotate(360deg)}}@keyframes b{from{opacity:.3}to{opacity:.95}}@media(prefers-reduced-motion:reduce){*{animation:none!important}}</style><section></section><span><i></i></span>'
 root.querySelector('span')!.append(label)
 if(el){const b=el.getBoundingClientRect(),ring=document.createElement('div');Object.assign(ring.style,{left:b.left+'px',top:b.top+'px',width:b.width+'px',height:b.height+'px'});root.append(ring)
 if(b.bottom>innerHeight-70)root.querySelector('span')!.style.cssText='top:18px;bottom:auto'}
 document.documentElement.append(host)
 const hide=()=>{host.style.visibility=document.hidden?'hidden':'visible';for(const a of root.getAnimations())document.hidden?a.pause():a.play()}
 document.addEventListener('visibilitychange',hide);hide()
 return ()=>{host.remove();document.removeEventListener('visibilitychange',hide)}
}
