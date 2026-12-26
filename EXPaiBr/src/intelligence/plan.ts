import {plan,sensitive,type Step} from '../browser/schema.ts'
import {mediaPlan,profilePhrase} from './media.ts'
export function parse(text:string){
 const media=mediaPlan(text)
 if(media)return media
 const actions=[]
 for(const raw of text.split(/\s+then\s+(?=(?:[^"]*"[^"]*")*[^"]*$)/i)){
  const s=raw.trim().replace(/^please\s+/i,'')
  const sec=s.match(/^find (?:the )?([A-Za-z0-9 _-]{2,48}) section(?: (?:of|on|in) (?:the |this )?(?:current )?(?:webpage|page))?$/i)
  const prof=profilePhrase(s).match(/^(?:select|choose|pick) (?:the )?([\w -]{1,40}) profile[.!]?$/i)??s.match(/^select profile ([A-Za-z0-9 _-]{1,40})$/i)
  const m=s.match(/^(click|focus|hover|inspect|expand|wait for|play|pause|scroll|search(?: for)?|open|navigate(?: to)?|go to|switch to tab|switch to) (.+)$/i)
  const keyMatch=s.match(/^press(?:\s+key)?\s+(Enter|Escape|Tab|ArrowDown|ArrowUp|ArrowLeft|ArrowRight|Space|PageDown|PageUp|Home|End)$/i)
  const pair=s.match(/^(insert|select) "([^"]+)" (?:in|into|from) (.+)$/i)
  if(sec)actions.push({op:'section',target:sec[1].trim()})
  else if(prof)actions.push({op:'select_profile',target:prof[1].trim()})
  else if(keyMatch)actions.push({op:'press_key',key:keyMatch[1]})
  else if(pair)actions.push({op:pair[1].toLowerCase(),target:pair[3],value:pair[2]})
  else if(m){
   const verb=m[1].toLowerCase(), v=m[2].replace(/^"(.*)"$/,'$1')
   if(verb==='click')actions.push({op:'click',target:v.replace(/^on\s+/i,'').replace(/^the\s+(.+?)\s+(?:button|link)$/i,'$1').replace(/^"(.+)"$/,'$1')})
   else if(verb.startsWith('search'))actions.push({op:'search',value:v})
   else if(verb==='scroll')actions.push({op:verb,value:v})
   else if(verb==='switch to tab')actions.push({op:'switch',tab:Number(v)})
   else if(verb==='switch to')actions.push({op:'switch',target:v.replace(/\s+tab$/i,'').trim()})
   else if(/^(open|navigate|go)/.test(verb))actions.push({op:verb==='open'?'open':'navigate',url:v})
   else actions.push({op:verb==='wait for'?'wait':verb,target:v})
  }else{
   const key=s.toLowerCase().replace(/^(read |show |list |extract |go |capture )/,'').replace(/^(the |visible )/,'').replace(/ (page|tab)$/,'')
   const op=({text:'read',page:'read',read_content:'read',screenshot:'snapshot','authorized tabs':'tabs','section headings':'headings','page title':'title','title':'title','check playback':'check_playback'} as Record<string,string>)[key]??key
   actions.push({op})
  }
 }
 const result=plan.safeParse(actions)
 return result.success? result.data:null
}
export function enforce(text:string,steps:Step[],generated=false){
 if(sensitive.test(text))throw Error('Sensitive request blocked. Handle it manually.')
 for(const a of steps){
  if(/read.only|do not (?:change|interact)|don.t (?:change|interact)/i.test(text)&& !/^(read|article|headings|section|paragraphs|tables|links|controls|status|tabs|wait)$/.test(a.op))throw Error('Read-only restriction')
  if(/(?:do not|don.t|never|no) (click|submit|press|play|watch|select|search)|stop before/i.test(text)&& /^(search|click|select|select_profile|open_result|press_key|expand|insert|play|play_media|set_playback_rate|pause)$/.test(a.op))throw Error('Interaction restricted')
  if(generated&&['open_result','set_playback_rate','play_media'].includes(a.op))throw Error('Use an explicit playback request')
  if(/current tab|this tab/i.test(text)&& /^(open|switch|close)$/.test(a.op))throw Error('Stay on current tab')
  if(a.op==='reload'&&(!/\b(reload|refresh)\b/i.test(text)||/no|don.t|avoid|without|never/i.test(text)))throw Error('Reload restricted')
  if(generated&&(('value'in a&&a.op!=='scroll'&&!text.includes(a.value))||('url'in a&&!text.includes(a.url))||/^(close|switch|snapshot)$/.test(a.op)))throw Error('Use an explicit command for this action')
 }
}
