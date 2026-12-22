// Attachment interactions using synthetic clipboard data and a mock API.
const fs=require('node:fs'),path=require('node:path'),assert=require('node:assert/strict');
const runtime=path.join(process.env.USERPROFILE||'','.cache/codex-runtimes/codex-primary-runtime/dependencies/node/node_modules/playwright');
const {chromium}=require(fs.existsSync(runtime)?runtime:'playwright');
const html=fs.readFileSync(path.join(__dirname,'..','index.html'),'utf8'),origin='http://quillwrite.test';
const baseline=process.env.QUILLWRITE_COMPARE_BASELINE==='1'
  ?require('node:child_process').execFileSync('git',['show','1d3fbfc:index.html'],{cwd:path.join(__dirname,'..'),encoding:'utf8',maxBuffer:8<<20}):null;

async function main(){
  const browser=await chromium.launch({channel:'msedge',headless:true});
  try{
    for(const viewport of [{width:1440,height:900},{width:390,height:844}]){
      const ctx=await browser.newContext({viewport}),page=await ctx.newPage();
      const uploads=[],posts=[],errors=[];
      let delay=false,release=null,done=false,servingBaseline=false;
      const conversations=[{id:'c1',title:'第一对话',messages:[]},{id:'c2',title:'第二对话',messages:[]}];
      page.on('pageerror',e=>errors.push(e.message));
      await page.addInitScript(()=>{window.EventSource=class extends EventTarget{constructor(){super();queueMicrotask(()=>this.onopen?.());}close(){}};});
      await ctx.route('**/*',async route=>{
        const req=route.request(),u=new URL(req.url()),p=u.pathname;
        if(u.origin!==origin)return route.abort();
        if(p==='/')return route.fulfill({contentType:'text/html; charset=utf-8',body:servingBaseline?baseline:html});
        if(p==='/assets/landscape.png')return route.fulfill({path:path.join(__dirname,'..','assets','landscape.png')});
        if(p==='/api/auth/session')return route.fulfill({json:{user:{id:'alice',username:'测试用户'}}});
        if(p==='/api/preferences')return route.fulfill({json:{font_size:18,send_key:'ctrl_enter',context_enabled:true,recent_turns:6}});
        if(p==='/api/web/settings')return route.fulfill({json:{enabled:false,available:false}});
        if(p==='/api/conversations')return route.fulfill({json:conversations});
        if(p==='/api/conversations/c1'||p==='/api/conversations/c2')return route.fulfill({json:{conversation:conversations[p.endsWith('1')?0:1],runs:{}}});
        if(p==='/api/materials/parse'){
          const body=req.postDataBuffer().toString('utf8');
          const names=[...body.matchAll(/filename="([^"]+)"/g)].map(m=>m[1]);
          uploads.push(names);
          if(delay){await new Promise(r=>release=r);try{return await route.fulfill({json:{materials:[]}});}catch{return;}}
          return route.fulfill({json:{materials:names.map((name,i)=>({id:'ref'+uploads.length+'_'+i,name,characters:12}))}});
        }
        if(p==='/api/runs'&&req.method()==='POST'){
          posts.push(req.postDataJSON());done=true;
          return route.fulfill({status:202,json:{run_id:'1',message_id:'u1',reply_message_id:'a1',conversation_id:'c1'}});
        }
        return route.fulfill({status:404,body:''});
      });
      const layout=()=>page.locator('#composer').evaluate(el=>[...el.querySelectorAll('button,textarea,select')].map(n=>{
        const r=n.getBoundingClientRect(),s=getComputedStyle(n);
        return [n.tagName,n.id,s.display!=='none'&&s.visibility!=='hidden'&&r.width>0&&r.height>0,
          ...[r.x,r.y,r.width,r.height].map(Math.round)];
      }));
      const ready=async()=>{
        await page.locator('#topic').waitFor();
        await page.waitForFunction(()=>document.querySelector('#run-state').textContent==='可以继续发送消息。');
        await page.evaluate(()=>document.fonts.ready);await page.waitForTimeout(350);
      };
      let originalLayout;
      if(baseline){
        servingBaseline=true;await page.goto(origin+'/?conversation=c1');await ready();
        originalLayout=await layout();servingBaseline=false;
      }
      await page.goto(origin+'/?conversation=c1');
      await ready();
      if(originalLayout)assert.deepEqual(await layout(),originalLayout,'composer layout changed from baseline');
      const buttonCount=await page.locator('#composer button').count();
      assert.equal(await page.locator('#add-materials').count(),1);
      assert.equal(await page.locator('#quick-actions button').count(),4);
      const paste=async (bytes,text='')=>page.locator('#topic').evaluate((el,{bytes,text})=>{
        const dt=new DataTransfer();
        dt.items.add(new File([new Uint8Array(bytes)],'image.png',{type:'image/png'}));
        if(text)dt.setData('text/plain',text);
        const event=new ClipboardEvent('paste',{clipboardData:dt,bubbles:true,cancelable:true});
        el.dispatchEvent(event);return event.defaultPrevented;
      },{bytes,text});
      await page.locator('#topic').fill('综合这些材料写汇报');
      for(let i=0;i<5;i++)assert.equal(await paste([i+1]),true);
      assert.equal(await paste([99]),true);
      assert.equal(await page.locator('#selected-materials .material-chip').count(),5,'sixth screenshot must be rejected');
      while(await page.locator('#selected-materials button').count())await page.locator('#selected-materials button').first().click();
      assert.equal(await paste([1,2,3]),true);
      assert.equal(await paste([4,5,6]),true);
      assert.equal(await page.locator('#selected-materials .material-chip').count(),2);
      assert.equal(uploads.length,0,'paste must not upload');
      await page.locator('#selected-materials button').first().click();
      assert.equal(await page.locator('#selected-materials .material-chip').count(),1);
      assert.equal(await paste([7],'单元格文字'),false,'text must retain default paste');
      assert.equal(await page.locator('#selected-materials .material-chip').count(),1);
      await page.locator('#materials').setInputFiles([
        {name:'plan.pptx',mimeType:'application/octet-stream',buffer:Buffer.from('ppt')},
        {name:'sales.xlsx',mimeType:'application/octet-stream',buffer:Buffer.from('xls')}
      ]);
      assert.equal(await page.locator('#selected-materials .material-chip').count(),3);
      assert.equal(await page.locator('#composer button').count()-3,buttonCount);
      delay=true;
      await page.locator('#submit').click();
      await page.locator('#stop-generation').waitFor();
      await page.locator('#stop-generation').click();
      assert.equal(posts.length,0,'stopped OCR must not start writing');
      assert.equal(await page.locator('#topic').inputValue(),'综合这些材料写汇报');
      assert.equal(await page.locator('#selected-materials .material-chip').count(),3);
      delay=false;if(release)release();
      const response=page.waitForResponse(r=>new URL(r.url()).pathname==='/api/runs'&&r.request().method()==='POST');
      await page.locator('#submit').click();await response;
      assert.equal(posts.length,1);
      assert.equal(posts[0].material_ids.length,3);
      assert.equal(posts[0].materials.length,0,'extracted text must stay on server');
      assert.equal(uploads.at(-1)[1],'plan.pptx');
      assert.equal(uploads.at(-1)[2],'sales.xlsx');
      const switchConversation=async id=>{
        if(await page.locator('.app-shell.sidebar-collapsed').count())await page.locator('#collapse-sidebar').click();
        await page.locator(`[data-conversation-id="${id}"] .session`).click();
        await page.waitForFunction(id=>location.search==='?conversation='+id,id);
      };
      await switchConversation('c2');
      await page.locator('#topic').fill('新对话里的草稿');
      assert.equal(await paste([8,9]),true);
      delay=true;
      const reading=page.waitForRequest(r=>new URL(r.url()).pathname==='/api/materials/parse');
      await page.locator('#submit').click();await reading;
      await switchConversation('c1');
      await page.locator('#topic').fill('切换后的新草稿');
      delay=false;if(release)release();
      await page.waitForTimeout(150);
      assert.equal(posts.length,1,'late parse must not submit in another conversation');
      assert.equal(await page.locator('#topic').inputValue(),'切换后的新草稿');
      assert.equal(await page.locator('#selected-materials .material-chip').count(),0);
      await page.locator('[data-quick=edit]').click();
      await page.locator('#topic').fill(' '.repeat(65536)+'首段\n'+'甲'.repeat(700000)+'\n尾段');
      await page.locator('#pin-source').click();
      await page.locator('#topic').fill('切换后的新草稿');
      const longResponse=page.waitForResponse(r=>new URL(r.url()).pathname==='/api/runs'&&r.request().method()==='POST');
      await page.locator('#submit').click();await longResponse;
      assert.equal(posts.length,2);
      assert.equal(posts[1].source,'');
      assert.ok(posts[1].source_ids.length>10,'long pasted source must use chunk references');
      assert.equal(new Set(posts[1].source_ids).size,posts[1].source_ids.length);
      assert.deepEqual(errors,[]);
      await ctx.close();
      console.log('PASS attachments',viewport.width,'paste, text priority, mixed files, stop, retry, references');
    }
  }finally{await browser.close();}
}
main().catch(e=>{console.error(e);process.exitCode=1;});
