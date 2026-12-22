// Offline regression for citation rendering and source navigation.
const fs=require('node:fs'),path=require('node:path'),assert=require('node:assert/strict');
const runtime=path.join(process.env.USERPROFILE||'','.cache/codex-runtimes/codex-primary-runtime/dependencies/node/node_modules/playwright');
const {chromium}=require(fs.existsSync(runtime)?runtime:'playwright');
const html=fs.readFileSync(path.join(__dirname,'..','index.html'),'utf8');
const origin='http://quillwrite.test';

async function main(){
  const browser=await chromium.launch({channel:'msedge',headless:true});
  try{
    const page=await browser.newPage({viewport:{width:1360,height:840}}),errors=[];
    page.on('pageerror',e=>errors.push(e.message));
    const conversation={id:'c1',title:'引用测试',active_run_id:'r2',messages:[
      {id:'a1',role:'assistant',kind:'outline',run_id:'r1',outline_version:1,content:'提纲正文完整保留。先看 [W2]，再看 [W1]，重复 [W2]。未知 [W9]。'},
      {id:'a2',role:'assistant',kind:'reply',run_id:'r2',content:'普通正文保留。材料 [2.1]，网页 [W1]，再次 [2.1]。'}
    ]};
    const sources=[
      {id:'W1',read_status:'read',title:'第一网页',url:'https://example.org/1'},
      {id:'W2',read_status:'read',title:'第二网页',url:'https://example.org/2'},
      {read_status:'read',title:'无编号网页',url:'https://example.org/none'},
      {id:'W9',read_status:'unread',title:'未读取网页',url:'https://example.org/9'}
    ];
    const runs={
      r1:{id:'r1',intent:'create',status:'awaiting_outline_approval',outline_version:1,outline:conversation.messages[0].content,research:{status:'complete',search_count:1,candidate_count:4,sources}},
      r2:{id:'r2',intent:'create',status:'completed',result:conversation.messages[1].content,evidence:[{id:'2.1',name:'材料',text:'数据'}],research:{status:'complete',sources:[sources[0]]}}
    };
    await page.route('**/*',async route=>{
      const url=new URL(route.request().url()),p=url.pathname;
      if(url.origin!==origin)return route.abort();
      if(p==='/')return route.fulfill({contentType:'text/html; charset=utf-8',body:html});
      if(p==='/api/auth/session')return route.fulfill({json:{user:{id:'u',username:'测试',role:'user'}}});
      if(p==='/api/preferences')return route.fulfill({json:{font_size:18,send_key:'ctrl_enter',context_enabled:true,recent_turns:6}});
      if(p==='/api/web/settings')return route.fulfill({json:{enabled:true,available:true}});
      if(p==='/api/conversations')return route.fulfill({json:[conversation]});
      if(p==='/api/conversations/c1')return route.fulfill({json:{conversation,runs}});
      return route.fulfill({status:404,body:''});
    });
    await page.goto(origin+'/?conversation=c1');
    const outline=page.locator('[data-message-id="a1"] .draft-body');
    const reply=page.locator('[data-message-id="a2"] .draft-body');
    await outline.waitFor();
    assert.ok((await outline.textContent()).includes('提纲正文完整保留。'));
    assert.ok((await outline.textContent()).includes('[W9]'));
    assert.ok(!(await page.locator('#messages').textContent()).includes('undefined'));
    assert.deepEqual(await outline.locator('sup a').allTextContents(),['1','2','1']);
    assert.deepEqual(await reply.locator('sup a').allTextContents(),['1','2','1']);
    assert.equal(await page.locator('.citation-active,.citation-current').count(),0);
    await outline.locator('sup a').first().click();
    assert.equal(await page.locator('.citation-current').count(),1);
    assert.equal(await page.locator('#material-r1-W2.citation-active').count(),1);
    assert.ok((await page.locator('#web-status').textContent()).includes('实际引用 2 篇'));
    assert.equal(await page.locator('#web-used .source-card').count(),2);
    await outline.locator('sup a').nth(1).click();
    assert.equal(await page.locator('#material-r1-W1.citation-active').count(),1);
    assert.equal(await page.locator('#material-r1-W2.citation-active').count(),0);
    assert.deepEqual(errors,[]);
    console.log('PASS plain text, missing IDs, citation order, repeats, outline sources and navigation');
  }finally{await browser.close();}
}
main().catch(e=>{console.error(e);process.exitCode=1;});
