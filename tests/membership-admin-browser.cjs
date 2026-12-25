const fs=require('node:fs'),path=require('node:path'),assert=require('node:assert/strict');
const runtime=path.join(process.env.USERPROFILE||'','.cache/codex-runtimes/codex-primary-runtime/dependencies/node/node_modules/playwright');
const {chromium}=require(fs.existsSync(runtime)?runtime:'playwright');
const root=path.join(__dirname,'..'),assets=path.join(root,'internal','httpapi');
const output=path.join(root,'docs','screenshots','admin-navigation'),origin='https://quillwrite.test';
const now=Date.parse('2026-12-22T10:30:00+08:00')/1000,midnight=Date.parse('2026-12-22T00:00:00+08:00')/1000;
const plans=[
 {name:'guest',writing:2000,research:1,pages:0,multi_files:0,chars_per_page:1000},
 {name:'free',writing:10000,research:5,pages:10,multi_files:2,chars_per_page:1000},
 {name:'pro',writing:300000,research:100,pages:300,multi_files:5,chars_per_page:1000,monthly_price:29,year_price:238,early_price:168,early_enabled:true},
 {name:'admin',writing:1000000,research:1000,pages:1000,multi_files:5,chars_per_page:1000}
];
function fixtures() {
 const users=Array.from({length:1205},(_,i)=>({
  owner:'writer-'+String(i).padStart(4,'0'),username:['林间写作者','青禾','云笺','山岚'][i%4]+String(i).padStart(4,'0'),
  auth_role:'user',role:'user',plan:i%9===0?'pro':'free',test_plan:'',test_exempt:false,
  frozen:i%37===0,last_active:now-i*60,registered_at:now-i*86400,expires:i%9===0?now+8640000:0,
  subscription_status:i%9===0?'active':'none'
 }));
 const feedback=Array.from({length:250},(_,i)=>({id:'feedback-'+i,owner:users[i].owner,username:users[i].username,
  kind:i%2?'suggestion':'issue',description:i===0?'希望在长文编辑时保留更多上下文。':'反馈记录 '+i,
  status:'pending',created_at:new Date((now-i*3600)*1000).toISOString()}));
 const audit=Array.from({length:250},(_,i)=>({id:'audit-'+i,actor:'管理员',target:users[i].owner,action:i%2?'grant':'adjust',
  at:now-i*3600,before_value:'{"expires":0}',after_value:'{"expires":1798000000}'}));
 const usage=Array.from({length:150},(_,i)=>({id:'usage-'+i,owner:users[i].owner,username:users[i].username,
  resource:['writing','research','pages'][i%3],amount:100,delivered:100,at:now-i*3600,kind:'quota'}));
 return {users,feedback,audit,usage,plans:structuredClone(plans),changes:[],requests:[],queries:[],fail:'',delay:''};
}
function paginate(rows,p) {
 const size=Number(p.get('size'))||20,page=Number(p.get('page'))||1;
 return {items:rows.slice((page-1)*size,page*size),total:rows.length,page,size};
}
function summary(days) {
 const start=midnight-(days-1)*86400;
 return {from:start,to:midnight+86400,days,registered:1205,new_registered:73,unknown_registered:2,
  active:386,active_pro:134,new_feedback:12,activity_start:midnight-60*86400,
  costs:[{category:'model_tokens',quantity:2854200,cost_microyuan:18460000,unknown:0},
    {category:'search',quantity:186,cost_microyuan:null,unknown:186}],
  trend:Array.from({length:days},(_,i)=>({day:start+i*86400,registered:[8,12,9,15,11,10,8][i%7],
    active:[38,51,44,65,58,62,68][i%7],usage:{writing:40000+i*5000,research:12,pages:5},costs:[]})),
  recent_feedback:[{id:'feedback-0',kind:'issue',username:'林间写作者0000',description:'希望在长文编辑时保留更多上下文。'},
    {id:'feedback-1',kind:'suggestion',username:'青禾0001',description:'建议增加文档导出格式。'}],
  recent_audit:[{at:now-900,actor:'管理员',target:'writer-0009',action:'grant'},
    {at:now-1800,actor:'管理员',target:'writer-0012',action:'adjust'}]};
}
async function mount(context,f) {
 await context.route('**/*',async route=>{
  const req=route.request(),url=new URL(req.url()),p=url.pathname,q=url.searchParams;
  if(url.origin!==origin)return route.abort();
  if(p==='/admin')return route.fulfill({path:path.join(assets,'admin.html'),contentType:'text/html; charset=utf-8'});
  if(p.startsWith('/api/admin/assets/')) {
   const name=p.split('/').pop();
   return route.fulfill({path:path.join(assets,name),contentType:name.endsWith('.css')?'text/css':'text/javascript'});
  }
  const name=p.replace('/api/admin/','');f.requests.push(name);f.queries.push({name,query:q.toString()});
  if(f.fail===name){f.fail='';return route.fulfill({status:503,json:{error:'暂时无法加载。'}});}
  if(f.delay===name){f.delay='';await new Promise(r=>setTimeout(r,500));}
  const json=v=>route.fulfill({json:v});
  if(name==='identity')return json({id:'operator',username:'运营管理员'});
  if(name==='summary')return json(summary(Number(q.get('days'))||7));
  if(name==='plans')return json(f.plans);
  if(name==='costs')return json([{category:'search',quantity:2,cost_microyuan:null,unknown:2}]);
  if(name==='change') {
   const c=req.postDataJSON();f.changes.push(c);
   const u=f.users.find(x=>x.owner===c.target);
   if(c.action==='plan')Object.assign(f.plans.find(x=>x.name===c.plan.name),c.plan);
   if(u&&c.action==='grant'){u.plan='pro';u.expires=now+c.months*30*86400;u.subscription_status='active';}
   if(u&&c.action==='revoke'){u.plan='free';u.subscription_status='revoked';}
   if(u&&c.action==='freeze')u.frozen=c.frozen;
   if(u&&c.action==='test'){u.test_plan=c.test_plan;u.test_exempt=c.test_exempt;}
   return json({ok:true});
  }
  if(/^feedback\/.+\/status$/.test(name)) {
   const id=name.split('/')[1];f.feedback.find(x=>x.id===id).status=req.postDataJSON().status;return json({ok:true});
  }
  if(name.startsWith('accounts/')) {
   const u=f.users.find(x=>x.owner===decodeURIComponent(name.slice(9)));
   if(!u)return route.fulfill({status:404,json:{error:'账号不存在。'}});
   return json({user:{owner:u.owner,username:u.username},access:{...u},membership:{
    plan:u.plan,expires:u.expires,frozen:u.frozen,quotas:{
     writing:{limit:u.plan==='pro'?300000:10000,remaining:6000,used:4000},
     research:{limit:5,remaining:3,used:2},pages:{limit:10,remaining:8,used:2}}},costs:[]});
  }
  let rows;
  if(name==='accounts'||name==='memberships') {
   rows=f.users.filter(u=>(name!=='memberships'||u.plan==='pro')&&
    (!q.get('member_status')||u.subscription_status===q.get('member_status'))&&
    (!q.get('q')||(u.owner+' '+u.username).toLowerCase().includes(q.get('q').toLowerCase()))&&
    (!q.get('plan')||q.get('plan')==='registered'||u.plan===q.get('plan'))&&
    (!q.get('status')||(q.get('status')==='frozen')===!!u.frozen));
  } else if(name==='feedback') {
   rows=f.feedback.filter(x=>(!q.get('q')||(x.id+' '+x.description+' '+x.owner+' '+x.username).includes(q.get('q')))&&
    (!q.get('kind')||x.kind===q.get('kind'))&&(!q.get('status')||x.status===q.get('status')));
  } else if(name==='audit')rows=f.audit;
  else if(name==='usage')rows=f.usage.filter(x=>(!q.get('owner')||x.owner===q.get('owner'))&&
   (!q.get('resource')||x.resource===q.get('resource'))&&(!q.get('q')||(x.owner+' '+x.username).includes(q.get('q'))));
  else return route.fulfill({status:404,json:{error:'未找到接口。'}});
  return json(paginate(rows,q));
 });
}
async function main() {
 fs.mkdirSync(output,{recursive:true});
 const browser=await chromium.launch({channel:'msedge',headless:true});
 try {
  const desktop=await browser.newContext({viewport:{width:1440,height:900}}),f=fixtures();await mount(desktop,f);
  const page=await desktop.newPage(),errors=[];page.on('pageerror',e=>errors.push(e.message));
  await page.goto(origin+'/admin');
  await page.getByRole('heading',{name:'数据概览'}).waitFor();
  await page.getByText('运营管理员',{exact:false}).waitFor();
  assert.deepEqual(f.requests.filter(x=>x!=='identity'),['summary']);
  await page.screenshot({path:path.join(output,'desktop-overview.png')});
  await page.locator('.stat-card').nth(1).click();
  await page.getByRole('button',{name:'清除活跃筛选'}).waitFor();
  assert.ok(f.queries.some(r=>r.name==='accounts'&&new URLSearchParams(r.query).get('active')==='1'));
  await page.goBack();await page.getByRole('heading',{name:'数据概览',level:1}).waitFor();
  await page.locator('.stat-card').nth(0).click();await page.getByRole('heading',{name:'用户管理',level:1}).waitFor();
  assert.ok(f.queries.some(r=>r.name==='accounts'&&new URLSearchParams(r.query).get('plan')==='registered'));
  await page.goBack();await page.getByRole('heading',{name:'数据概览',level:1}).waitFor();
  await page.getByRole('button',{name:'近 30 天'}).click();
  await page.waitForFunction(()=>document.querySelector('[aria-pressed=true]')?.textContent==='近 30 天');
  await page.getByLabel('趋势指标').selectOption('writing');
  await page.getByRole('button',{name:'折叠菜单'}).count(); // Navigation toggle is available on desktop.
  await page.locator('#nav-toggle').click();assert.equal(await page.locator('#admin-nav').isVisible(),false);
  await page.locator('#nav-toggle').click();
  for(const [title,id] of [['会员管理','members'],['用量统计','usage'],['套餐配置','plans'],['用户反馈','feedback'],['操作日志','audit'],['用户管理','users']]) {
   await page.getByRole('link',{name:title,exact:true}).click();
   await page.getByRole('heading',{name:title,exact:true,level:1}).waitFor();
   assert.equal(new URL(page.url()).hash,'#'+id);
  }
  await page.getByRole('button',{name:'下一页'}).click();
  await page.getByText(/第 2 \/ 61 页/).waitFor();
  await page.getByRole('button',{name:'下一页'}).click();
  await page.getByText(/第 3 \/ 61 页/).waitFor();
  const manage=page.getByRole('button',{name:'管理',exact:true}).first();
  await manage.scrollIntoViewIfNeeded();
  const scroll=await page.locator('main').evaluate(e=>e.scrollTop);
  await manage.click();await page.getByRole('heading',{name:'本周期额度'}).waitFor();
  const target=f.users[40].owner;
  await page.screenshot({path:path.join(output,'desktop-user-drawer.png')});
  await page.getByLabel('延长月数').fill('2');await page.getByRole('button',{name:'继续确认'}).click();
  await page.getByRole('button',{name:'确认保存'}).click();
  await page.getByText('账号变更已保存').waitFor();
  await page.getByText('身份：翎书 Pro',{exact:true}).waitFor();
  assert.equal(f.changes[0].target,target);assert.equal(f.changes[0].months,2);
  await page.getByLabel('操作',{exact:true}).selectOption('test');
  await page.getByLabel('测试档').selectOption('pro');await page.getByLabel('测试免扣').check();
  await page.getByRole('button',{name:'继续确认'}).click();await page.getByRole('button',{name:'确认保存'}).click();
  await page.locator('#detail').getByText('测试：翎书 Pro · 免扣',{exact:true}).waitFor();
  await page.getByLabel('操作',{exact:true}).selectOption('adjust');
  await page.getByLabel('资源',{exact:true}).selectOption('pages');await page.getByLabel('补充数量').fill('12');
  await page.getByRole('button',{name:'继续确认'}).click();
  await page.getByRole('button',{name:'取消'}).click();assert.equal(f.changes.length,2);
  await page.getByRole('button',{name:'继续确认'}).click();await page.getByRole('button',{name:'确认保存'}).click();
  await page.waitForFunction(()=>document.querySelector('#detail-body select')?.value==='grant');
  assert.equal(f.changes[2].resource,'pages');assert.equal(f.changes[2].amount,12);
  await page.getByLabel('操作',{exact:true}).selectOption('freeze');
  await page.getByRole('button',{name:'继续确认'}).click();await page.getByRole('button',{name:'确认保存'}).click();
  await page.locator('#detail').getByText('状态：冻结',{exact:true}).waitFor();
  assert.equal(f.changes[3].frozen,true);
  await page.getByRole('button',{name:'关闭详情'}).click();
  await page.getByText(/第 3 \/ 61 页/).waitFor();
  assert.ok(Math.abs((await page.locator('main').evaluate(e=>e.scrollTop))-scroll)<50);
  assert.equal(f.changes[1].test_plan,'pro');
  await page.getByRole('button',{name:'管理',exact:true}).first().click();
  await page.getByRole('button',{name:'查看用量明细'}).click();
  await page.getByRole('heading',{name:'用量统计',level:1}).waitFor();
  assert.ok(f.queries.some(r=>r.name==='usage'&&new URLSearchParams(r.query).get('owner')===target));
  await page.goBack();await page.getByRole('heading',{name:'用户管理',level:1}).waitFor();
  await page.getByText(/第 3 \/ 61 页/).waitFor();
  await page.getByRole('link',{name:'用户反馈',exact:true}).click();
  await page.getByRole('heading',{name:'用户反馈',level:1}).waitFor();
  await page.getByRole('button',{name:'详情'}).first().click();
  await page.getByRole('button',{name:'标记已处理'}).click();await page.getByRole('button',{name:'确认保存'}).click();
  await page.getByText('反馈状态已保存').waitFor();
  assert.equal(f.feedback[0].status,'resolved');
  await page.goBack();await page.getByRole('heading',{name:'用户管理',level:1}).waitFor();
  await page.getByText(/第 3 \/ 61 页/).waitFor();
  await page.reload();await page.getByRole('heading',{name:'用户管理',level:1}).waitFor();
  await page.getByLabel('搜索').fill('writer-1204');await page.getByRole('button',{name:'查询'}).click();
  await page.getByText('writer-1204',{exact:true}).waitFor();
  await page.getByRole('link',{name:'套餐配置',exact:true}).click();
  await page.getByRole('heading',{name:'翎书 Pro',exact:true}).waitFor();
  const pro=page.locator('.plan-grid section').filter({has:page.getByRole('heading',{name:'翎书 Pro',exact:true})});
  const free=page.locator('.plan-grid section').filter({has:page.getByRole('heading',{name:'免费版',exact:true})});
  await free.getByLabel('写作字数').fill('12000');
  await pro.getByLabel('月付价格（元）').fill('30');await pro.getByRole('button',{name:'保存套餐'}).click();
  await page.getByRole('button',{name:'确认保存'}).click();await page.getByText('套餐已保存').waitFor();
  assert.equal(f.plans[2].monthly_price,30);
  assert.equal(await free.getByLabel('写作字数').inputValue(),'12000');
  f.fail='audit';await page.getByRole('link',{name:'操作日志',exact:true}).click();
  await page.getByRole('button',{name:'重试'}).click();await page.getByRole('heading',{name:'操作日志',level:1}).waitFor();
  f.delay='usage';await page.getByRole('link',{name:'用量统计',exact:true}).click();
  await page.getByRole('link',{name:'会员管理',exact:true}).click();
  await page.getByRole('heading',{name:'会员管理',level:1}).waitFor();
  await page.waitForTimeout(650);assert.equal(await page.locator('h1').innerText(),'会员管理');
  assert.deepEqual(errors,[]);await desktop.close();
  const mobile=await browser.newContext({viewport:{width:390,height:844}}),mf=fixtures();await mount(mobile,mf);
  const mp=await mobile.newPage();await mp.goto(origin+'/admin#overview');
  await mp.getByRole('heading',{name:'数据概览',level:1}).waitFor();
  await mp.screenshot({path:path.join(output,'mobile-overview.png')});
  await mp.locator('#nav-toggle').click();
  await mp.getByRole('link',{name:'用户管理',exact:true}).waitFor();
  await mp.screenshot({path:path.join(output,'mobile-navigation.png')});
  await mp.keyboard.press('Shift+Tab');await mp.keyboard.press('Shift+Tab');
  assert.equal(await mp.evaluate(()=>document.activeElement.dataset.module),'audit');
  await mp.keyboard.press('Escape');assert.equal(await mp.locator('#admin-nav').isVisible(),false);
  assert.equal(await mp.locator('#nav-toggle').evaluate(e=>e===document.activeElement),true);
  await mp.locator('#nav-toggle').click();await mp.getByRole('link',{name:'数据概览',exact:true}).click();
  assert.equal(await mp.locator('main').evaluate(e=>e===document.activeElement),true);
  await mp.locator('#nav-toggle').click();await mp.getByRole('link',{name:'用户管理',exact:true}).click();
  await mp.getByRole('button',{name:'管理',exact:true}).first().click();
  await mp.getByRole('heading',{name:'本周期额度'}).waitFor();
  await mp.screenshot({path:path.join(output,'mobile-user-drawer.png')});
  await mp.keyboard.press('Escape');assert.equal(await mp.locator('#detail').isVisible(),false);
  assert.equal(await mp.evaluate(()=>document.documentElement.scrollWidth<=innerWidth),true);
  await mobile.close();console.log('admin navigation browser passed');
 } finally {await browser.close();}
}
main().catch(e=>{console.error(e);process.exitCode=1;});
