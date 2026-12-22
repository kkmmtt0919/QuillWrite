// Workbench layout and interactions using synthetic API responses only.
const fs=require('node:fs'),path=require('node:path'),assert=require('node:assert/strict');
const runtime=path.join(process.env.USERPROFILE||'','.cache/codex-runtimes/codex-primary-runtime/dependencies/node/node_modules/playwright');
const {chromium}=require(fs.existsSync(runtime)?runtime:'playwright');
const root=path.join(__dirname,'..'),html=fs.readFileSync(path.join(root,'index.html'),'utf8');
const output=process.env.QUILLWRITE_TEST_ARTIFACTS||path.join(root,'docs','screenshots','stage-d'),origin='https://quillwrite.test';
const prose='关于明日停水的通知\n\n各位业主，因供水管道检修，明日上午九时至十一时将暂停供水。请提前做好储水准备。\n\n给大家带来的不便，敬请谅解。';
async function main(){
  fs.mkdirSync(output,{recursive:true});
  const browser=await chromium.launch({channel:'msedge',headless:true});
  try{
    for(const [width,height] of [[1440,900],[1024,768],[390,844],[360,800],[430,932],[844,390]]){
      const ctx=await browser.newContext({viewport:{width,height},permissions:['clipboard-read','clipboard-write']});
      const page=await ctx.newPage(),errors=[],posts=[],uploads=[];
      page.on('pageerror',e=>errors.push(e.message));
      await page.addInitScript(()=>{window.streams=[];window.EventSource=class extends EventTarget{
        constructor(url){super();this.url=url;window.streams.push(this);queueMicrotask(()=>this.onopen?.());}
        close(){this.closed=true;} send(type,data){this.dispatchEvent(new MessageEvent(type,{data:JSON.stringify(data)}));}
      };});
      const conversation={id:'c1',title:'通知',messages:[],memory:{enabled:true,recent_turns:6}},runs={};
      let web={enabled:false,available:false},active=null,webFailure=false;
      const snapshot=()=>JSON.parse(JSON.stringify({conversation,runs,stream_replies:active?{[active.run_id]:active.reply_message_id}:{}}));
      await ctx.route('**/*',async route=>{
        const req=route.request(),url=new URL(req.url()),p=url.pathname;
        if(url.origin!==origin)return route.abort();
        if(p==='/')return route.fulfill({contentType:'text/html; charset=utf-8',body:html});
        if(p==='/assets/landscape.png')return route.fulfill({path:path.join(root,'assets','landscape.png'),contentType:'image/png'});
        if(p==='/api/auth/session')return route.fulfill({json:{user:{id:'1',username:'测试用户',role:'user'}}});
        if(p==='/api/preferences')return route.fulfill({json:{font_size:18,send_key:'ctrl_enter',context_enabled:true,recent_turns:6}});
        if(p==='/api/web/settings'){
          if(req.method()==='PUT'&&webFailure)return route.fulfill({status:500,body:'保存失败'});
          if(req.method()==='PUT')web={...web,...req.postDataJSON()};
          return route.fulfill({json:web});
        }
        if(p==='/api/conversations')return route.fulfill({json:[conversation]});
        if(p==='/api/conversations/c1')return route.fulfill({json:snapshot()});
        if(p==='/api/materials/parse'){
          const body=req.postDataBuffer().toString();uploads.push(body);
          if(body.includes('损坏材料'))return route.fulfill({status:422,body:'文件格式损坏'});
          const text=body.includes('新材料')?'新材料':'旧材料';
          return route.fulfill({json:{materials:[{id:text,name:'资料.txt',characters:1201}]}});
        }
        if(p==='/api/runs'&&req.method()==='POST'){
          const input=req.postDataJSON();posts.push(input);
          const id='r'+posts.length,reply='a'+posts.length,user='u'+posts.length;
          active={run_id:id,reply_message_id:reply,message_id:user};
          conversation.messages.push({id:user,role:'user',content:input.topic,client_id:input.client_message_id,run_id:id},{id:reply,role:'assistant',kind:'pending',run_id:id});
          runs[id]={id,intent:'create',writing_mode:'direct',status:'running',reply_message_id:reply,topic:input.topic,request_input:input};
          return route.fulfill({status:202,json:active});
        }
        if(p==='/api/user/memory')return route.fulfill({json:{}});
        return route.fulfill({status:404,body:''});
      });
      await page.goto(origin+'/?conversation=c1');
      await page.locator('#quick-actions').waitFor();
      await page.locator('.welcome-landscape').evaluate(img=>img.decode());
      assert.equal(await page.locator('#quick-actions button').count(),4);
      assert.equal(await page.locator('#quick-actions [data-quick]').count(),3);
      assert.ok(await page.evaluate(()=>document.querySelector('#quick-actions').getBoundingClientRect().top>=document.querySelector('.composer-box').getBoundingClientRect().bottom));
      assert.ok(await page.evaluate(()=>document.documentElement.scrollWidth<=innerWidth),'horizontal overflow '+width);
      const composer=await page.locator('#composer').boundingBox();
      assert.ok(composer&&composer.y>=0&&composer.y+composer.height<=height+2,'composer outside viewport '+width+'x'+height);
      const shot=width===1440||width===1024||width===390;
      if(shot)await page.screenshot({path:path.join(output,width+'-empty.png')});
      if(width===390){
        assert.ok(await page.locator('.brand-wordmark').isVisible(),'mobile brand remains visible');
        assert.equal(await page.locator('#collapse-sidebar').getAttribute('aria-expanded'),'false');
        await page.locator('#collapse-sidebar').click();
        await page.locator('#sidebar-nav').waitFor();
        await page.locator('#collapse-sidebar').click();
        await page.locator('.app-shell.sidebar-collapsed').waitFor();
        await page.evaluate(()=>document.documentElement.style.setProperty('--ui-font-step','2px'));
        await page.emulateMedia({reducedMotion:'reduce'});
        await page.evaluate(()=>document.documentElement.style.zoom='1.25');
        assert.ok(await page.locator('#topic').isVisible(),'input remains available at enlarged scale');
        await page.evaluate(()=>document.documentElement.style.removeProperty('zoom'));
        await page.setViewportSize({width:390,height:500});
        const compact=await page.locator('#composer').boundingBox();
        assert.ok(compact&&compact.y+compact.height<=502,'compact composer remains visible');
        await page.setViewportSize({width,height});
        await page.evaluate(()=>document.documentElement.style.removeProperty('--ui-font-step'));
        await page.emulateMedia({reducedMotion:'no-preference'});
      }
      if(width===360){
        await page.locator('#topic').fill('请总结这份材料的重点。');
        await page.locator('#materials').setInputFiles({name:'资料.txt',mimeType:'text/plain',buffer:Buffer.from('损坏材料')});
        await page.locator('#submit').click();
        await page.locator('#request-error').filter({hasText:'文件格式损坏'}).waitFor();
        assert.equal(posts.length,0);
        assert.equal(await page.locator('#materials').evaluate(el=>el.files.length),1);
        await page.getByRole('button',{name:'移除 资料.txt'}).click();
      }
      const mode=kind=>page.locator('[data-quick='+kind+']').click();
      const option=name=>page.locator('[data-option="'+name+'"]').click();
      assert.equal(await page.locator('#composer textarea').count(),1);
      for(const kind of ['edit','summary','write']){
        await mode(kind);
        assert.equal(await page.locator('[data-quick][aria-pressed=true]').count(),1);
        assert.equal(await page.locator('#mode-entry').isVisible(),kind==='write');
        assert.equal(await page.locator('#topic').inputValue(),width===360?'请总结这份材料的重点。':'');
        assert.ok(await page.evaluate(()=>document.documentElement.scrollWidth<=innerWidth));
        if(shot)await page.screenshot({animations:'disabled',path:path.join(output,width+'-'+kind+'.png')});
      }
      await mode('write');
      assert.equal(await page.locator('#quick-panel').isVisible(),false);
      assert.equal(await page.locator('[data-quick][aria-pressed=true]').count(),0);
      if(width===430){
        await mode('summary');
        await page.locator('#topic').fill('🙂'.repeat(1199));
        await page.locator('#pin-source').click();
        await page.locator('#materials').setInputFiles({name:'资料.txt',mimeType:'text/plain',buffer:Buffer.from('新材料')});
        await option('逐份对比');
        await page.locator('#topic').fill('请保留数字');
        await page.locator('#edit-source').click();
        assert.equal(await page.locator('#topic').inputValue(),'🙂'.repeat(1199));
        await mode('edit');await mode('summary');
        assert.equal(await page.locator('#topic').inputValue(),'请保留数字');
      }
      if(width===1024){
        await page.locator('#topic').fill('帮我把这句话改得礼貌些。');
        await page.locator('#submit').click();
        await page.locator('#input-guidance').waitFor();
        await page.locator('#topic').fill('');
        await mode('edit');
        await page.locator('#submit').click();
        await page.locator('#input-guidance').waitFor();
        assert.equal(posts.length,0);
        await option('只改错别字');
        await page.locator('#topic').fill('这份总结写的真好。');
      }
      if(width===390){
        await mode('summary');
        await option('行动清单');
        await page.locator('#materials').setInputFiles({name:'会议.txt',mimeType:'text/plain',buffer:Buffer.from('新材料')});
        assert.equal(await page.locator('[data-option="逐份对比"]').count(),0);
      }
      if(width===1440){
        await mode('write');
        assert.match(await page.locator('#topic').getAttribute('placeholder'),/活动/);
        await page.locator('#quick-suggestions select').selectOption('公众号文章');
        assert.match(await page.locator('#topic').getAttribute('placeholder'),/读者/);
        await mode('edit');
        await page.locator('#topic').fill('保留的原文');
        await page.locator('#pin-source').click();
        await mode('write');
        assert.equal(await page.locator('#source-chip').isVisible(),true);
        await page.locator('#quick-suggestions select').selectOption('请假条');
        await page.locator('#topic').fill('写一篇200字的文章，先给我提纲');
        await page.locator('#writing-mode').selectOption('direct');
        await page.locator('#mode-conflict').waitFor();
        await page.getByRole('button',{name:'按文字要求'}).click();
        assert.equal(await page.locator('#writing-mode').inputValue(),'outline');
        await page.locator('#topic').fill('写一份请假条，直接写完');
        await page.locator('#writing-mode').selectOption('direct');
        await page.locator('#remove-source').click();
        await page.locator('#materials').setInputFiles({name:'资料.txt',mimeType:'text/plain',buffer:Buffer.from('旧材料')});
        await page.locator('#materials').setInputFiles({name:'资料.txt',mimeType:'text/plain',buffer:Buffer.from('新材料')});
        await page.locator('#selected-materials button').click();
        assert.equal(await page.locator('#materials').evaluate(el=>el.files.length),0);
        await page.locator('#materials').setInputFiles({name:'资料.txt',mimeType:'text/plain',buffer:Buffer.from('新材料')});
        assert.equal(posts.length,0,'quick actions must not send');
        await page.locator('#web-settings-entry').click();
        await page.locator('#settings-dialog').waitFor();
        await page.locator('#web-enabled').check();
        webFailure=true;
        await page.locator('#save-web-setting').click();
        await page.getByText('保存失败',{exact:true}).waitFor();
        assert.equal(await page.locator('#web-enabled').isChecked(),false);
        webFailure=false;await page.locator('#web-enabled').check();
        await page.locator('#save-web-setting').click();
        await page.getByText('联网设置已保存。').waitFor();
        await page.locator('#close-settings').click();
        assert.equal(await page.locator('#toggle-web').getAttribute('aria-pressed'),'true');
      }else if(![390,430,1024].includes(width)){
        await page.locator('#topic').fill('写一份停水通知');
      }
      await page.locator('#submit').click();
      await page.waitForFunction(()=>window.streams.length===1);
      if(width===430){
        assert.equal(posts[0].quick_option,'逐份对比');
        assert.equal(posts[0].topic,'请保留数字');
        assert.equal(posts[0].source.length,2398);
        assert.deepEqual(posts[0].material_ids,['新材料']);
      }
      if(width===1440){
        assert.equal(posts[0].quick_option,'请假条');
        assert.equal(posts[0].quick_kind,'write');
        assert.equal(posts[0].requested_writing_mode,'direct');
        assert.equal(posts[0].material_ids[0],'新材料');assert.equal(uploads.length,1);
      }
      if(width===1024){
        assert.equal(posts[0].quick_kind,'edit');assert.equal(posts[0].quick_option,'只改错别字');
        assert.equal(posts[0].source,'这份总结写的真好。');assert.equal(posts[0].topic,'');
      }
      if(width===390){
        assert.equal(posts[0].quick_kind,'summary');assert.equal(posts[0].quick_option,'行动清单');
        assert.equal(posts[0].topic,'');assert.deepEqual(posts[0].material_ids,['新材料']);
      }
      await page.evaluate(t=>{const s=window.streams[0];s.send('stage','generating');s.send('delta',t);},prose);
      await page.locator('[data-message-id="a1"] .draft-body').filter({hasText:'关于明日停水的通知'}).waitFor();
      if(shot)await page.screenshot({path:path.join(output,width+'-generating.png')});
      Object.assign(runs.r1,{status:'completed',result:prose,document_version:1});
      Object.assign(conversation.messages[1],{kind:'reply',content:prose});
      conversation.active_run_id='r1';active=null;
      await page.evaluate(()=>window.streams[0].send('end','done'));
      await page.getByRole('button',{name:'复制全文'}).waitFor();
      assert.equal(await page.locator('#quick-actions button:visible').count(),4);
      if(shot)await page.screenshot({path:path.join(output,width+'-completed.png')});
      if(width===1440){
        await page.getByRole('button',{name:'复制全文'}).click();
        assert.equal((await page.evaluate(()=>navigator.clipboard.readText())).replace(/\r\n/g,'\n'),prose);
        await page.getByRole('button',{name:'改短一点'}).click();
        await page.locator('#draft-target').waitFor();
        await page.locator('#submit').click();
        await page.waitForFunction(()=>window.streams.length===2);
        assert.equal(posts[1].target_run_id,'r1');assert.equal(posts[1].target_document_version,1);
        assert.equal(posts[1].new_task,false);
        Object.assign(runs.r2,{status:'completed',result:'缩短后的通知',document_version:2,parent_run_id:'r1',action:'revise_draft'});
        Object.assign(conversation.messages[3],{kind:'reply',content:'缩短后的通知'});
        conversation.active_run_id='r2';active=null;
        await page.evaluate(()=>window.streams[1].send('end','done'));
        const revised=page.locator('[data-message-id="a2"]');
        await revised.getByText('更多',{exact:true}).click();
        await revised.getByRole('button',{name:'查看上一版'}).click();
        assert.equal(await page.locator('[data-message-id="a1"]').getByRole('button',{name:'改短一点'}).count(),0);
        await revised.getByText('更多',{exact:true}).click();
        await revised.getByRole('button',{name:'修改要求后重发'}).click();
        await page.locator('#draft-target').waitFor();
        assert.equal(await page.locator('#topic').inputValue(),posts[1].topic);
      }
      if(width===1024){
        await page.getByText('更多',{exact:true}).click();
        await page.getByRole('button',{name:'重新生成'}).click();
        await page.waitForFunction(()=>window.streams.length===2);
        assert.equal(posts[1].topic,posts[0].topic);
        assert.equal(posts[1].new_task,true);
        assert.notEqual(posts[1].client_message_id,posts[0].client_message_id);
      }
      assert.deepEqual(errors,[]);
      await ctx.close();
      console.log('PASS '+width+'x'+height);
    }
  }finally{await browser.close();}
}
main().catch(e=>{console.error(e);process.exitCode=1;});
