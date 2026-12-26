import {readFile,copyFile} from 'node:fs/promises'
import {dirname,join} from 'node:path'
import {fileURLToPath} from 'node:url'
import {parse,parseExpressionAt} from 'acorn'

// MV3 runs in the user's isolated extension world. Bundle only the browser
// primitives we use from the pinned Playwright release. No runtime evaluation,
// debugger, recorder, arbitrary selector API or Node driver in the extension.
export async function playwrightDOM(){
 const root=dirname(fileURLToPath(import.meta.resolve('playwright-core/package.json')))
 const bundle=await readFile(join(root,'lib/coreBundle.js'),'utf8')
 const marker=bundle.indexOf('generated/injectedScriptSource.ts')
 const start=bundle.indexOf("'\\nvar __commonJS",marker)
 const options={ecmaVersion:'latest'}
 if(marker<0||start<0)throw Error('Unsupported Playwright bundle. Check the locked version.')
 const source=parseExpressionAt(bundle,start,options).value
 const nodes=parse(source,options).body
 const declarations=nodes.filter(n=>n.type==='FunctionDeclaration'||n.type==='VariableDeclaration')
 const injected=declarations.find(n=>n.declarations?.[0].id.name==='InjectedScript')
 const methods=injected.declarations[0].init.body.body
 const slice=n=>source.slice(n.start,n.end)
 const method=name=>slice(methods.find(m=>m.key.name===name))
 const code=declarations.filter(n=>n!==injected&&n.declarations?.[0].id.name!=='UtilityScript').map(slice).join('\n')+ `
 const driver={window,document,previewNode:()=>'',_browserName:'chromium',
  _eventTypes:new Map([['click','mouse'],['mouseover','mouse'],['mouseenter','mouse'],['pointerover','pointer'],['pointerenter','pointer']]),
  ${method('expectHitTarget')},
  ${method('dispatchEvent')}
 }
 export {getElementAccessibleNameText as accessibleName,isElementVisible,getAriaRole}
 export const hitTarget=(el,x,y)=>driver.expectHitTarget({x,y},el)==='done'
 export const dispatch=(el,type,init)=>driver.dispatchEvent(el,type,init)
 `
 await Promise.all(['LICENSE','NOTICE','ThirdPartyNotices.txt'].map(file=>copyFile(join(root,file),'dist/playwright-'+file)))
 const id='virtual:playwright-dom'
 return {name:'playwright-dom',resolveId:key=>key===id?'\0'+id:null,load:key=>key==='\0'+id?code:null}
}
