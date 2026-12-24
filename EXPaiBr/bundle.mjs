import {build} from "vite"
import {copyFile} from "node:fs/promises"
await build({configFile:false,publicDir:false,build:{emptyOutDir:false,lib:{entry:"src/content/index.ts",formats:["iife"],name:"EXPaiBr",fileName:()=>"content.js"}}})
await copyFile("manifest.json","dist/manifest.json")
