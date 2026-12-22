// Local, synthetic conversations and trend feeds only.
const assert=require('node:assert/strict');
const fs=require('node:fs'),path=require('node:path');
const {install,chromium,origin}=require('./interaction-fixture.cjs');
const output=process.env.QUILLWRITE_TEST_ARTIFACTS;
async function main(){
  if(output)fs.mkdirSync(output,{recursive:true});
  const browser=await chromium.launch({channel:'msedge',headless:true});
  try{
    for(const width of [1440,390,320]){
      const ctx=await browser.newContext({viewport:{width,height:width===1440?900:800}});
      const fixture=await install(ctx),errors=[],calls=[];
      const run=fixture.runs['2'];
      run.materials=[{name:'春季活动.docx',bytes:234}];
      run.material_ids=['file-B'];
      fixture.runs['1'].materials=[{name:'不属于本对话.txt'}];
      fixture.runs['1'].material_ids=['file-A'];
      const titles=['城市书房延长开放时间','春日市集吸引年轻人','非遗手艺走进校园','山间步道迎来赏花季','公共图书馆新馆开放','大学生用画笔记录家乡','社区志愿服务招募','一场音乐会点亮老街','夜市里的人间烟火','跟着节气去旅行'];
      let fail=false;
      await ctx.route('**/api/trends/*',route=>{
        const key=route.request().url().split('/').pop();calls.push(key);
        if(fail&&key==='baidu')return route.fulfill({status:502,body:'error'});
        const rows=key==='baidu'?[...titles].reverse():titles;
        return route.fulfill({json:{fetched_at:new Date().toISOString(),items:rows.map((title,i)=>({title,rank:i+1,url:'https://example.org/'+i}))}});
      });
      const page=await ctx.newPage();page.setDefaultTimeout(5000);
      page.on('pageerror',e=>errors.push(e.message));
      const at=selector=>page.locator(selector);
      const shot=async name=>{if(output)await page.screenshot({path:path.join(output,width+'-'+name+'.png'),animations:'disabled'});};
      await page.goto(origin+'/?conversation=B');
      await at('[data-document-run-id="2"]').waitFor();
      assert.equal(await at('[data-page="hot"],#hot-page').count(),0);
      assert.deepEqual(await at('#quick-actions button:visible').allTextContents(),['帮我写','帮我改','总结文件','热搜广场']);
      assert.equal(await at('#quick-actions').evaluate(n=>new Set([...n.children].map(b=>b.offsetTop)).size),1);
      assert.ok(await page.evaluate(()=>document.documentElement.scrollWidth<=innerWidth));
      assert.deepEqual(calls,[]);await shot('tools');
      await at('[data-quick=edit]').click();
      await at('#draft-target').waitFor();
      await at('[data-option="精简篇幅"]').click();
      await at('#clear-draft-target').click();
      assert.equal(await at('#draft-target').isVisible(),false);
      await at('[data-quick=write]').click();
      await at('#quick-context button').click();
      await at('#edit-source').click();
      assert.match(await at('#topic').inputValue(),/另一篇稿件/);
      await at('#remove-source').click();
      await at('[data-quick=summary]').click();
      assert.equal(await at('#quick-context option').count(),2);
      await at('#quick-context select').selectOption('file-B');
      assert.match(await at('#selected-materials').innerText(),/春季活动/);
      await at('[data-quick=write]').click();
      await at('#topic').fill('从读者的角度出发');
      const before=page.url();
      await at('#open-trends').click();
      await at('#douyin-list li').last().waitFor();await at('#baidu-list li').last().waitFor();
      assert.equal(await at('#trend-dialog li').count(),20);
      assert.equal(await at('#trend-dialog').evaluate(n=>n.scrollWidth<=n.clientWidth+1),true);
      await shot('trends');
      await page.keyboard.press('Escape');
      await at('#trend-dialog').waitFor({state:'hidden'});
      assert.equal(await at('#topic').inputValue(),'从读者的角度出发');
      await at('#open-trends').click();
      await at('#refresh-trends:enabled').waitFor();
      fail=true;await at('#refresh-trends').click();
      await at('#baidu-status').filter({hasText:'更新失败'}).waitFor();
      await at('#douyin-list button').first().click();
      assert.equal(await at('#trend-dialog').isVisible(),false);
      assert.equal(page.url(),before);
      assert.equal(await at('#topic').inputValue(),'从读者的角度出发\n'+titles[0]);
      assert.equal(await at('#topic').evaluate(n=>n===document.activeElement),true);
      assert.equal(await at('[data-quick=write]').getAttribute('aria-pressed'),'true');
      assert.match(await at('#selected-materials').innerText(),/春季活动/);
      assert.ok(calls.every(key=>key==='baidu'||key==='douyin'));
      assert.equal(fixture.posts.length,0);
      await at('#topic').fill('');
      if(width===1440){
        await at('#selected-materials button').click();
        await at('[data-quick=edit]').click();
        await at('#submit').click();
        await page.waitForFunction(()=>window.fixtureStreams.length>0);
        assert.equal(fixture.posts[0].target_run_id,'2');
        assert.equal(fixture.posts[0].target_document_version,1);
        assert.match(fixture.posts[0].topic,/精简篇幅/);
      }else{
        await at('[data-quick=summary]').click();await at('#submit').click();
        await page.waitForFunction(()=>window.fixtureStreams.length>0);
        assert.deepEqual(fixture.posts[0].material_ids,['file-B']);
        assert.equal(fixture.posts[0].quick_kind,'summary');
      }
      assert.equal(await at('#quick-actions button:visible').count(),4);
      assert.deepEqual(errors,[]);await ctx.close();
      console.log('PASS 常驻工具、对话引用、版本修改、历史附件、热搜广场',width);
    }
  }finally{await browser.close();}
}
main().catch(e=>{console.error(e);process.exitCode=1;});
