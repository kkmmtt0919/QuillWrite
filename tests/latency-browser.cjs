// Local browser test. All API responses and event streams are simulated.
const fs=require('node:fs'), path=require('node:path'), assert=require('node:assert/strict');
const runtime=path.join(process.env.USERPROFILE||'','.cache/codex-runtimes/codex-primary-runtime/dependencies/node/node_modules/playwright');
const {chromium}=require(fs.existsSync(runtime)?runtime:'playwright');
const html=fs.readFileSync(path.join(__dirname,'..','index.html'),'utf8');
const origin='http://quillwrite.test';

async function main(){
  const browser=await chromium.launch({channel:'msedge',headless:true});
  try{
    const ctx=await browser.newContext(), page=await ctx.newPage(), errors=[];
    page.on('pageerror',e=>errors.push(e.message));
    await page.addInitScript(()=>{
      window.testStreams=[];
      window.EventSource=class extends EventTarget{
        constructor(url){super();this.url=url;window.testStreams.push(this);queueMicrotask(()=>this.onopen?.());}
        close(){}
        send(type,data){this.dispatchEvent(new MessageEvent(type,{data:JSON.stringify(data)}));}
      };
    });
    let submitted=false, reject=false, unblock;
    const gate=new Promise(resolve=>{unblock=resolve;});
    const conversation={id:'1',title:'测试',messages:[],memory:{enabled:true,recent_turns:6}};
    const runs={};
    await ctx.route('**/*',async route=>{
      const req=route.request(), url=new URL(req.url()), p=url.pathname;
      if(url.origin!==origin)return route.abort();
      if(p==='/')return route.fulfill({contentType:'text/html; charset=utf-8',body:html});
      if(p==='/api/auth/session')return route.fulfill({json:{user:{id:'1',username:'test',role:'user'}}});
      if(p==='/api/preferences')return route.fulfill({json:{font_size:18,send_key:'ctrl_enter',context_enabled:true,recent_turns:6}});
      if(p==='/api/web/settings')return route.fulfill({json:{enabled:false,available:false}});
      if(p==='/api/conversations')return route.fulfill({json:req.method()==='POST'?conversation:[conversation]});
      if(p==='/api/conversations/1'){
        if(submitted)await gate;
        return route.fulfill({json:{conversation,runs}});
      }
      if(p==='/api/runs'){
        if(reject)return route.fulfill({status:422,body:'模拟失败'});
        submitted=true;const body=req.postDataJSON();
        conversation.messages=[{id:'u1',role:'user',content:body.topic,client_id:body.client_message_id,run_id:'1'},
          {id:'a1',role:'assistant',kind:'pending',run_id:'1'}];
        runs['1']={id:'1',intent:'chat',status:'running',request_hash:'test'};
        return route.fulfill({status:202,json:{run_id:'1',reply_message_id:'a1',message_id:'u1'}});
      }
      return route.fulfill({status:404,body:''});
    });
    await page.goto(origin);await page.locator('#topic').fill('什么叫倒叙');await page.locator('#topic').press('Control+Enter');
    await page.waitForFunction(()=>window.testStreams.length===1);
    await page.evaluate(()=>window.testStreams[0].send('delta','你好🙂'));
    await page.waitForFunction(()=>!!window.quillLatency.records()[0].points_ms.body_paint_opportunity);
    let record=await page.evaluate(()=>window.quillLatency.records()[0]);
    assert.ok('first_delta' in record.points_ms);assert.ok('body_dom' in record.points_ms);
    assert.equal(await page.locator('#messages .assistant-message .draft-body').last().textContent(),'你好🙂');
    // Reconnection replays a prefix without duplicating or clearing the text.
    await page.evaluate(()=>{const s=window.testStreams[0];s.onopen();s.send('delta','你');s.send('delta','好🙂');s.send('delta','！');});
    await page.waitForFunction(()=>document.querySelector('#messages .assistant-message .draft-body')?.textContent==='你好🙂！');
    unblock();
    conversation.messages[1]={id:'a1',role:'assistant',kind:'reply',content:'你好🙂！',run_id:'1'};
    runs['1'].status='completed';
    await page.evaluate(()=>window.testStreams[0].send('end','done'));
    await page.waitForFunction(()=>window.quillLatency.records()[0]?.outcome==='completed');
    record=await page.evaluate(()=>window.quillLatency.records()[0]);
    for(const key of ['submit','local_dom','conversation_ready','accepted_202','sse_open','first_delta','body_dom','body_paint_opportunity','sse_end','send_enabled'])assert.ok(key in record.points_ms,key);
    assert.ok(record.points_ms.first_delta<=record.points_ms.body_dom);
    assert.ok(!JSON.stringify(record).includes('倒叙'));
    reject=true;await page.locator('#topic').fill('再试一次');await page.locator('#topic').press('Control+Enter');
    await page.waitForFunction(()=>window.quillLatency.records()[1]?.outcome==='failed');
    assert.deepEqual(errors,[]);console.log('PASS 模拟延迟会话读取、正文绘制、恢复发送、失败及诊断隐私');
    console.log(JSON.stringify(record));
  }finally{await browser.close();}
}
main().catch(e=>{console.error(e);process.exitCode=1;});
