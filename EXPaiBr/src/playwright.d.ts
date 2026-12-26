declare module 'virtual:playwright-dom' {
 export function accessibleName(el:Element):string
 export function isElementVisible(el:Element):boolean
 export function getAriaRole(el:Element):string|null
 export function hitTarget(el:Element,x:number,y:number):boolean
 export function dispatch(el:Element,type:string,init:MouseEventInit):void
}
