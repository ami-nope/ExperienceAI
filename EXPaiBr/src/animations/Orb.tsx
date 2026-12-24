import {motion,useReducedMotion} from 'motion/react'
import type {Phase} from '../browser/schema'
export function Orb({phase}:{phase:Phase}){
 const mode=phase==='Waiting for page'?'Observing':phase==='Recovering'?'Thinking':phase.split(' ')[0]
 const still=useReducedMotion()
 return <motion.div aria-hidden className={'orb '+mode} animate={{scale:mode==='Executing'?1.1:mode==='Paused'?.82:1}} transition={still?{duration:0}:{type:'spring',damping:16,stiffness:160}}>
 <div className="aura"/><div className="wave"/><div className="well"><div className="spin">{Array.from({length:9},(_,i)=><i key={i} style={{transform:'rotate('+i*40+'deg) translateY(-14%) rotate(35deg)',borderColor:['#56efff','#a8acff','#f895e8'][i%3]+' transparent transparent',opacity:1-i*.045}}/>)}<b/></div><div className="scan"/></div><div className="spark"/>
 </motion.div>
}
