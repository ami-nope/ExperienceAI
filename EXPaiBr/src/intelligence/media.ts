import {plan, danger, type Control} from '../browser/schema.ts'

const services:Record<string,string> = {
 netflix:'https://www.netflix.com/', youtube:'https://www.youtube.com/',
 'prime video':'https://www.primevideo.com/', hulu:'https://www.hulu.com/'
}

// Parse a whole request only. Preserve spelling in the search box, including
// informal spellings. Resolve the title against real results afterwards.
export function profilePhrase(text:string){
 return text
  .replace(/\b(select|choose|pick) (?:the )?(?:first profile(?: from (?:the )?left)?|leftmost profile)\b/ig,'$1 leftmost profile')
  .replace(/\b(select|choose|pick) (?:the )?profile ["']?([\w-]+)["']?(?=[,\s]|$)/ig,'$1 $2 profile')
}
export function mediaPlan(text:string){
 text=profilePhrase(text)
 text=text.trim().replace(/\b(play|watch)\s+(?:it\s+)?into\s+x(?:\s+speed)?[.!?]*$/i,'$1 in 2x')
 text=text.replace(/^(open\s+[\w ]+?)\s+select the profile ([\w-]+) search for /i,'$1 and select $2 profile and search for ')
 const m=text.trim().match(/^(?:please\s+)?(?:open\s+(netflix|youtube|prime video|hulu|https?:\/\/[^\s,]+)[,\s]+(?:(?:and|then)\s+)?)?(?:(?:select|pick|choose)\s+(?:my\s+)?([\w-]{1,32})\s+profile[,\s]+(?:(?:and|then)\s+)?)?search(?: for)?\s+"?([^",;]{2,80}?)"?[,\s]+(?:(?:and|then)\s+){0,2}(?:play|watch)(?: it)?(?:\s+(?:in|at)\s+(\d+(?:\.\d+)?)\s*x(?: speed)?)?[.!]?$/i)
 if(!m)return null
 const [,service,profile,query,speed]=m
 if(/\b(?:do not|don't|never|without|read.only|stop before|then|and click)\b/i.test(query))return null
 return plan.parse([
 ...(service?[{op:'navigate',url:services[service.toLowerCase()]??service}]:[]),
 ...(profile?[{op:'select_profile',target:profile}]:[]),
 {op:'search',value:query},{op:'open_result',target:query},{op:'play_media',target:'Play'},
 ...(speed?[{op:'set_playback_rate',rate:Number(speed)}]:[])
 ])
}

export function titleScore(query:string,label:string){
 const words=(s:string)=>s.trim().toLowerCase().replace(/\s+/g,' ')
 const q=words(query), parts=q.split(' ')
 if(words(label)===q)return 2
 const actual=words(label).split(' ')
 if(parts.length<2||actual.length!==parts.length)return 0
 const diff=parts.filter((v,i)=>v!==actual[i])
 return diff.length===1&&parts.every((v,i)=>v===actual[i]||v.length>=4&&v.endsWith('in')&&actual[i]===v+'g')?1:0
}
export function matchingTitles(query:string,controls:Control[]){
 const safe=controls.filter(c=>c.region!=='chrome'&&!c.state?.disabled&&!c.kind&&!/textbox|searchbox/.test(c.role)&&!danger.test(c.name)&&!/\b(?:trailer|preview|rent)\b/i.test(c.name))
 const exact=safe.filter(c=>titleScore(query,c.name)===2)
 return exact.length?exact:safe.filter(c=>titleScore(query,c.name)===1)
}
