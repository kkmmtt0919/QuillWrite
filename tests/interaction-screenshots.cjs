// Capture the acceptance views using only intercepted synthetic responses.
const fs=require('node:fs'),path=require('node:path'),assert=require('node:assert/strict');
const {install,chromium,origin,prose,selectSourceRange}=require('./interaction-fixture.cjs');
const output=path.join(__dirname,'..','docs','screenshots','interaction-polish');
const visualProse='清晨的山路上，薄雾慢慢散开。路旁的溪水绕过石头，带着一点凉意，轻轻流向山下。[1.1]\n\n'+
  '走到转弯处，远处的灯火仍然温暖。风吹过树梢，枝叶间透出细碎的光。\n\n'+
  '我停下来听了一会儿。山路安静，脚步也慢了下来。[W1]';
async function main(){
  fs.mkdirSync(output,{recursive:true});
  const browser=await chromium.launch({channel:'msedge',headless:true});
  try{
    for(const [width,height] of [[1440,900],[1024,768],[390,844]]){
      const ctx=await browser.newContext({viewport:{width,height},hasTouch:width===390});
      const fixture=await install(ctx,{visual:true}),page=await ctx.newPage(),errors=[];
      page.on('pageerror',e=>errors.push(e.message));
      await page.goto(origin);
      await page.locator('#topic').waitFor();
      await page.locator('.welcome-landscape').evaluate(img=>img.decode());
      await page.waitForTimeout(600);
      const shot=name=>page.screenshot({path:path.join(output,width+'-'+name+'.png'),animations:'disabled'});
      await shot('home');
      await page.locator('#topic').fill('写一篇山路清晨的随笔，语气安静一些。');
      await page.locator('#submit').click();
      await page.waitForFunction(()=>window.fixtureStreams.length===1);
      await page.evaluate(()=>{
        const stream=window.fixtureStreams[0];
        stream.send('stage','generating');
        stream.send('delta','清晨的山路上，薄雾慢慢散开。\n\n沿着溪边走去，远处的灯火仍然温暖。');
      });
      await page.locator('[data-streaming]').waitFor();
      await page.waitForFunction(()=>document.querySelector('[data-streaming]')?.textContent.includes('灯火仍然温暖。'));
      await shot('generating');
      const cid=Object.keys(fixture.conversations)[0];
      fixture.finish(cid,visualProse);
      const run=fixture.runs[fixture.conversations[cid].active_run_id];
      run.evidence=[{id:'1.1',name:'山路笔记',text:'溪边有一条山路。'}];
      run.research={status:'complete',sources:[{id:'W1',read_status:'read',title:'山路资料',url:'https://example.org/source'}]};
      await page.evaluate(()=>window.fixtureStreams[0].send('end','done'));
      const doc=page.locator('[data-document-run-id="'+run.id+'"]');await doc.waitFor();
      await page.locator('#chat-history').evaluate((el,mobile)=>{el.scrollTop=mobile?el.scrollHeight:0;},width===390);
      await shot('completed');
      if(width===1440){
        await selectSourceRange(page,run.id,visualProse,'薄雾慢慢散开。');
        await page.locator('[data-edit-action="polish"]').click();
        await page.locator('#selection-accept:not([disabled])').waitFor();
        await shot('selection-before');
        await page.locator('#selection-accept').click();
        await page.waitForFunction(()=>!document.querySelector('#selection-dialog').open);
        const edited=fixture.conversations[cid].active_run_id;
        await page.locator('[data-document-run-id="'+edited+'"]').waitFor();
        await page.locator('#chat-history').evaluate(el=>{el.scrollTop=0;});
        await page.screenshot({path:path.join(output,'1440-selection-after.png'),animations:'allow'});
      }
      assert.deepEqual(errors,[]);await ctx.close();
      console.log('CAPTURED',width+'x'+height);
    }
    for(const [width,height] of [[360,740],[430,932],[844,390]]){
      const ctx=await browser.newContext({viewport:{width,height},hasTouch:true});
      await install(ctx,{visual:true});const page=await ctx.newPage();await page.goto(origin);
      await page.locator('#topic').waitFor();
      assert.equal(await page.locator('#submit').isVisible(),true);
      assert.ok(await page.evaluate(()=>document.documentElement.scrollWidth<=innerWidth));
      assert.equal(await page.locator('#collapse-sidebar').getAttribute('aria-expanded'),'false');
      await page.locator('#collapse-sidebar').click();
      await page.locator('#nav-scrim').waitFor({state:'visible'});
      await page.locator('#collapse-sidebar').click();
      await page.emulateMedia({reducedMotion:'reduce'});
      assert.equal(await page.locator('.welcome-landscape').evaluate(el=>getComputedStyle(el).animationName),'none');
      await ctx.close();console.log('PASS viewport',width+'x'+height);
    }
  }finally{await browser.close();}
}
main().catch(e=>{console.error(e);process.exitCode=1;});
