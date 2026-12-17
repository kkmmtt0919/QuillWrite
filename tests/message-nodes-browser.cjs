// Exercises the actual message event handlers with a synthetic 100-turn history.
const fs=require('node:fs'),path=require('node:path'),assert=require('node:assert/strict');
const runtime=path.join(process.env.USERPROFILE||'','.cache/codex-runtimes/codex-primary-runtime/dependencies/node/node_modules/playwright');
const {chromium}=require(fs.existsSync(runtime)?runtime:'playwright');
const html=fs.readFileSync(path.join(__dirname,'..','index.html'),'utf8'), origin='http://quillwrite.test';
async function main(){
  const browser=await chromium.launch({channel:'msedge',headless:true});
  try{
    const ctx=await browser.newContext(),page=await ctx.newPage(),errors=[];
    page.on('pageerror',e=>errors.push(e.message));
    await page.addInitScript(()=>{window.testStreams=[];window.EventSource=class extends EventTarget{
      constructor(){super();window.testStreams.push(this);queueMicrotask(()=>this.onopen?.());}
      close(){} send(type,data){this.dispatchEvent(new MessageEvent(type,{data:JSON.stringify(data)}));}
    };});
    const conversation={id:'1',title:'测试',memory:{enabled:true,recent_turns:6},messages:[]},runs={};
    for(let i=0;i<100;i++){
      const id='r'+i,content='这是一段旧稿，保留文字选择。'.repeat(20);
      runs[id]={id,intent:'chat',status:'completed',result:content};
      conversation.messages.push({id:'u'+i,role:'user',content:'问题',run_id:id},{id:'a'+i,role:'assistant',kind:'reply',content,run_id:id});
    }
    await ctx.route('**/*',async route=>{
      const req=route.request(),url=new URL(req.url()),p=url.pathname;
      if(url.origin!==origin)return route.abort();
      if(p==='/')return route.fulfill({contentType:'text/html; charset=utf-8',body:html});
      if(p==='/api/auth/session')return route.fulfill({json:{user:{id:'1',username:'test',role:'user'}}});
      if(p==='/api/preferences')return route.fulfill({json:{font_size:18,send_key:'ctrl_enter',context_enabled:true,recent_turns:6}});
      if(p==='/api/web/settings')return route.fulfill({json:{enabled:false,available:false}});
      if(p==='/api/conversations')return route.fulfill({json:[conversation,{id:'2',title:'另一对话'}]});
      if(p==='/api/conversations/1')return route.fulfill({json:{conversation,runs}});
      if(p==='/api/conversations/2')return route.fulfill({json:{conversation:{id:'2',title:'另一对话',messages:[],memory:{enabled:true,recent_turns:6}},runs:{}}});
      if(p==='/api/runs'){
        const input=req.postDataJSON();runs.new={id:'new',intent:'chat',status:'running',request_hash:'test'};
        conversation.messages.push({id:'un',role:'user',content:input.topic,client_id:input.client_message_id,run_id:'new'},{id:'an',role:'assistant',kind:'pending',run_id:'new'});
        return route.fulfill({status:202,json:{run_id:'new',message_id:'un',reply_message_id:'an'}});
      }
      return route.fulfill({status:404,body:''});
    });
    await page.goto(origin+'/?conversation=1');await page.locator('[data-message-id="a0"]').waitFor();
    await page.locator('#topic').fill('什么叫倒叙');
    const composing=await page.locator('#topic').evaluate(el=>el.dispatchEvent(new KeyboardEvent('keydown',{key:'Enter',ctrlKey:true,isComposing:true,bubbles:true,cancelable:true})));
    assert.ok(composing,'输入法选字不应触发发送');
    await page.locator('#topic').press('Control+Enter');
    await page.waitForFunction(()=>window.testStreams.length>0);
    await page.evaluate(()=>{
      const scroll=document.getElementById('chat-history');scroll.scrollTop=0;
      const node=document.querySelector('[data-message-id="a0"] .draft-body');window.oldNode=node;
      const range=document.createRange();range.setStart(node.firstChild,0);range.setEnd(node.firstChild,6);
      const sel=getSelection();sel.removeAllRanges();sel.addRange(range);window.oldSelection=sel.toString();
    });
    await page.evaluate(async()=>{for(let i=0;i<25;i++){window.testStreams[0].send('delta','字');await new Promise(requestAnimationFrame);}});
    await page.waitForFunction(()=>document.querySelector('[data-message-id="an"] .draft-body')?.textContent==='字'.repeat(25));
    const result=await page.evaluate(()=>({same:window.oldNode===document.querySelector('[data-message-id="a0"] .draft-body'),selection:getSelection().toString(),original:window.oldSelection,top:document.getElementById('chat-history').scrollTop,latest:!document.getElementById('latest-reply').hidden}));
    assert.ok(result.same);assert.equal(result.selection,result.original);assert.ok(result.top<80);assert.ok(result.latest);
    await page.locator('#latest-reply').click();
    await page.locator('[data-conversation-id="2"] .session').click();
    await page.waitForURL('**/?conversation=2');
    await page.evaluate(()=>window.testStreams[0].send('delta','迟到文字'));
    assert.equal(await page.locator('#messages').textContent(),'');
    assert.deepEqual(errors,[]);console.log('PASS 100 轮、25 次增量、旧节点与选区、滚动、切换对话',JSON.stringify(result));
  }finally{await browser.close();}
}
main().catch(e=>{console.error(e);process.exitCode=1;});
