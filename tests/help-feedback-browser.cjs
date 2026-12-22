// Responsive help and feedback checks using synthetic API responses.
const fs=require('node:fs'),path=require('node:path'),assert=require('node:assert/strict');
const runtime=path.join(process.env.USERPROFILE||'','.cache/codex-runtimes/codex-primary-runtime/dependencies/node/node_modules/playwright');
const {chromium}=require(fs.existsSync(runtime)?runtime:'playwright');
const root=path.join(__dirname,'..'),html=fs.readFileSync(path.join(root,'index.html'),'utf8');
const origin='https://quillwrite.test';

async function main(){
  const browser=await chromium.launch({channel:'msedge',headless:true});
  try{
    for(const [width,height] of [[1440,900],[390,844],[360,740]]){
      const context=await browser.newContext({viewport:{width,height},permissions:['clipboard-read','clipboard-write']});
      const page=await context.newPage(),posts=[],errors=[];
      page.on('pageerror',error=>errors.push(error.message));
      let release,started;
      const waiting=new Promise(resolve=>{started=resolve;});
      const held=new Promise(resolve=>{release=resolve;});
      await context.route('**/*',async route=>{
        const request=route.request(),url=new URL(request.url()),p=url.pathname;
        if(url.origin!==origin)return route.abort();
        if(p==='/')return route.fulfill({contentType:'text/html; charset=utf-8',body:html});
        if(p==='/assets/landscape.png')return route.fulfill({path:path.join(root,'assets','landscape.png'),contentType:'image/png'});
        if(p==='/api/auth/session')return route.fulfill({json:{user:{id:'1',username:'测试用户',role:'user'}}});
        if(p==='/api/preferences')return route.fulfill({json:{font_size:18,send_key:'ctrl_enter',context_enabled:true,recent_turns:6}});
        if(p==='/api/web/settings')return route.fulfill({json:{enabled:false,available:false}});
        if(p==='/api/conversations')return route.fulfill({json:[]});
        if(p==='/api/feedback'){
          posts.push(request.postDataJSON());
          if(posts.length===1){started();await held;return route.abort('failed');}
          return route.fulfill({status:201,json:{id:'FB-0123456789abcdef01234567'}});
        }
        return route.fulfill({status:404,body:''});
      });
      await page.goto(origin+'/');
      assert.equal(await page.getByText('附件说明',{exact:true}).count(),0);
      await page.locator('#topic').fill('保留这份草稿');
      await page.locator('#materials').setInputFiles({name:'原始资料.txt',mimeType:'text/plain',buffer:Buffer.from('附件内容')});
      async function open(){
        if(!await page.locator('#account-trigger').isVisible())await page.locator('#collapse-sidebar').click();
        await page.locator('#account-trigger').click();await page.locator('#open-help').click();await page.locator('#help-dialog').waitFor();
      }
      await open();
      assert.equal(await page.locator('#help-guide').isVisible(),true);
      assert.equal(await page.locator('.help-faq details').count(),6);
      assert.match(await page.locator('.help-faq details').filter({hasText:'怎样改写或总结原文'}).textContent(),/补充要求/);
      assert.equal(await page.locator('[data-copy-example]').count(),3);
      await page.locator('[data-copy-example]').first().click();
      assert.equal(await page.evaluate(()=>navigator.clipboard.readText()),'请直接写一篇 500 字的活动通知，语气亲切。');
      await page.locator('.help-faq summary').first().click();
      assert.equal(await page.locator('.help-faq details').first().getAttribute('open')!==null,true);
      const attachmentFaq=page.locator('.help-faq details').filter({hasText:'支持哪些文件、怎么粘贴截图'});
      await attachmentFaq.locator('summary').click();
      const attachmentHelp=await attachmentFaq.innerText();
      for(const text of ['20 MiB','50 MiB','100 页','Ctrl / ⌘ + V','计费'])assert.ok(attachmentHelp.includes(text));
      await page.locator('#help-feedback-tab').click();
      await page.locator('#feedback-kind').selectOption('suggestion');
      await page.locator('#feedback-description').fill('希望增加一个快捷入口');
      await page.locator('#close-help').click();
      await open();await page.locator('#help-feedback-tab').click();
      assert.equal(await page.locator('#feedback-description').inputValue(),'希望增加一个快捷入口');
      await page.locator('#submit-feedback').click();await waiting;
      await page.locator('#feedback-form').evaluate(form=>form.requestSubmit());
      assert.equal(posts.length,1);
      release();await page.locator('#feedback-status').filter({hasText:'输入已保留'}).waitFor();
      assert.equal(await page.locator('#feedback-description').inputValue(),'希望增加一个快捷入口');
      await page.locator('#submit-feedback').click();
      await page.locator('#feedback-status').filter({hasText:'FB-0123456789abcdef01234567'}).waitFor();
      assert.equal(posts.length,2);assert.deepEqual(posts[0],posts[1]);
      assert.deepEqual(Object.keys(posts[0]).sort(),['description','kind','request_id']);
      await page.locator('#close-help').click();
      assert.equal(await page.locator('#topic').inputValue(),'保留这份草稿');
      assert.equal(await page.locator('#materials').evaluate(el=>el.files.length),1);
      assert.ok(await page.locator('#selected-materials').innerText().then(s=>s.includes('原始资料.txt')));
      assert.deepEqual(errors,[]);
      await context.close();console.log(`help/feedback ${width}x${height} passed`);
    }
  }finally{await browser.close();}
}
main().catch(error=>{console.error(error);process.exitCode=1;});
