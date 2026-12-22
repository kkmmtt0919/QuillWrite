// Check the help dialog's paper-colored scrollbar with synthetic responses.
const assert=require('node:assert/strict');
const {chromium,install,origin}=require('./interaction-fixture.cjs');

async function main(){
  const browser=await chromium.launch({channel:'msedge',headless:true,ignoreDefaultArgs:['--hide-scrollbars']});
  try{
    for(const [width,height] of [[1024,520],[390,650]]){
      const context=await browser.newContext({viewport:{width,height}});
      await install(context,{visual:true});
      const page=await context.newPage();
      await page.goto(origin+'/');
      if(!await page.locator('#account-trigger').isVisible())await page.locator('#collapse-sidebar').click();
      await page.locator('#account-trigger').click();
      await page.locator('#open-help').click();
      const dialog=page.locator('#help-dialog');
      const scroller=page.locator('#help-dialog-scroll');
      await dialog.waitFor();
      await dialog.evaluate(el=>Promise.all(el.getAnimations().map(animation=>animation.finished)));
      await page.mouse.move(0,0);
      const style=await scroller.evaluate(el=>{
        const bar=getComputedStyle(el,'::-webkit-scrollbar');
        const track=getComputedStyle(el,'::-webkit-scrollbar-track');
        const thumb=getComputedStyle(el,'::-webkit-scrollbar-thumb');
        return {overflow:el.scrollHeight>el.clientHeight,scrollbarSpace:el.offsetWidth-el.clientWidth,barWidth:bar.width,
          track:track.backgroundColor,thumb:thumb.backgroundColor,
          thumbRadius:thumb.borderRadius,dialogRadius:getComputedStyle(el.parentElement).borderRadius,
          inset:el.getBoundingClientRect().right<el.parentElement.getBoundingClientRect().right};
      });
      assert.equal(style.overflow,true);
      assert.equal(style.scrollbarSpace,14);
      assert.equal(style.inset,true);
      assert.equal(style.barWidth,'14px');
      assert.equal(style.track,'rgba(0, 0, 0, 0)');
      assert.equal(style.thumb,'rgb(220, 207, 182)');
      assert.equal(style.thumbRadius,'999px');
      assert.notEqual(style.dialogRadius,'0px');
      if(process.argv[2]&&width===1024)await page.screenshot({path:process.argv[2]});
      const box=await scroller.boundingBox();
      await page.mouse.move(box.x+box.width-7,box.y+30);
      await page.mouse.down();
      await page.mouse.move(box.x+box.width-7,box.y+90,{steps:8});
      await page.mouse.up();
      assert.ok(await scroller.evaluate(el=>el.scrollTop>0));
      await scroller.evaluate(el=>el.scrollTop=el.scrollHeight);
      assert.ok(await scroller.evaluate(el=>el.scrollTop>0));
      await page.locator('#help-feedback-tab').click();
      await page.locator('#help-guide-tab').click();
      await page.locator('#close-help').click();
      assert.equal(await dialog.isVisible(),false);
      await context.close();
      console.log(`dialog scrollbar ${width}x${height} passed`);
    }
  }finally{await browser.close();}
}
main().catch(error=>{console.error(error);process.exitCode=1;});
