import * as React from "react";
import {join,dirname} from "node:path";
import {existsSync} from "node:fs";
import {mkdir} from "node:fs/promises";

const uiDir=join(import.meta.dir,"../../ui");
/** Leaves built panels out of a test bundle; `found` gets each one's file name. */
export const builtPanels=(found:(name:string)=>void=()=>{}):import("bun").BunPlugin=>({name:"built-panels",setup(build){
  build.onResolve({filter:/\/ui\/[A-Za-z]+\.mjs$/},args=>{
    const file=join(dirname(args.importer),args.path);
    if(dirname(file)!==uiDir)return undefined;
    found(file.slice(uiDir.length+1));
    return {path:args.path,external:true};
  });
}});
/** Bun keeps the original specifier for externals: point it at the served copy. */
export const servedPanels=(code:string)=>code.replace(/(["'])(?:\.\.\/)+ui\/([A-Za-z]+\.mjs)\1/g,"$1/__card-assets/ui/$2$1");
export const importMap='<script type="importmap">{"imports":{"react":"/__card-assets/react.js","react/jsx-runtime":"/__card-assets/jsx.js","react/jsx-dev-runtime":"/__card-assets/jsx.js","@apteva/ui-kit":"/__card-assets/ui-kit.js"}}</script>';

/** A real dashboard-like import map: app cards and host share one React runtime. */
export async function buildAppCardAssets(outdir:string) {
  await mkdir(outdir,{recursive:true});
  let workspace=import.meta.dir;
  while(!existsSync(join(workspace,"ui-kit/src/index.ts"))) {
    const parent=dirname(workspace);if(parent===workspace)throw Error("Workspace UI-kit source not found");workspace=parent;
  }
  const vendor=join(outdir,"react-entry.ts");
  await Bun.write(vendor,`import React from ${JSON.stringify(Bun.resolveSync("react",import.meta.dir))};export default React;${Object.keys(React).filter(key=>key!=="default"&&/^[A-Za-z_$][\w$]*$/.test(key)).map(key=>`export const ${key}=React.${key};`).join("")}`);
  const jsx=join(outdir,"jsx-entry.ts");
  await Bun.write(jsx,'import {createElement,Fragment} from "react";export {Fragment};export function jsx(type,props,key){return createElement(type,key===undefined?props:{...props,key});}export const jsxs=jsx;export const jsxDEV=jsx;');
  const entries=[
    {entry:vendor,name:"react.js",external:[]},
    {entry:jsx,name:"jsx.js",external:["react"]},
    {entry:join(workspace,"ui-kit/src/index.ts"),name:"ui-kit.js",external:["react","react/jsx-runtime"]},
    {entry:join(import.meta.dir,"app-card-host.tsx"),name:"host.js",external:["react","react/jsx-runtime","@apteva/ui-kit"]},
  ];
  const files=new Map<string,Blob>();
  // Serve the built panel bundles byte for byte, as the dashboard loads them.
  // Re-bundling minified output lets Bun rename a parameter onto a top-level
  // name it shadows (seen with Bun 1.3.13), which tests the wrong code.
  const panels=builtPanels(name=>files.set(`/__card-assets/ui/${name}`,Bun.file(join(uiDir,name))));
  // A UI-kit checkout without installed packages borrows this repo's copies.
  const kit=join(workspace,"ui-kit")+"/";
  const borrowed:import("bun").BunPlugin={name:"ui-kit-packages",setup(build){
    build.onResolve({filter:/^[^./]/},args=>{
      // React stays the page's single shared copy.
      if(/^react(-dom)?(\/|$)/.test(args.path)||!args.importer.startsWith(kit)||existsSync(join(kit,"node_modules")))return undefined;
      try{return {path:Bun.resolveSync(args.path,import.meta.dir)}}catch{return undefined}
    });
  }};
  for(const {entry,name,external} of entries){
    const result=await Bun.build({entrypoints:[entry],target:"browser",format:"esm",external,plugins:[panels,borrowed],define:{"process.env.NODE_ENV":'"production"'}});
    if(!result.success)throw new AggregateError(result.logs,"App card test host build failed");
    files.set(`/__card-assets/${name}`,new Blob([servedPanels(await result.outputs[0].text())],{type:"text/javascript"}));
  }
  return files;
}
export const appCardHTML=`<!doctype html><html><head><meta name="viewport" content="width=device-width,initial-scale=1">${importMap}<style>body{margin:0;background:#0a0a0a;color:#eee;font-family:Arial}img,iframe{max-width:100%}</style></head><body><div id="root"></div><script type="module" src="/__card-assets/host.js"></script></body></html>`;
