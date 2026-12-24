import {defineConfig} from "vite"
import tailwind from "@tailwindcss/vite"
export default defineConfig({plugins:[tailwind()],build:{rollupOptions:{onwarn(w,log){if(w.code!=="MODULE_LEVEL_DIRECTIVE")log(w)},input:{popup:"popup.html",panel:"panel.html",worker:"src/background/index.ts"},output:{entryFileNames:"[name].js"}}}})
