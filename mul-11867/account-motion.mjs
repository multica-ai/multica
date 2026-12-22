import assert from "node:assert/strict"
export default async function({open,out,api,record,sample,checks,check}){
 const clip={x:0,y:344,width:496,height:556}
 const small={x:0,y:474,width:336,height:426}
 async function start(theme,reducedMotion=false){
   await api('PATCH','/api/me',{language:'en'})
   const page=await open('/issues',{theme,reducedMotion})
   page.setDefaultTimeout(25000)
   await page.getByRole('button',{name:'Account',exact:true}).click()
   await page.waitForTimeout(450)
   await page.evaluate(()=>{
    const ptr=document.createElement('div')
    ptr.style.cssText='pointer-events:none;z-index:2147483647;position:fixed;top:0;left:0;filter:drop-shadow(0 1px 1px #0004)'
    ptr.innerHTML='<svg width="16" height="20" viewBox="0 0 16 20"><path d="M1 1L1 16 5 12 8 19 11 17.5 8 11 14 11Z" stroke="white" stroke-linejoin="round" stroke-width="1.2" fill="#212327"/></svg>'
    document.body.append(ptr);document.addEventListener('mousemove',e=>ptr.style.transform='translate('+e.clientX+'px,'+e.clientY+'px)')
   })
   await page.mouse.move(366,696)
   return page
 }
 async function pick(page,name,lang){
   const trig=page.locator('[data-slot=dropdown-menu-sub-trigger]').last()
   const t=await trig.boundingBox()
   await page.mouse.move(t.x+t.width*.72,t.y+16,{steps:12})
   const item=page.getByRole('menuitemradio',{name,exact:true})
   await item.waitFor()
   await page.waitForTimeout(240)
   const o=await item.boundingBox()
   await page.mouse.move(o.x+22,t.y+10,{steps:10})
   await page.mouse.move(o.x+67,o.y+16,{steps:14})
   await page.waitForTimeout(165)
   await page.mouse.click(o.x+67,o.y+16)
   await page.mouse.move(372,730,{steps:12})
   await page.waitForFunction(l=>document.documentElement.lang===l,lang)
 }
 const target={menu:'[data-slot=dropdown-menu-content]',far:'.trip-far',train:'.trip-train'}
 const p=await start('light')
 const frames=await sample(p,'Japanese',target,()=>pick(p,'日本語','ja-JP'),{quietMs:850})
 const track=checks.track(frames,'train','x')
 check('Train moves',checks.animated(track))
 check('No reversal',checks.monotonic(track))
 check('Menu stays put',checks.monotonic(checks.track(frames,'menu','y')))
 check('One pass',{ok:frames.at(-1).rects.far===null&&frames.some(f=>f.rects.far),detail:'Mountain removed, menu stays open'})
 await pick(p,'English','en')
 await p.waitForTimeout(2450)
 await p.screenshot({path:out+'/rest.png',clip:small})
 await record(p,'account-language',clip,async()=>{
   await pick(p,'日本語','ja-JP')
   await p.waitForTimeout(2350)
   await pick(p,'English','en')
   await p.waitForTimeout(2160)
 },{fps:35,tailMs:300})
 await pick(p,'日本語','ja-JP')
 await p.waitForTimeout(910)
 await p.screenshot({path:out+'/japan.png',clip:small})
 await p.waitForTimeout(1600)
 const dark=await start('dark')
 await record(dark,'account-dark',clip,async()=>{
   await pick(dark,'简体中文','zh-CN')
   await dark.waitForTimeout(2220)
 },{fps:35,tailMs:350})
 await pick(dark,'English','en')
 await dark.waitForTimeout(2500)
 await pick(dark,'简体中文','zh-CN')
 await dark.waitForTimeout(1090)
 await dark.screenshot({path:out+'/shanghai.png',clip:small})
 await dark.waitForTimeout(1450)
 const reduced=await start('light',true)
 const instant=await sample(reduced,'Reduced motion',target,()=>pick(reduced,'日本語','ja-JP'))
 check('No illustration with reduced motion',{ok:instant.every(f=>!f.rects.far&&!f.rects.train),detail:'No landscape frames'})
 check('No menu motion',checks.instant(checks.track(instant,'menu','y')))
 assert.equal((await api('GET','/api/me')).language,'ja')
}
