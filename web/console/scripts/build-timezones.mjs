// IANA tzdb 2026f, public domain. Generate both consumers from the same local
// source so first paint and Vue resolve exactly the same geographic point.
import { readFile, writeFile } from 'node:fs/promises'
const base=new URL('../',import.meta.url),source=new URL('scripts/data/tzdb-2026f/',base)
const points={}
const decimal=value=>{
  const sign=value[0]==='-'?-1:1, digits=value.slice(1),degrees=digits.length%2===0?2:3
  return Math.round(sign*(+digits.slice(0,degrees)+ +digits.slice(degrees,degrees+2)/60+ +(digits.slice(degrees+2)||0)/3600)*1e4)/1e4
}
for(const line of (await readFile(new URL('zone.tab',source),'utf8')).split('\n')) {
  if(!line||line.startsWith('#'))continue
  const [,coordinate,zone]=line.split('\t'),parts=coordinate.match(/[+-]\d+/g)
  points[zone]=[decimal(parts[0]),decimal(parts[1])]
}
for(let offset=-14;offset<=12;offset++)points[`Etc/GMT${offset<0?'': '+'}${offset}`]=[0,(((-offset*15)+540)%360)-180]
for(const name of ['UTC','GMT','Etc/UTC','Etc/GMT','UCT','Universal','Zulu','Greenwich'])points[name]=[0,0]
const links=(await readFile(new URL('backward',source),'utf8')).split('\n').filter(line=>line.startsWith('Link')).map(line=>{
  const [,target,alias]=line.split(/\s+/),original=line.match(/#=\s*(\S+)/)?.[1]
  return {target,alias,original}
})
for(let pass=0;pass<3;pass++)for(const {target,alias,original} of links) {
  if(!points[alias])points[alias]=points[original]??points[target]
}
const sorted=Object.fromEntries(Object.entries(points).filter(([,point])=>point).sort(([a],[b])=>a.localeCompare(b)))
const json=JSON.stringify(sorted)
await writeFile(new URL('src/timezone-points.json',base),json+'\n')
const bootstrap=new URL('public/appearance-init.js',base)
let text=await readFile(bootstrap,'utf8')
const block=`  // BEGIN GENERATED TIMEZONE POINTS (IANA 2026f; scripts/build-timezones.mjs)\n  var timeZonePoints = ${json}\n  window.__qalumTimeZonePoints = timeZonePoints\n  // END GENERATED TIMEZONE POINTS\n`
text=text.includes('// BEGIN GENERATED TIMEZONE POINTS')?text.replace(/  \/\/ BEGIN GENERATED TIMEZONE POINTS[\s\S]*?  \/\/ END GENERATED TIMEZONE POINTS\r?\n/,block):text.replace('  var place = null\n','  var place = null\n'+block)
await writeFile(bootstrap,text)
console.log(`Generated ${Object.keys(sorted).length} timezone points`)
