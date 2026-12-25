const fs=require('node:fs'),path=require('node:path'),assert=require('node:assert/strict');
const runtime=path.join(process.env.USERPROFILE||'','.cache/codex-runtimes/codex-primary-runtime/dependencies/node/node_modules/playwright');
const {chromium}=require(fs.existsSync(runtime)?runtime:'playwright');
const root=path.join(__dirname,'..'),html=fs.readFileSync(path.join(root,'index.html'),'utf8');
const output=path.join(root,'docs','screenshots','refined-sage'),origin='https://quillwrite.test';
const plans=[
 {name:'guest',writing:2000,research:1,pages:0,multi_files:0,chars_per_page:1000},
 {name:'free',writing:10000,research:5,pages:10,multi_files:2,chars_per_page:1000},
 {name:'pro',writing:300000,research:100,pages:300,multi_files:5,chars_per_page:1000,monthly_price:29,year_price:238,early_price:168}
];
async function main(){
 fs.mkdirSync(output,{recursive:true});
 const browser=await chromium.launch({channel:'msedge',headless:true});
 try{
  for(const [width,height] of [[1440,900],[390,844]]){
   const context=await browser.newContext({viewport:{width,height}}),page=await context.newPage(),errors=[];
   page.on('pageerror',e=>errors.push(e.message));
   let tier='free',used=4000;
   const membership=()=>{
    const p=plans.find(x=>x.name===tier);
    return {plan:tier,role:'user',expires:tier==='pro'?1900000000:0,plans,
     quotas:Object.fromEntries(['writing','research','pages'].map(k=>{
      const n=k==='writing'?used:k==='research'?2:4;
      return [k,{limit:p[k],used:n,reserved:0,remaining:Math.max(0,p[k]-n),reset_at:Math.floor(new Date('2027-01-01T00:00:00+08:00').getTime()/1000)}];
     }))};
   };
   await context.route('**/*',async route=>{
    const url=new URL(route.request().url()),p=url.pathname;
    if(url.origin!==origin)return route.abort();
    const json=v=>route.fulfill({json:v});
    if(p==='/')return route.fulfill({contentType:'text/html; charset=utf-8',body:html});
    if(p==='/assets/landscape.png')return route.fulfill({path:path.join(root,'assets','landscape.png'),contentType:'image/png'});
    if(p==='/api/auth/session')return json({user:{id:'preview-id',role:'user',username:'林间写作者'}});
    if(p==='/api/membership')return json(membership());
    if(p==='/api/preferences')return json({font_size:18,send_key:'ctrl_enter',context_enabled:true,recent_turns:6});
    if(p==='/api/web/settings')return json({enabled:false,available:false});
    if(p==='/api/conversations')return json([
     {id:'c1',title:'产品发布活动通知',updated_at:'2026-12-22T02:00:00Z'},
     {id:'c2',title:'年度工作总结提纲',updated_at:'2026-12-21T02:00:00Z'},
     {id:'c3',title:'整理项目会议记录',updated_at:'2026-12-18T02:00:00Z'}]);
    return route.fulfill({status:404,json:{}});
   });
   await page.goto(origin+'/');await page.locator('#workspace').waitFor();
   if(await page.locator('#collapse-sidebar').getAttribute('aria-expanded')==='false')await page.locator('#collapse-sidebar').click();
   await page.waitForFunction(()=>document.querySelector('#membership-fill').style.width==='60%');
   if(width===1440)await page.screenshot({path:path.join(output,'desktop-workspace.png'),animations:'disabled'});
   await page.locator('#membership-entry').click();
   await page.getByText('已用 40%',{exact:true}).first().waitFor();
   assert.match(await page.locator('.membership-overview').innerText(),/剩余 6,000 \/ 10,000 字/);
   assert.match(await page.locator('.membership-comparison').innerText(),/300,000 字\/月/);
   assert.match(await page.locator('.membership-comparison').innerText(),/100 次\/月/);
   assert.match(await page.locator('.membership-comparison').innerText(),/300 页\/月/);
   assert.equal(await page.locator('.membership-layout').evaluate(el=>getComputedStyle(el).gridTemplateColumns.split(' ').length),width===1440?2:1);
   await page.screenshot({path:path.join(output,width===1440?'desktop-subscription.png':'mobile-subscription.png'),animations:'disabled'});
   await page.locator('input[name=membership-period]').nth(1).check();
   assert.equal(await page.locator('input[name=membership-period]:nth-child(1):checked').count(),1);
   await page.locator('#membership-close').click();
   tier='pro';used=120000;await page.evaluate(()=>window.dispatchEvent(new Event('pageshow')));
   await page.waitForFunction(()=>document.querySelector('#membership-level').textContent==='翎书 Pro');
   if(width===1440){
    await page.locator('#membership-entry').click();await page.getByText('已用 40%',{exact:true}).waitFor();
    await page.screenshot({path:path.join(output,'desktop-pro.png'),animations:'disabled'});
   }
   assert.deepEqual(errors,[]);await context.close();console.log('refined sage '+width+' passed');
  }
 }finally{await browser.close()}
}
main().catch(e=>{console.error(e);process.exitCode=1});
