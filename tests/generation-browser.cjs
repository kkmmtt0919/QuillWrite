// Browser regression using simulated API responses and event streams.
const fs=require('node:fs'),path=require('node:path'),assert=require('node:assert/strict');
const runtime=path.join(process.env.USERPROFILE||'','.cache/codex-runtimes/codex-primary-runtime/dependencies/node/node_modules/playwright');
const {chromium}=require(fs.existsSync(runtime)?runtime:'playwright');
const html=fs.readFileSync(path.join(__dirname,'..','index.html'),'utf8')
  .replace('</script>','window.testLoadConversation=()=>loadConversation();\n</script>'),origin='http://quillwrite.test';

async function main(){
  const browser=await chromium.launch({channel:'msedge',headless:true});
  try{
    const ctx=await browser.newContext(),page=await ctx.newPage(),errors=[];
    page.on('pageerror',e=>errors.push(e.message));
    await page.addInitScript(()=>{window.streams=[];window.EventSource=class extends EventTarget{
      constructor(url){super();this.url=url;window.streams.push(this);queueMicrotask(()=>this.onopen?.());}
      close(){this.closed=true;}
      send(type,data){this.dispatchEvent(new MessageEvent(type,{data:JSON.stringify(data)}));}
    };});
    const conversation={id:'c1',title:'测试',messages:[],memory:{enabled:true,recent_turns:6}};
    let empty=null,emptyReads=0;
    const runs={},posts=[];let reads=0,active=null,delayRead=null,streamAvailable=true;
    const snapshot=()=>JSON.parse(JSON.stringify({conversation,runs,stream_replies:active&&streamAvailable?{[active.run_id]:active.reply_message_id}:{}}));
    await ctx.route('**/*',async route=>{
      const req=route.request(),url=new URL(req.url()),p=url.pathname;
      if(url.origin!==origin)return route.abort();
      if(p==='/')return route.fulfill({contentType:'text/html; charset=utf-8',body:html});
      if(p==='/api/auth/session')return route.fulfill({json:{user:{id:'1',username:'test',role:'user'}}});
      if(p==='/api/preferences')return route.fulfill({json:{font_size:18,send_key:'ctrl_enter',context_enabled:true,recent_turns:6}});
      if(p==='/api/web/settings')return route.fulfill({json:{enabled:false,available:false}});
      if(p==='/api/conversations'&&req.method()==='POST'){
        empty={id:'c2',title:'新对话',messages:[]};
        return route.fulfill({status:201,json:empty});
      }
      if(p==='/api/conversations')return route.fulfill({json:empty?[empty,conversation]:[conversation]});
      if(p==='/api/conversations/c2'&&req.method()==='DELETE'){
        empty=null;return route.fulfill({status:204});
      }
      if(p==='/api/conversations/c2'){
        emptyReads++;
        return route.fulfill({json:{conversation:{...empty,messages:null},runs:{}}});
      }
      if(p==='/api/conversations/c1'){
        reads++;const data=snapshot(),gate=delayRead;delayRead=null;
        if(!data.conversation.messages.length)data.conversation.messages=null;
        if(gate){gate.started();await gate.wait;}
        return route.fulfill({json:data});
      }
      if(p==='/api/runs'&&req.method()==='POST'){
        const input=req.postDataJSON();posts.push(input);
        const id=String(posts.length),reply='a'+id,user='u'+id;
        active={run_id:id,reply_message_id:reply,message_id:user};
        conversation.messages.push({id:user,role:'user',content:input.topic,client_id:input.client_message_id,run_id:id},{id:reply,role:'assistant',kind:'pending',run_id:id});
        runs[id]={id,intent:'chat',status:'running',reply_message_id:reply};
        return route.fulfill({status:202,json:active});
      }
      if(/^\/api\/runs\/\d+\/cancel$/.test(p)){
        const input=req.postDataJSON();assert.equal(input.reply_message_id,active.reply_message_id);
        const m=conversation.messages.find(m=>m.id===active.reply_message_id);
        Object.assign(m,{kind:'cancelled',content:'第一段'});
        Object.assign(runs[active.run_id],{status:'cancelled',retry_input:{conversation_id:'c1',topic:'第一个问题'}});
        active=null;return route.fulfill({json:{status:'cancelled'}});
      }
      return route.fulfill({status:404,body:''});
    });
    // Older detail endpoints returned messages:null after creating an empty conversation.
    await page.goto(origin);
    await page.locator('#new-conversation').click();
    const emptyRow=page.locator('[data-conversation-id="c2"]');
    await emptyRow.waitFor({timeout:5000});
    await page.waitForTimeout(1250);
    assert.equal(emptyReads,1,'空对话不应触发一秒重连');
    assert.equal(await page.locator('#submit').isEnabled(),true);
    await emptyRow.hover();
    await emptyRow.locator('.conversation-more').click();
    assert.equal(await page.locator('#conversation-delete').isEnabled(),true);
    await page.locator('#conversation-delete').click();
    await page.locator('#conversation-confirm').click();
    await emptyRow.waitFor({state:'detached',timeout:5000});
    assert.equal(empty,null);
    await page.locator('[data-conversation-id="c1"] .session').click();
    await page.waitForFunction(()=>document.querySelector('#run-state').textContent==='可以继续发送消息。'&&location.search==='?conversation=c1');
    console.log('PASS 空消息列表兼容旧服务、新建后无重连、可删除及重新进入空对话');
    await page.locator('#topic').fill('第一个问题');await page.locator('#topic').press('Control+Enter');
    await page.waitForFunction(()=>window.streams.length===1);
    await page.evaluate(()=>{window.streams[0].send('stage','searching');window.streams[0].send('progress',{stage:'reading',candidates:12,read:3,seq:1});});
    await page.locator('[data-message-content]').filter({hasText:'已阅读 3 篇资料，正在整理…'}).waitFor();
    await page.evaluate(()=>{window.streams[0].send('stage','generating');window.streams[0].send('delta','第一段');});
    await page.getByText('第一段',{exact:true}).waitFor();
    const healthyReads=reads;
    await page.waitForTimeout(10500);
    assert.equal(reads,healthyReads,'健康流不应每秒读取对话');
    await page.locator('#topic').fill('下一条尚未发送');
    await page.locator('#topic').press('Control+Enter');assert.equal(posts.length,1);
    await page.locator('#stop-generation').click();
    await page.getByText('已停止，写好的部分还在。').waitFor();
    assert.equal(await page.locator('#topic').inputValue(),'下一条尚未发送');
    await page.locator('#topic').press('Control+Enter');
    await page.waitForFunction(()=>window.streams.length===2);
    await page.evaluate(()=>{const s=window.streams[1];s.send('delta','已收到');s.onerror();});
    await page.waitForFunction(()=>window.streams.length===3,{},{timeout:8000});
    await page.evaluate(()=>{const s=window.streams[2];s.send('delta','已收到');s.send('delta','并完成');});
    await page.getByText('已收到并完成',{exact:true}).waitFor();
    const current=active, m=conversation.messages.find(m=>m.id===current.reply_message_id);
    Object.assign(m,{kind:'reply',content:'已收到并完成'});runs[current.run_id].status='completed';active=null;
    // An older pending GET must not overwrite the later completed snapshot.
    let start,release;const started=new Promise(r=>start=r),wait=new Promise(r=>release=r);
    delayRead={started:start,wait};
    await page.evaluate(()=>{void window.testLoadConversation();});await started;
    await page.evaluate(()=>window.streams[2].send('end','done'));
    await page.waitForFunction(()=>document.querySelector('[data-message-id="a2"] .draft-body')?.textContent==='已收到并完成');
    release();await page.waitForTimeout(300);
    assert.equal(await page.locator('[data-message-id="a2"] .draft-body').textContent(),'已收到并完成');
    await page.locator('[data-message-id="a1"]').getByRole('button',{name:'重新生成'}).click();
    await page.waitForFunction(()=>window.streams.length===4);
    assert.equal(posts.length,3);
    assert.notEqual(posts[0].client_message_id,posts[2].client_message_id);
    assert.equal(posts[2].topic,'第一个问题');
    await page.reload();
    await page.waitForFunction(()=>window.streams.length===1);
    assert.ok((await page.evaluate(()=>window.streams[0].url)).includes('reply_message_id=a3'));
    streamAvailable=false;
    await page.reload();
    await page.locator('[data-message-id="a3"]').waitFor();
    const fallbackReads=reads;
    await page.waitForTimeout(1300);
    assert.ok(reads>fallbackReads,'没有流时应使用后备读取');
    assert.equal(await page.evaluate(()=>window.streams.length),0);
    const final=conversation.messages.find(m=>m.id===active.reply_message_id);
    Object.assign(final,{kind:'reply',content:'后备读取完成'});
    runs[active.run_id].status='completed';active=null;
    await page.locator('[data-message-id="a3"] .draft-body').filter({hasText:'后备读取完成'}).waitFor();
    assert.deepEqual(errors,[]);
    console.log('PASS 健康流 10 秒无轮询、真实进度、停止保留新输入、断线重连、乱序 GET、重新生成新标识、刷新订阅及无流兜底');
  }finally{await browser.close();}
}
main().catch(e=>{console.error(e);process.exitCode=1;});
