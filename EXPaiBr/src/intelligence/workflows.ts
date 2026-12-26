import {digest} from '../browser/observe'
import type {Control,Step} from '../browser/schema'
// Scope hints to an exact task, origin, page and freshly observed control set.
// Never persist a label, URL, input value, element ID, or screenshot.
type Hint={page:string,selector:string,op:Step['op'],ready:'visible-enabled',post:'fresh-evidence',recovery:'observe-again'}
type Store=Record<string,Hint[]>
export class Workflow {
 private used:Hint[]=[]
 private previous:Hint[]=[]
 key=''
 hits=0
 async load(origin:string,steps:Step[]){
 this.used=[];this.previous=[];this.hits=0;this.key=''
 if(steps.some(a=>'value' in a))return
 this.key=await digest(origin+JSON.stringify(steps))
 this.previous=((await chrome.storage.local.get('patterns')).patterns as Store)?.[this.key]||[]
 }
 async choose(url:string,controls:Control[],options:Control[],op:Step['op']){
 if(!this.key)return
 const [page,selectors]=await Promise.all([
  digest(url+'|'+controls.map(c=>c.role+':'+c.name).join('|')),
  Promise.all(options.map(c=>digest(c.role+'|'+c.name)))
 ])
 const saved=this.previous[this.used.length]
 if(saved&&(saved.page!==page||saved.op!==op||!selectors.includes(saved.selector))){
 this.previous=[]
 const {patterns}=await chrome.storage.local.get('patterns')
 if(patterns){delete (patterns as Store)[this.key];await chrome.storage.local.set({patterns})}
 }
 const match=this.previous[this.used.length]?.selector
 const matches=options.filter((_,i)=>selectors[i]===match)
 if(matches.length===1)this.hits++
 return {target:matches.length===1?matches[0]:undefined,record:(target:Control)=>this.used.push({op,page,selector:selectors[options.indexOf(target)],ready:'visible-enabled',post:'fresh-evidence',recovery:'observe-again'})}
 }
 async save(){
 if(!this.key||!this.used.length)return false
 const store=(await chrome.storage.local.get('patterns')).patterns as Store||{}
 store[this.key]=this.used
 await chrome.storage.local.set({patterns:Object.fromEntries(Object.entries(store).slice(-24))})
 return true
 }
}
