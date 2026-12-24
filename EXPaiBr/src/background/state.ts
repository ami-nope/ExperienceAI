import {defaults,type Step,type Phase,type Evidence} from '../browser/schema.ts'
export function initial(){
 return {
  p:{...defaults},
  connected:false,
  online:false,
  vpsConnected:false,
  vpsProtocolCompatible:false,
  serverAssistance:false,
  protocolVersion:0,
  providers:{} as Record<string,boolean>,
  serverDiagnostic:'Connecting to ExperienceAI desktop client...',
  nativeMs:0,
  vpsMs:0,
  currentTabStatus:'No tab selected',
  currentTabOrigin:'',
  title:'',
  phase:'Idle' as Phase,
  running:false,
  started:0,
  elapsed:0,
  objective:'',
  steps:[] as Step[],
  index:0,
  error:'',
  result:'',
  approval:'',
  provider:'Native DOM',
  usage:[] as {provider:string,ms?:number,tokens?:number,cost?:number}[],
  observed:undefined as Evidence|undefined,
  history:[] as string[],
  events:[] as string[],
  frames:0,
  learned:false,
  loading:false
 }
}
export type State=ReturnType<typeof initial>
