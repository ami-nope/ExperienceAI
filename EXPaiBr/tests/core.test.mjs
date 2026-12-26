import test from 'node:test'
import assert from 'node:assert/strict'
import {step,plan,allowed,defaults,site,clean} from '../src/browser/schema.ts'
import {parse,enforce} from '../src/intelligence/plan.ts'

test('closed registry and bounded plans',()=>{
 for(const cmd of [{op:'eval'},{op:'read',script:'foo'},{op:'click',target:'Password'},{op:'navigate',url:'javascript:void(0)'}])
  assert.ok(!step.safeParse(cmd).success)
 assert.ok(!plan.safeParse(Array(9).fill({op:'read'})).success)
 assert.ok(step.safeParse({op:'headings'}).success)
 assert.ok(step.safeParse({op:'section',target:'Glossary'}).success)
 assert.ok(step.safeParse({op:'find_in_page',query:'Dune'}).success)
 assert.ok(!step.safeParse({op:'find_in_page',query:'password'}).success)
})

test('tab, trusted sites, and persistent Browser Autopilot binding',()=>{
 const p={...defaults,armed:true,tab:7,origin:'https://example.org'}
 assert.ok(allowed(p,7,p.origin+'/article'))
 assert.ok(!allowed(p,8,p.origin))
 assert.ok(!allowed(p,7,p.origin+'.example.com'))
 p.mode='Trusted sites';p.origins=[p.origin]
 assert.ok(allowed(p,8,p.origin))
 assert.ok(!allowed(p,8,p.origin,true))
 p.mode='Browser Autopilot';p.autopilotGranted=true
 assert.ok(allowed(p,99,'https://en.wikipedia.org/wiki/AI'))
 assert.ok(!allowed(p,99,'https://en.wikipedia.org/wiki/AI',true))
 assert.ok(!allowed(p,99,'chrome://settings'))
 p.autopilotGranted=false
 assert.ok(!allowed(p,99,'https://en.wikipedia.org/wiki/AI'))
 for(const u of ['chrome://settings','https://user@example.org','file:///a','https://x.test/?token=3'])
  assert.equal(site(u),'')
 assert.equal(clean('auth token xyz'),'')
})

test('user restrictions constrain proposed actions',()=>{
 for(const [text,action] of [
  ['do not reload','reload'],
  ['do not click','click Pay'],
  ['read-only','scroll up'],
  ['use current tab','close'],
  ['do not submit','search x'],
  ['stop before confirmation','click OK']
 ]) assert.throws(()=>enforce(text,parse(action)))
 assert.throws(()=>enforce('search blue',parse('search green'),true))
})

test('exact insertion, section lookup, and sequence parsing',()=>{
 assert.deepEqual(parse('insert "A B!" into Search then read article'),[{op:'insert',value:'A B!',target:'Search'},{op:'article'}])
 assert.deepEqual(parse('find the glossary section of the current page'),[{op:'section',target:'glossary'}])
 assert.deepEqual(parse('read section headings'),[{op:'headings'}])
})
import {matchingTitles,titleScore} from '../src/intelligence/media.ts'
test('media route keeps literal query and uses only current matching cards',()=>{
 const steps=parse('open netflix and select any profile and search for breakin bad and play in 2x')
 assert.deepEqual(steps.map(s=>s.op),['navigate','select_profile','search','open_result','play_media','set_playback_rate'])
 assert.equal(steps[2].value,'breakin bad')
 assert.equal(steps[5].rate,2)
 const cards=[{name:'Breaking Bad',role:'link'},{name:'Breaking Bad',kind:'profile'},{name:'A Breaking Bad Movie'}]
 assert.deepEqual(matchingTitles(steps[2].value,cards),[cards[0]])
 assert.equal(titleScore('dune part two','Dune: Part Two'),2)
 assert.equal(titleScore('dune part 2','Dune: Part II'),2)
 assert.equal(titleScore('BB','Breaking Bad'),1)
 assert.equal(titleScore('June part two','Dune: Part Two'),1)
 assert.equal(titleScore('Breaking Bad','El Camino: A Breaking Bad Movie'),0)
 assert.throws(()=>enforce('do not click',steps))
})
test('named, leftmost and single-click routes stay local',()=>{
 for(const [phrase,name] of [['first profile from the left','leftmost'],['profile AMIYA','AMIYA']]){
  const steps=parse('Open Netflix, select the '+phrase+', search for Breaking Bad and play it at 2x.')
  assert.equal(steps[1].target,name)
  assert.equal(steps[2].value,'Breaking Bad')
  assert.equal(steps[5].rate,2)
 }
 assert.deepEqual(parse('click on the Reports button'),[{op:'click',target:'Reports'}])
 assert.deepEqual(parse('click on this'),[{op:'click',target:'this'}])
})
test('speech transcription keeps profile, title and speed separate',()=>{
 const steps=parse('Open Netflix select the profile AMIYA search for breaking bad play it into X')
 assert.equal(steps[1].target,'AMIYA')
 assert.equal(steps[2].value,'breaking bad')
 assert.equal(steps[5].rate,2)
})
