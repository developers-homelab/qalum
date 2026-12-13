import type { Phase } from './daylight'
type Stop = [number, string, ...number[]]
type Value = number | number[]
const clamp = (x: number) => Math.max(0, Math.min(1, x))
const ramp = (rows: Stop[]): [number, ...Value[]][] => rows.map(([t, colors, ...values]) => [t, ...colors.split(/\s+/).map(h => h.match(/../g)!.map(x => parseInt(x,16))), ...values])
const skyKeys='sky zenith haze far mid near aura disc cloudInk stars cloud sunY sunX orb-alpha furLight furColor'.split(' ');
const atmosphere=ramp([
 [0,   '09132d 192950 2f4675 324675 293865 1b3050 b9d8ff fff5d6 bfdfff',1,.035,57,456,1,.84,.75],
 [240, '0c1a3d 233863 465b91 394e80 243e6b 1d3056 a9dcff fdfaff c9e5ff',.92,.07,89,538,.89,.82,.65],
 [287, '122957 425f9f 878bbd 6374a2 405582 253e66 a3d6ff e3f5ff aacbff',.74,.09,105,558,.60,.83,.61],
 [307, '203f7c 6889c2 c3aecf 8994bd 6175a1 344e7c b4d8ff daefff abd8ff',.43,.14,128,579,.0,.85,.63],
 [330, '416bb2 9bbce0 f4cbd0 a5a9cb 808eb7 506c9b f4daec ffefdf e2eeff',.12,.28,185,312,0,.91,.69],
 [350, '699bce c0dce7 ffe0c3 c3becf 929fbe 647dab fff0dc fff6df f6f7ff',.02,.45,165,333,.53,.96,.77],
 [364, '81b3d9 d4e9eb fff1c8 cbd0d5 9db2c6 6b92b2 fff3c2 fffce5 ffeee7',0,.49,138,356,.98,1,.88],
 [396, '9ccbef d7ecf6 fff8db c2d7df 97c1cf 73a5b6 fff0c9 fffff3 fffbfa',0,.48,107,383,1,1,.96],
 [475, '8dcaf0 cce9fb fbf9e7 bbd8e6 97c2d3 72a9c2 fff1c6 fffce9 ffffff',0,.52,79,414,1,1,1],
 [720, '71b7eb b0dff9 ebf9ff b2d7ea 90bfd7 6ea7bf fff2bf fff8da ffffff',0,.5,52,481,1,1,1],
 [930, '86bfeb bedef7 fceccb c1cfd8 92b9cc 73a2b5 ffe4a4 fff5c8 fff8ee',0,.49,81,506,1,1,1],
 [1000,'8cace0 f6caad ffdf9e d1a7a9 ab93a7 8684a4 ffcb69 fff6bb ffead4',0,.53,98,518,1,1,1.10],
 [1030,'b097c0 ffbd83 ffd37b db9482 b37e88 8a6988 ffad4a fff7a9 ffe5b0',0,.54,108,524,1,1.03,1.17],
 [1055,'b57595 ff885e ffbe66 d97872 ac5969 835075 ff9137 ffffba ffce8f',0,.47,124,517,1,1.02,1.23],
 [1080,'684583 e46568 ffaa51 ba5d6d 864969 5f3b65 ff792e ffe499 ffb579',.04,.58,149,506,.87,1,1.22],
 [1100,'482d72 a94970 fc7959 974974 723968 492960 f56246 ff8b67 ff9775',.17,.43,185,485,.25,.94,1.09],
 [1118,'382865 743666 da5669 743c6a 52305e 3c2758 ec605b ffac86 fd82a4',.31,.26,201,470,0,.90,.98],
 [1140,'242255 503571 9d516e 624576 43305d 30254e bfb5ff fff1cc df90c5',.54,.16,98,351,.38,.88,.86],
 [1170,'1c2050 393467 70517a 4c4174 39305e 28294a bdceff fff1ce b8b7ff',.79,.1,83,374,.75,.87,.82],
 [1260,'101b3b 232f5b 414a72 3a4470 2b3661 1d2c4d b7d4ff fff4d4 b3d7ff',.98,.04,70,412,.99,.85,.78],
 [1440,'09132d 192950 2f4675 324675 293865 1b3050 b9d8ff fff5d6 bfdfff',1,.035,57,456,1,.84,.75]
]);
const landKeys='clay earth sand shade silt floor bush fern'.split(' ');
const terrain=ramp([
 [0,   '473d55 30283d 746078 17172b 3b324c 463046 34485d 203249'],
 [265, '404362 2e324d 697496 151e36 373a5c 36304d 395878 243958'],
 [300, '504e72 373d63 818bb5 1a2240 41436b 413659 50729b 2c4c70'],
 [329, '726888 4f4c76 c0a8bf 222746 645985 54446c 6b8eb3 375d80'],
 [352, '977c89 6a5776 efc6b5 342a45 846d86 694e64 85a6ae 496e86'],
 [370, 'b18b7a 85616a f7d5ac 422d3d 9e776f 7c5756 94aa96 537982'],
 [420, 'ae7b5f 865347 e9c087 412b2b a3745b 7f513e 879f76 567660'],
 [720, 'ae7354 88553e e7b578 412919 a4684b 805137 819367 506e57'],
 [950, 'b4704e 905037 eeb56e 412523 ad6246 864932 8b9052 5a6c48'],
 [1020,'c76b42 944535 ffba57 421f28 b25432 95462e b18137 6c533c'],
 [1054,'c05d36 8f3832 ff9a35 38182a ac4428 923429 b9652e 694039'],
 [1080,'9e4141 68283d f97739 2c162e 893339 812831 a54e39 572739'],
 [1105,'783653 4d203e e45f4d 27142c 65284e 622042 813755 422038'],
 [1134,'603652 42233f b45469 20172c 522649 502444 613c59 352141'],
 [1190,'503754 38243f 825575 1c172c 44284c 472842 454062 2d2644'],
 [1310,'493c54 33283d 775e78 1a162c 3c2f48 483046 38455e 243046'],
 [1440,'473d55 30283d 746078 17172b 3b324c 463046 34485d 203249']
]);
function shadeAt(r: [number, ...Value[]][], t: number): (string | number)[] {
 const i=Math.max(1,r.findIndex(k=>k[0]>=t)),a=r[i-1],b=r[i],u=clamp((t-a[0])/(b[0]-a[0]));
 return a.slice(1).map((v,j)=>Array.isArray(v)?'rgb('+v.map((x,k)=>Math.round(x+((b[j+1] as number[])[k]-x)*u)).join(',')+')':(v as number)+((b[j+1] as number)-(v as number))*u);
}

export function paintLight(phase: Phase, progress: number): string {
 const ranges = {dawn:[300,420],day:[420,1020],dusk:[1020,1140],night:[1140,1740]}
 const [from,to] = ranges[phase]
 const m = (from+(to-from)*clamp(progress))%1440
 const st = document.documentElement.style
 const set = (k: string, value: string | number) => st.setProperty('--scene-'+k,String(value))
 const sky=shadeAt(atmosphere,m),land=shadeAt(terrain,m)
 skyKeys.forEach((k,i)=>set(k,sky[i])); landKeys.forEach((k,i)=>set(k,land[i]))
 const dark = phase==='dusk'||phase==='night'
 // Readable surfaces keep a stable contrast pair through each time period.
 const surface = dark ? (phase==='dusk'?'#352137':'#182940') : '#fcfeff'
 const ground = dark ? (phase==='dusk'?'#281929':'#101b2e') : (phase==='dawn'?'#eff5fb':'#f3f7fb')
 st.setProperty('--c-ground',ground); st.setProperty('--c-nav',dark?(phase==='dusk'?'#332036':'#14243b'):'#fcfeff')
 st.setProperty('--c-surface',surface)
 st.setProperty('--c-nav-active','color-mix(in srgb,var(--c-accent) 13%,var(--c-nav))')
 st.setProperty('--c-nav-active-text','var(--c-accent)')
 st.setProperty('--scene-sun-x',sky[12]+'px');st.setProperty('--scene-sun-y',sky[11]+'px')
 st.setProperty('--scene-mobile-y',(Number(sky[11])*.58-73)+'px')
 document.documentElement.dataset.moon=String(m<322||m>1118)
 return ground
}
