const fs=require('node:fs'),path=require('node:path'),assert=require('node:assert/strict');
const runtime=path.join(process.env.USERPROFILE||'','.cache/codex-runtimes/codex-primary-runtime/dependencies/node/node_modules/playwright');
const {chromium}=require(fs.existsSync(runtime)?runtime:'playwright');
const html=fs.readFileSync(path.join(__dirname,'..','internal','httpapi','admin.html'),'utf8');
async function main(){
 const browser=await chromium.launch({channel:'msedge',headless:true});
 try{
  const page=await browser.newPage({viewport:{width:1440,height:900}}),errors=[],changes=[];
  page.on('pageerror',e=>errors.push(e.message));
  const plan={name:'pro',writing:300000,research:100,pages:300,multi_files:5,chars_per_page:1000,monthly_price:29,year_price:238,early_price:168,early_enabled:false};
  const overview={stats:{registered:2,active_30d:2,manual_pro:0,costs:[{category:'search',quantity:1,unknown:1}]},
   users:[{id:'writer-id',username:'测试账号'}],lists:{accounts:[{owner:'writer-id',role:'user',frozen:false}],plans:[{name:'pro',payload:plan}],feedback:[],audit:[]}};
  await page.route('**/*',async route=>{
   const req=route.request(),url=new URL(req.url()),p=url.pathname;
   if(url.origin!=='https://quillwrite.test')return route.abort();
   if(p==='/admin')return route.fulfill({contentType:'text/html; charset=utf-8',body:html});
   if(p==='/api/admin/overview')return route.fulfill({json:overview});
   if(p==='/api/admin/accounts/writer-id')return route.fulfill({json:{user:overview.users[0],usage:{logs:[]}}});
   if(p==='/api/admin/change'){
    const change=req.postDataJSON();changes.push(change);
    if(change.action==='plan')Object.assign(plan,change.plan);
    return route.fulfill({json:{ok:true}});
   }
   return route.fulfill({status:404,json:{error:'账号不存在。'}});
  });
  await page.goto('https://quillwrite.test/admin');
  await page.getByText('手动开通的有效 Pro：0').waitFor();
  assert.match(await page.locator('#stats').innerText(),/成本 未获取/);
  await page.getByRole('button',{name:'查看'}).click();
  await page.waitForFunction(()=>document.querySelector('#usage').textContent.includes('writer-id'));
  assert.match(await page.locator('#usage').innerText(),/writer-id/);
  await page.locator('#action').selectOption('grant');await page.locator('#amount').fill('2');
  await Promise.all([page.waitForResponse(r=>r.url().endsWith('/api/admin/change')),page.getByRole('button',{name:'保存变更'}).click()]);
  await page.getByText('变更已保存').waitFor();
  assert.equal(changes[0].target,'writer-id');assert.equal(changes[0].months,2);
  await page.locator('#action').selectOption('test');await page.locator('#test').selectOption('pro');await page.locator('#exempt').check();
  await Promise.all([page.waitForResponse(r=>r.url().endsWith('/api/admin/change')),page.getByRole('button',{name:'保存变更'}).click()]);
  await page.waitForFunction(()=>document.querySelector('#status').textContent==='变更已保存');
  assert.equal(changes[1].test_plan,'pro');assert.equal(changes[1].test_exempt,true);
  await page.getByLabel('月付价格（元）').fill('30');await page.getByRole('button',{name:'保存套餐'}).click();
  await page.getByText('套餐已保存').waitFor();assert.equal(changes[2].plan.monthly_price,30);
  await page.locator('#lookup-id').fill('missing');await page.locator('#lookup button').click();
  await page.getByText('账号不存在。').waitFor();assert.deepEqual(errors,[]);
  console.log('membership admin passed');
 }finally{await browser.close()}
}
main().catch(e=>{console.error(e);process.exitCode=1});
