const assert=require('node:assert/strict');
const {install,chromium,origin,prose,selectSourceRange}=require('./interaction-fixture.cjs');

async function openConversation(page,id){
  const row=page.locator('[data-conversation-id="'+id+'"] .session');
  await row.waitFor({state:'attached'});
  if(await page.locator('.app-shell').evaluate(el=>el.classList.contains('sidebar-collapsed')))
    await page.locator('#collapse-sidebar').click();
  await row.click();
  await page.waitForURL('**/?conversation='+id);
}
async function readingAnchor(page){
  return page.evaluate(()=>{
    const scroll=document.querySelector('#chat-history'),top=scroll.getBoundingClientRect().top;
    const node=Array.from(document.querySelector('#messages').children).find(n=>n.getBoundingClientRect().bottom>top);
    return {id:node?.dataset.messageId,offset:node?.getBoundingClientRect().top-top,top:scroll.scrollTop};
  });
}
async function main(){
  const browser=await chromium.launch({channel:'msedge',headless:true});
  try{
    const context=await browser.newContext({viewport:{width:1440,height:900},permissions:['clipboard-read','clipboard-write']});
    context.setDefaultTimeout(10000);
    const fixture=await install(context),page=await context.newPage(),errors=[];
    page.on('pageerror',e=>errors.push(e.message));
    await page.goto(origin);await openConversation(page,'A');
    await page.locator('[data-message-id="a1"]').waitFor();
    await page.locator('#chat-history').evaluate(el=>el.scrollTop=el.scrollHeight*.42);
    await page.waitForFunction(()=>!document.querySelector('#latest-reply').hidden);
    const draft='甲'.repeat(500);
    await page.locator('#topic').fill('需要保留的原文🙂');
    await page.locator('#pin-source').click();
    await page.locator('#topic').fill(draft);
    await page.locator('#materials').setInputFiles([
      {name:'甲.txt',mimeType:'text/plain',buffer:Buffer.from('甲资料')},
      {name:'乙.txt',mimeType:'text/plain',buffer:Buffer.from('乙资料')}
    ]);
    await page.locator('#edit-source').click();
    await page.locator('#topic').evaluate(el=>el.setSelectionRange(2,5,'forward'));
    const anchor=await readingAnchor(page);
    await openConversation(page,'B');await page.locator('[data-message-id="a2"]').waitFor();
    await page.locator('#topic').fill('乙对话的下一条');
    const gate=fixture.holdNext('A');
    await openConversation(page,'A');await gate.started;
    await openConversation(page,'B');await page.locator('[data-message-id="a2"]').waitFor();
    assert.equal(await page.locator('#topic').inputValue(),'乙对话的下一条');
    fixture.conversations.A.messages.push({id:'fresh',role:'user',content:'最新快照'});
    await openConversation(page,'A');await page.locator('[data-message-id="fresh"]').waitFor();
    gate.release();await page.waitForTimeout(150);
    assert.equal(await page.locator('[data-message-id="fresh"]').count(),1,'旧读取不能覆盖新快照');
    assert.equal(await page.locator('#topic').inputValue(),'需要保留的原文🙂');
    assert.deepEqual(await page.locator('#materials').evaluate(el=>Array.from(el.files,f=>f.name)),['甲.txt','乙.txt']);
    assert.deepEqual(await page.locator('#topic').evaluate(el=>[el.selectionStart,el.selectionEnd]),[2,5]);
    await page.locator('#edit-source').click();
    assert.equal(await page.locator('#topic').inputValue(),draft);
    const restored=await readingAnchor(page);
    assert.equal(restored.id,anchor.id,JSON.stringify({anchor,restored}));assert.ok(Math.abs(restored.offset-anchor.offset)<5,JSON.stringify({anchor,restored}));
    assert.equal(await page.locator('#latest-reply').isVisible(),true);
    await page.locator('#latest-reply').click();
    assert.equal(await page.locator('#latest-reply').isVisible(),false);
    fixture.failNextRun();await page.locator('#submit').click();
    await page.locator('#request-error').waitFor();
    assert.equal(await page.locator('#topic').inputValue(),draft);
    assert.equal(await page.locator('#materials').evaluate(el=>el.files.length),2);
    await page.locator('#submit').click();
    await page.waitForFunction(()=>window.fixtureStreams.length===1);
    assert.equal(fixture.posts.length,2);assert.equal(fixture.posts[0].client_message_id,fixture.posts[1].client_message_id);
    assert.equal(fixture.uploads.length,1,'重试复用已读取附件');
    assert.equal(await page.locator('#topic').inputValue(),'');
    fixture.finish('A','已完成的测试稿。');
    await page.evaluate(()=>window.fixtureStreams[0].send('end','done'));
    await page.locator('[data-document-run-id="r10"]').waitFor();
    fixture.failWeb(true);await page.locator('#toggle-web').click();
    await page.locator('#web-notice').filter({hasText:'已恢复'}).waitFor();
    assert.equal(await page.locator('#toggle-web').getAttribute('aria-pressed'),'false');
    const row=page.locator('[data-conversation-id="A"]');
    await row.locator('.conversation-more').click();await page.locator('#conversation-rename').click();
    const rename=row.locator('input');await rename.fill('新的名称');
    await rename.evaluate(el=>el.dispatchEvent(new KeyboardEvent('keydown',{key:'Enter',isComposing:true,bubbles:true})));
    assert.equal(await rename.isVisible(),true);
    await rename.press('Escape');assert.equal(await rename.count(),0);
    await row.locator('.conversation-more').click();await page.locator('#conversation-rename').click();
    await row.locator('input').fill('新的名称');await row.locator('input').press('Enter');
    await row.locator('.t').filter({hasText:'新的名称'}).waitFor();
    await openConversation(page,'B');await page.locator('[data-document-run-id="2"]').waitFor();
    await page.getByRole('button',{name:'改短一点'}).click();
    await page.locator('#replace-dialog').waitFor();await page.keyboard.press('Escape');
    assert.equal(await page.locator('#topic').inputValue(),'乙对话的下一条');
    await page.getByRole('button',{name:'改短一点'}).click();
    await page.locator('#replace-confirm').click();
    await page.locator('#draft-target').waitFor();
    const revision=await page.locator('#topic').inputValue();
    await openConversation(page,'A');await page.locator('[data-document-run-id="r10"]').waitFor();
    fixture.addDoc('B','changedB','更新后的稿件。','2');
    await openConversation(page,'B');await page.locator('[data-document-run-id="changedB"]').waitFor();
    assert.equal(await page.locator('#topic').inputValue(),revision);
    assert.equal(await page.locator('#submit').isDisabled(),true);
    assert.ok((await page.locator('#draft-target-label').textContent()).includes('版本已变化'));
    await page.locator('#clear-draft-target').click();
    assert.deepEqual(errors,[]);await context.close();
    console.log('PASS 草稿、附件、光标、同名切换、迟到读取、滚动、失败重试、联网回滚、行内重命名');

    for(const width of [1440,390]){
      const ctx=await browser.newContext({viewport:{width,height:width===390?844:900},hasTouch:width===390});
      ctx.setDefaultTimeout(10000);
      const f=await install(ctx),p=await ctx.newPage(),errs=[];p.on('pageerror',e=>errs.push(e.message));
      await p.goto(origin+'/?conversation=A');await p.locator('[data-document-run-id="1"]').waitFor();
      const entry=p.locator(width===390?'#mobile-references':'#expand-references');
      assert.equal(await entry.isVisible(),true);
      const ref=p.locator('[data-document-run-id="1"] .citation-ref');
      await ref.first().click();assert.equal(await p.locator('.citation-current').count(),1);
      if(width===390){
        await p.keyboard.press('Escape');
        assert.equal(await entry.evaluate(el=>el===document.activeElement),true);
      }
      await ref.last().click();assert.equal(await p.locator('.citation-current').count(),1);
      await p.locator('#reference-scrim').evaluate(el=>el.hidden); // Overlay state is also covered at 390.
      await p.keyboard.press('Escape');
      if(width===390)assert.equal(await entry.evaluate(el=>el===document.activeElement),true);
      if(width===1440){
        const across='沿着溪边走去，远处的灯火仍然温暖。[1.1]\n\n每一步';
        f.failPreview(true);
        await selectSourceRange(p,'1',prose,across);
        await p.locator('[data-edit-action="polish"]').click();
        await p.locator('#selection-error').filter({hasText:'生成建议失败'}).waitFor();
        assert.equal(f.previews.at(-1).selection.text,across);
        await p.locator('#selection-cancel').click();f.failPreview(false);
        const gate=f.holdPreview();
        await selectSourceRange(p,'1',prose,'重复句。');
        await p.locator('[data-edit-action="shorten"]').click();await gate.started;
        await p.locator('#selection-cancel').click();gate.release();
        await p.waitForTimeout(100);
        assert.equal(await p.locator('#selection-dialog').isVisible(),false);
        assert.equal(f.accepts.length,0);
      }
      const needle='重复句。春天已经到了。[W1]';
      await selectSourceRange(p,'1',prose,needle);
      await p.locator('[data-edit-action="polish"]').click();
      await p.locator('#selection-accept:not([disabled])').waitFor();
      assert.equal(f.previews.at(-1).selection.text,needle);
      await p.locator('#selection-cancel').click();assert.equal(f.accepts.length,0);
      await selectSourceRange(p,'1',prose,needle);
      await p.locator('[data-edit-action="rephrase"]').click();
      await p.locator('#selection-accept:not([disabled])').waitFor();
      f.failAccept(true);await p.locator('#selection-accept').click();
      await p.locator('#selection-error').filter({hasText:'保存失败'}).waitFor();
      f.failAccept(false);await p.locator('#selection-accept').click();
      const edited=()=>f.conversations.A.active_run_id;
      await p.waitForFunction(()=>!document.querySelector('#selection-dialog').open);
      const id=edited();await p.locator('[data-document-run-id="'+id+'"]').waitFor();
      assert.equal(f.runs[id].result,prose.slice(0,prose.lastIndexOf(needle))+'新的句子。');
      await p.getByRole('button',{name:'查看修改'}).last().click();
      await p.locator('#version-diff ins').waitFor();
      assert.ok((await p.locator('#version-diff del').textContent()).includes('重复句'));
      await p.locator('#version-close').click();
      await p.getByRole('button',{name:'撤销本次修改'}).click();
      await p.waitForFunction(()=>!document.querySelector('#selection-dialog').open);
      await p.getByRole('button',{name:'撤销本次修改'}).waitFor({state:'detached'});
      assert.equal(f.runs[edited()].result,prose);assert.equal(f.restores.length,1);
      if(width===390){
        await p.locator('#open-trends').click();
        await p.locator('#trend-dialog').waitFor();
        await p.keyboard.press('Escape');
        await p.locator('#trend-dialog').waitFor({state:'hidden'});
        await p.locator('#chat-page').waitFor();
        assert.equal(await p.locator('#mobile-references').isVisible(),true);
      }
      assert.deepEqual(errs,[]);await ctx.close();
      console.log('PASS 引用、选段失败重试、差异、撤销',width);
    }
    const refs=await browser.newContext({viewport:{width:1440,height:900}});
    const f=await install(refs),p=await refs.newPage();
    Object.assign(f.runs['2'],{evidence:[],research:undefined,outline:'第一部分\n第二部分',outline_version:1,status:'awaiting_outline_approval'});
    Object.assign(f.conversations.B.messages.at(-1),{kind:'outline',outline_version:1,content:'第一部分\n第二部分'});
    await p.goto(origin+'/?conversation=B');
    await p.getByRole('button',{name:'确认这版，生成正文'}).waitFor();
    assert.ok((await p.locator('#expand-references').textContent()).includes('提纲'));
    assert.equal(await p.locator('#expand-references').getAttribute('aria-expanded'),'false');
    await p.locator('#expand-references').click();
    await openConversation(p,'A');await p.locator('[data-document-run-id="1"]').waitFor();
    await openConversation(p,'B');await p.getByRole('button',{name:'确认这版，生成正文'}).waitFor();
    assert.equal(await p.locator('#expand-references').getAttribute('aria-expanded'),'true');
    await refs.close();console.log('PASS 仅提纲入口、确认操作与面板选择记忆');
    const longContext=await browser.newContext({viewport:{width:1440,height:900}});
    const longFixture=await install(longContext),longPage=await longContext.newPage();
    const paragraphs=Array.from({length:240},(_,i)=>'第 '+i+' 段，记录山路上的风景。');
    const before=paragraphs.join('\n\n');paragraphs[120]='这一段换成新的内容。';
    longFixture.addDoc('B','long1',before,'2');
    longFixture.addDoc('B','long2',paragraphs.join('\n\n'),'long1');
    longFixture.runs.long2.document_change={kind:'selection_edit',source_run_id:'long1'};
    longFixture.conversations.B.messages.at(-2).kind='action';
    await longPage.goto(origin+'/?conversation=B');
    await longPage.locator('[data-document-run-id="long2"]').waitFor();
    await longPage.getByRole('button',{name:'查看修改'}).last().click();
    await longPage.locator('#version-diff ins').waitFor();
    assert.ok((await longPage.locator('#version-diff ins').textContent()).includes('新的内容'));
    assert.ok((await longPage.locator('#version-diff del').textContent()).includes('第 120 段'));
    await longContext.close();console.log('PASS 长文段落差异的有界比较');
  }finally{await browser.close();}
}
main().catch(e=>{console.error(e);process.exitCode=1;});
