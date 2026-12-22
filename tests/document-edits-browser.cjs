// Selection and version history with synthetic API responses.
const fs=require('node:fs'),path=require('node:path'),assert=require('node:assert/strict');
const runtime=path.join(process.env.USERPROFILE||'','.cache/codex-runtimes/codex-primary-runtime/dependencies/node/node_modules/playwright');
const {chromium}=require(fs.existsSync(runtime)?runtime:'playwright');
const html=fs.readFileSync(path.join(__dirname,'..','index.html'),'utf8'),origin='http://quillwrite.test';
async function main(){
  const browser=await chromium.launch({channel:'msedge',headless:true});
  try{
    for(const [width,height,touch] of [[1440,900,false],[390,844,true]]){
      const ctx=await browser.newContext({viewport:{width,height},hasTouch:touch});
      const page=await ctx.newPage(),errors=[],previews=[],accepts=[],restores=[];
      page.on('pageerror',e=>errors.push(e.message));
      const original='🙂重复句。\n第二段🙂重复句。[1.1]结尾';
      const runs={'1':{id:'1',task_id:'1',intent:'create',status:'completed',document_version:1,reply_message_id:'a1',result:original,evidence:[{id:'1.1',text:'资料'}]}};
      const conversation={id:'c1',title:'稿件',active_run_id:'1',memory:{enabled:true,recent_turns:6},
        messages:[{id:'u1',role:'user',content:'写稿',run_id:'1'},{id:'a1',role:'assistant',kind:'reply',content:original,run_id:'1'}]};
      let pendingPreview=null;
      const addVersion=(text,parent,kind)=>{
        const id=String(Object.keys(runs).length+1),reply='a'+id;
        runs[id]={...runs[parent],id,parent_run_id:parent,document_version:runs[parent].document_version+1,reply_message_id:reply,result:text,action:kind,document_change:{kind,source_run_id:parent}};
        conversation.active_run_id=id;
        conversation.messages.push({id:'u'+id,role:'user',kind:'action',content:'修改',run_id:id},{id:reply,role:'assistant',kind:'reply',content:text,run_id:id});
        return id;
      };
      await ctx.route('**/*',async route=>{
        const req=route.request(),url=new URL(req.url()),p=url.pathname;
        if(url.origin!==origin)return route.abort();
        if(p==='/')return route.fulfill({contentType:'text/html; charset=utf-8',body:html});
        if(p==='/api/auth/session')return route.fulfill({json:{user:{id:'1',username:'测试',role:'user'}}});
        if(p==='/api/preferences')return route.fulfill({json:{font_size:18,send_key:'ctrl_enter',context_enabled:true,recent_turns:6}});
        if(p==='/api/web/settings')return route.fulfill({json:{enabled:false,available:false}});
        if(p==='/api/conversations')return route.fulfill({json:[conversation]});
        if(p==='/api/conversations/c1')return route.fulfill({json:{conversation,runs}});
        if(p.endsWith('/document-edits/preview')){
          pendingPreview=req.postDataJSON();previews.push(pendingPreview);
          return route.fulfill({json:{preview_id:'preview'+previews.length,original:pendingPreview.selection.text,replacement:'新句。[1.1]'}});
        }
        if(p.endsWith('/document-edits/accept')){
          accepts.push(req.postDataJSON());const base=runs[conversation.active_run_id],s=pendingPreview.selection;
          const points=Array.from(base.result),text=points.slice(0,s.start).join('')+'新句。[1.1]'+points.slice(s.end).join('');
          return route.fulfill({json:{run_id:addVersion(text,base.id,'selection_edit'),document_version:2}});
        }
        if(p.endsWith('/document-edits/restore')){
          const input=req.postDataJSON();restores.push(input);
          return route.fulfill({json:{run_id:addVersion(runs[input.source_run_id].result,input.base_run_id,'restore'),document_version:3}});
        }
        return route.fulfill({status:404,body:''});
      });
      await page.goto(origin+'/?conversation=c1');
      await page.locator('[data-message-id="a1"] .draft-body').waitFor();
      async function select(runID,text){
        await page.locator('[data-document-run-id="'+runID+'"]').scrollIntoViewIfNeeded();
        await page.evaluate(({runID,text,all})=>{
          const body=document.querySelector('[data-document-run-id="'+runID+'"]'),start=all.lastIndexOf(text);
          if(start<0)throw Error('selection missing');
          const nodes=[];
          function visit(n){
            if(n.nodeType===Node.TEXT_NODE)nodes.push({node:n,length:n.length});
            else if(n.matches?.('.citation-ref'))nodes.push({node:n,length:n.dataset.citationId.length+2,link:true});
            else for(const child of n.childNodes)visit(child);
          }
          visit(body);
          const locate=offset=>{
            for(const part of nodes){
              if(offset<=part.length){
                if(!part.link)return [part.node,offset];
                const parent=part.node.parentNode,index=Array.prototype.indexOf.call(parent.childNodes,part.node);
                if(offset===0)return [parent,index];
                if(offset===part.length)return [parent,index+1];
                throw Error('partial citation');
              }
              offset-=part.length;
            }
            throw Error('offset');
          };
          const [a,x]=locate(start),[b,y]=locate(start+text.length),range=document.createRange();
          range.setStart(a,x);range.setEnd(b,y);const sel=getSelection();sel.removeAllRanges();sel.addRange(range);
        },{runID,text,all:runs[runID].result});
        await page.locator('#selection-toolbar').waitFor({state:'visible'});
      }
      await select('1','重复句。[1.1]');
      await page.locator('[data-edit-action="polish"]').click();
      await page.locator('#selection-accept:not([disabled])').waitFor();
      await page.locator('#selection-cancel').click();
      assert.equal(accepts.length,0);assert.equal(conversation.active_run_id,'1');
      await select('1','重复句。[1.1]');
      await page.locator('[data-edit-action="rephrase"]').click();
      await page.locator('#selection-accept:not([disabled])').waitFor();
      const expected=Array.from(original).slice(0,Array.from('🙂重复句。\n第二段🙂').length).length;
      assert.equal(previews[1].selection.start,expected);
      assert.equal(previews[1].selection.text,'重复句。[1.1]');
      await page.locator('#selection-accept').click();
      await page.locator('[data-document-run-id="2"]').waitFor();
      assert.equal(runs['2'].result,'🙂重复句。\n第二段🙂新句。[1.1]结尾');
      await page.locator('[data-message-id="a2"] .document-menu summary').click();
      await page.getByRole('button',{name:'版本记录'}).click();
      await page.locator('#version-choice').selectOption('1');
      assert.equal(await page.locator('#version-text').textContent(),original);
      await page.locator('#version-restore').click();
      await page.locator('[data-document-run-id="3"]').waitFor();
      assert.equal(runs['3'].result,original);assert.equal(runs['3'].parent_run_id,'2');
      assert.equal(restores.length,1);assert.deepEqual(errors,[]);
      await ctx.close();console.log('PASS selection, cancel, accept, restore',width,touch?'touch':'mouse');
    }
  }finally{await browser.close();}
}
main().catch(e=>{console.error(e);process.exitCode=1;});
