const fs=require('node:fs'),path=require('node:path'),assert=require('node:assert/strict');
const runtime=path.join(process.env.USERPROFILE||'','.cache/codex-runtimes/codex-primary-runtime/dependencies/node/node_modules/playwright');
const {chromium}=require(fs.existsSync(runtime)?runtime:'playwright');
const root=path.join(__dirname,'..'),html=fs.readFileSync(path.join(root,'index.html'),'utf8');
const output=path.join(root,'docs','screenshots','membership'),origin='https://quillwrite.test';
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
   let plan='guest',used=0,fail=false;
   const user=()=>({id:plan==='pro'?'pro-id':'same-id',role:plan==='guest'?'guest':'user',username:plan==='guest'?'游客':'测试账号'});
   const data=()=>{const p=plans.find(p=>p.name===plan);return {plan,role:'user',expires:plan==='pro'?1900000000:0,plans,
    quotas:Object.fromEntries(['writing','research','pages'].map(k=>{const n=k==='writing'?used:0;return [k,{limit:p[k],used:n,reserved:0,remaining:Math.max(0,p[k]-n),reset_at:k==='writing'&&plan==='guest'?0:1900000000}]}))}};
   await context.route('**/*',async route=>{
    const req=route.request(),url=new URL(req.url()),p=url.pathname;
    if(url.origin!==origin)return route.abort();
    const json=(v,status=200)=>route.fulfill({status,json:v});
    if(p==='/')return route.fulfill({contentType:'text/html; charset=utf-8',body:html});
    if(p==='/assets/landscape.png')return route.fulfill({path:path.join(root,'assets','landscape.png'),contentType:'image/png'});
    if(p==='/api/auth/session')return json({user:user()});
    if(p==='/api/auth/register'){plan='free';used=1000;return json({user:user()})}
    if(p==='/api/auth/login'){plan='pro';used=60000;return json({user:user()})}
    if(p==='/api/membership')return fail?json({},503):json(data());
    if(p==='/api/preferences')return json({font_size:18,send_key:'ctrl_enter',context_enabled:true,recent_turns:6});
    if(p==='/api/web/settings')return json({enabled:false,available:false});
    if(p==='/api/conversations')return json([]);
    return json({},404);
   });
   await page.goto(origin+'/');
   const entry=page.locator('#membership-entry');
   async function sidebar(){
    await page.locator('#workspace').waitFor();
    if(await page.locator('#collapse-sidebar').getAttribute('aria-expanded')==='false')await page.locator('#collapse-sidebar').click();
    await entry.waitFor();
   }
   async function level(name){await sidebar();await page.locator('#membership-level').filter({hasText:name}).waitFor()}
   async function shot(name){await page.screenshot({path:path.join(output,width+'-'+name+'.png'),animations:'disabled'})}
   await level('游客');await page.waitForFunction(()=>document.querySelector('#membership-entry').dataset.known==='true');
   assert.equal((await entry.innerText()).trim(),'游客');
   assert.equal(await page.locator('#membership-fill').evaluate(el=>el.style.width),'100%');
   await shot('guest');
   await entry.focus();await page.keyboard.press('Enter');await page.locator('#membership-dialog').waitFor();
   assert.match(await page.locator('#membership-content').innerText(),/注册或登录/);
   await page.keyboard.press('Escape');assert.equal(await entry.evaluate(el=>document.activeElement===el),true);
   await entry.click();await page.getByRole('button',{name:'注册或登录'}).click();
   await page.locator('#auth-username').fill('writer');await page.locator('#auth-password').fill('password123');
   await page.locator('#auth-form button[value=register]').click();
   await level('免费版');await page.waitForFunction(()=>document.querySelector('#membership-fill').style.width==='90%');
   assert.equal((await entry.innerText()).trim(),'免费版');await shot('free');
   await entry.click();assert.equal(await page.locator('input[name=membership-period]:checked').count(),1);
   assert.match(await page.locator('#membership-content').innerText(),/年付 ¥238/);
   assert.match(await page.locator('#membership-content').innerText(),/月付 ¥29/);
   await page.locator('#membership-close').click();
   if(width===390)await page.locator('#collapse-sidebar').click();
   await page.locator('#topic').fill('保留草稿');
   await page.locator('#materials').setInputFiles({name:'资料.txt',mimeType:'text/plain',buffer:Buffer.from('附件')});
   await sidebar();await entry.click();await page.locator('#membership-close').click();
   assert.equal(await page.locator('#topic').inputValue(),'保留草稿');
   assert.equal(await page.locator('#materials').evaluate(el=>el.files.length),1);
   await page.waitForTimeout(200);
   await page.locator('#account-trigger').click();
   await page.waitForTimeout(200);
   await page.locator('#account-menu:popover-open').waitFor();
   await page.locator('#account-open').evaluate(el=>el.focus({preventScroll:true}));
   await page.keyboard.press('Enter');
   await page.locator('#auth-username').fill('pro');await page.locator('#auth-password').fill('password123');
   await page.locator('#auth-form button[value=login]').click();
   await level('翎书 Pro');await page.waitForFunction(()=>document.querySelector('#membership-fill').style.width==='80%');
   await shot('pro');await entry.click();assert.match(await page.locator('#membership-title').innerText(),/订阅管理/);
   await page.locator('#membership-close').click();
   used=300000;
   await page.evaluate(()=>window.dispatchEvent(new Event('pageshow')));
   await page.waitForFunction(()=>document.querySelector('#membership-fill').style.width==='0%');
   assert.match(await entry.getAttribute('aria-label'),/剩余写作额度 0 字/);await shot('empty');
   fail=true;await page.evaluate(()=>window.dispatchEvent(new Event('pageshow')));
   await page.waitForFunction(()=>document.querySelector('#membership-entry').dataset.known==='false');
   assert.match(await entry.getAttribute('aria-label'),/暂未获取/);
   assert.deepEqual(errors,[]);await context.close();console.log('membership '+width+' passed');
  }
 }finally{await browser.close()}
}
main().catch(e=>{console.error(e);process.exitCode=1});
