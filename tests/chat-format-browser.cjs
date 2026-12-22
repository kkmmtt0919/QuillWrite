// Offline UI regression. Exercise the same event handlers as a real SSE response.
const fs=require('node:fs'),path=require('node:path'),assert=require('node:assert/strict');
const runtime=path.join(process.env.USERPROFILE||'','.cache/codex-runtimes/codex-primary-runtime/dependencies/node/node_modules/playwright');
const {chromium}=require(fs.existsSync(runtime)?runtime:'playwright');
const html=fs.readFileSync(path.join(__dirname,'..','index.html'),'utf8');
const origin='http://quillwrite.test';
async function main(){
  const browser=await chromium.launch({channel:'msedge',headless:true});
  try{
    const page=await browser.newPage({viewport:{width:1360,height:840}}),errors=[];
    page.setDefaultTimeout(6000);
    page.on('pageerror',e=>errors.push(e.message));
    await page.addInitScript(()=>{
      window.EventSource=class extends EventTarget{
        constructor(){super();window.stream=this;queueMicrotask(()=>this.onopen?.());}
        close(){}
        send(type,data){this.dispatchEvent(new MessageEvent(type,{data:JSON.stringify(data)}));}
      };
      Object.defineProperty(navigator,'clipboard',{value:{writeText:async s=>window.copied=s}});
    });
    const conversation={id:'c1',title:'冬天喝点什么',messages:[]},runs={};
    await page.route('**/*',async route=>{
      const req=route.request(),url=new URL(req.url()),p=url.pathname;
      if(url.origin!==origin)return route.abort();
      if(p==='/')return route.fulfill({contentType:'text/html; charset=utf-8',body:html});
      if(p==='/api/auth/session')return route.fulfill({json:{user:{id:'1',username:'测试',role:'user'}}});
      if(p==='/api/preferences')return route.fulfill({json:{font_size:18,send_key:'ctrl_enter',context_enabled:true,recent_turns:6}});
      if(p==='/api/web/settings')return route.fulfill({json:{enabled:false,available:false}});
      if(p==='/api/conversations')return route.fulfill({json:[conversation]});
      if(p==='/api/conversations/c1')return route.fulfill({json:{conversation,runs}});
      if(p==='/api/runs'){
        const {topic,client_message_id,quick_kind}=req.postDataJSON();
        conversation.messages=[{id:'u1',role:'user',content:topic,client_id:client_message_id,run_id:'r1'},
          {id:'a1',role:'assistant',kind:'pending',run_id:'r1'}];
        runs.r1={id:'r1',status:'running',reply_message_id:'a1',intent:''};
        if(quick_kind==='write')Object.assign(runs.r1,{intent:'create',writing_mode:'outline'});
        return route.fulfill({status:202,json:{run_id:'r1',reply_message_id:'a1',message_id:'u1'}});
      }
      return route.fulfill({status:404,body:''});
    });
    const reply=page.locator('[data-message-id="a1"] .draft-body');
    const buttonStyle=el=>{const s=getComputedStyle(el);return [s.width,s.height,s.borderRadius,s.backgroundColor,s.boxShadow]};
    await page.goto(origin+'/?conversation=c1');
    await page.locator('.session').waitFor();
    const style=await page.locator('#submit').evaluate(buttonStyle);
    await page.locator('#topic').fill('冬天喝点什么？教我做一杯吧。');
    await page.locator('#submit').click();
    await page.locator('#stop-generation svg rect').waitFor();
    assert.deepEqual(await page.locator('#stop-generation').evaluate(buttonStyle),style);
    assert.equal(await page.locator('#stop-generation').innerText(),'');
    assert.equal(await page.locator('#stop-generation').getAttribute('aria-label'),'停止生成');
    const send=s=>page.evaluate(part=>window.stream.send('delta',part),s);
    const parts=['*','*热','可可','*','*'];
    for(const part of parts){
      await send(part);
      await page.evaluate(()=>new Promise(requestAnimationFrame));
      assert.ok(!(await reply.innerText()).includes('*'),'split delimiter flashed');
    }
    assert.equal(await reply.locator('strong').innerText(),'热可可');
    const firstBold=await reply.locator('strong').elementHandle();
    const burst='，我会选这一杯。把牛奶加热到刚刚冒出热气，先用两勺温牛奶调开可可粉，再慢慢倒入剩下的牛奶。';
    const firstFrame=await page.evaluate(async text=>{
      window.stream.send('delta',text);
      await new Promise(requestAnimationFrame);
      return document.querySelector('.assistant-message .draft-body').textContent;
    },burst);
    assert.ok(firstFrame.length>3&&firstFrame.length<burst.length+3);
    await page.waitForFunction(t=>document.querySelector('.assistant-message .draft-body').textContent===t,'热可可'+burst);
    const middle='\n\n## 一杯热可可的做法\n\n- **牛奶** 200 毫升\n- **可可粉** 10 克\n- 一点点盐\n\n> 喜欢浓郁口感，可以再加一小块黑巧克力。';
    await send(middle);
    await reply.locator('blockquote').filter({hasText:'巧克力。'}).waitFor();
    assert.ok(await firstBold.evaluate(el=>el.isConnected),'stream must retain the first paragraph');
    if(process.env.QW_UI_SHOT)await page.screenshot({path:process.env.QW_UI_SHOT});
    const tail='\n\n1. 搅拌\n2. 试试 `**原样**`\n\n```txt\n**原样**\n```\n\n| 品名 | 重量 |\n|---|---|\n|可可粉|10 g|\n\n[W1] [W2] <img src=x> [危险](javascript:alert) [示例](https://example.org)';
    const content=parts.join('')+burst+middle+tail;
    Object.assign(conversation.messages[1],{kind:'reply',content});
    Object.assign(runs.r1,{intent:'chat',status:'completed',result:content,research:{sources:[{id:'W1',read_status:'read',url:'https://example.org',title:'示例'}]}});
    await page.evaluate(s=>{window.stream.send('delta',s);window.stream.send('end','done');},tail);
    await page.locator('[aria-label="复制回复"]').waitFor();
    assert.equal(await reply.locator('strong').first().innerText(),'热可可');
    assert.equal(await reply.locator('ul li').count(),3);
    assert.equal(await reply.locator('ol li').count(),2);
    assert.equal(await reply.locator('pre code').textContent(),'**原样**');
    assert.equal(await reply.locator('table td').last().innerText(),'10 g');
    assert.equal(await reply.locator('img,script,a[href^="javascript:"]').count(),0);
    assert.equal(await reply.locator('a').count(),2);
    assert.equal(await reply.locator('a[href="#material-r1-W1"]').count(),1);
    await page.locator('[aria-label="复制回复"]').click();
    assert.ok((await page.evaluate(()=>window.copied)).startsWith('热可可，'));
    conversation.messages[0].content='**冬天**喝点什么？';
    conversation.messages[1].content='**热可可，试试吧。';
    await page.setViewportSize({width:390,height:844});
    await page.reload();
    await reply.locator('strong').first().waitFor();
    assert.equal(await reply.locator('strong').innerText(),'热可可');
    assert.equal(await reply.innerText(),'热可可，试试吧。');
    assert.equal(await page.locator('.user-message .draft-body').textContent(),'**冬天**喝点什么？');
    assert.ok(await page.evaluate(()=>document.documentElement.scrollWidth<=innerWidth));
    const summary='## 行动清单\n\n| 任务 | 负责人 | 截止时间 |\n|---|---|---|\n|提交报告 [1.2]|王明|周五|';
    conversation.active_run_id='r1';conversation.messages[1].content=summary;
    Object.assign(runs.r1,{intent:'synthesize',result:summary,request_input:{quick_kind:'summary',quick_option:'行动清单'},evidence:[{id:'1.2',name:'会议记录',text:'王明周五提交报告'}]});
    await page.reload();
    await reply.locator('table td').first().waitFor();
    assert.equal(await reply.locator('table .citation-ref').getAttribute('data-citation-id'),'1.2');
    await reply.locator('td').nth(1).evaluate(cell=>{
      const range=document.createRange();range.selectNodeContents(cell.lastChild);
      const selection=getSelection();selection.removeAllRanges();selection.addRange(range);
    });
    await page.locator('#selection-toolbar').waitFor();
    assert.ok(await page.evaluate(()=>document.documentElement.scrollWidth<=innerWidth));
    conversation.messages=[];delete conversation.active_run_id;delete runs.r1;
    await page.setViewportSize({width:1360,height:840});
    await page.reload();
    await page.locator('[data-quick=write]').click();
    await page.locator('#writing-mode').selectOption('outline');
    await page.locator('#topic').fill('春季读书会');
    await page.locator('#submit').click();
    await page.locator('#stop-generation').waitFor();
    await page.waitForFunction(()=>!!window.stream);
    const intro='标题：春季读书会；读者：社区居民；目标：介绍活动亮点与参与方式。';
    const head=intro+'\n\n1. **活动概况**';
    await send(head.slice(0,-1));
    await reply.locator('ol strong').filter({hasText:'活动概况'}).waitFor();
    assert.ok(!(await reply.innerText()).includes('*'),'split bold delimiter leaked in outline');
    const body='\n交代活动时间和地点，点明本次主题。\n\n2. **现场亮点**\n描述读者交流的具体场景。\n\n3. **参与方式**\n说明报名时间与后续安排。';
    await send('*'+body);
    await reply.locator('ol strong').last().filter({hasText:'参与方式'}).waitFor();
    const outline=head+body;
    Object.assign(conversation.messages[1],{kind:'outline',outline_version:2,content:outline});
    Object.assign(runs.r1,{status:'awaiting_outline_approval',outline,outline_version:2,outline_history:[{version:1,text:'## 初稿\n1.**原来的标题**\n- 说明活动背景。'}]});
    conversation.active_run_id='r1';
    await page.evaluate(()=>window.stream.send('end','done'));
    await page.getByRole('button',{name:'修改这份提纲'}).waitFor();
    assert.deepEqual(await reply.locator('ol strong').allTextContents(),['活动概况','现场亮点','参与方式']);
    assert.deepEqual(await reply.locator('ol').evaluateAll(nodes=>nodes.map(n=>n.start)),[1,2,3]);
    assert.ok(!(await reply.innerText()).includes('**'));
    const history=page.locator('#outline-history-versions');
    assert.equal(await history.locator('details').first().locator('strong').count(),3);
    assert.equal(await history.locator('details').last().locator('h3').textContent(),'初稿');
    assert.equal(await history.locator('details').last().locator('ol strong').textContent(),'原来的标题');
    if(process.env.QUILLWRITE_TEST_ARTIFACTS){
      fs.mkdirSync(process.env.QUILLWRITE_TEST_ARTIFACTS,{recursive:true});
      await page.locator('[data-message-id="a1"]').screenshot({path:path.join(process.env.QUILLWRITE_TEST_ARTIFACTS,'outline.png'),animations:'disabled'});
    }
    await page.setViewportSize({width:390,height:844});
    Object.assign(runs.r1,{status:'completed',reply_message_id:'a2',result:'已完成的文章'});
    await page.reload();
    await reply.locator('strong').first().waitFor();
    assert.equal(await reply.locator('strong').count(),3);
    assert.ok(!(await reply.innerText()).includes('**'));
    assert.ok(await page.evaluate(()=>document.documentElement.scrollWidth<=innerWidth));
    console.log('PASS 提纲跨分片加粗、编号、生成完成、历史版本和正文生成后重载');
    assert.deepEqual(errors,[]);
    console.log('PASS 停止键样式、跨分片粗体、分帧、标题列表、代码、表格、链接、引用、复制与手机重载');
  }finally{await browser.close();}
}
main().catch(e=>{console.error(e);process.exitCode=1;});
