// Opt-in end-to-end test. Uses a temporary account/database and synthetic files.
const fs=require('node:fs'),path=require('node:path'),os=require('node:os'),net=require('node:net');
const {spawn,execFileSync}=require('node:child_process'),assert=require('node:assert/strict');
const runtime=path.join(process.env.USERPROFILE||'','.cache/codex-runtimes/codex-primary-runtime/dependencies/node/node_modules/playwright');
const {chromium}=require(fs.existsSync(runtime)?runtime:'playwright');
const root=path.resolve(__dirname,'..'),fixtures=path.join(__dirname,'fixtures','attachments');
const sleep=ms=>new Promise(r=>setTimeout(r,ms));

async function main(){
  if(process.env.QUILLWRITE_LIVE_BROWSER!=='1'){console.log('SKIP live browser test');return;}
  const env={...process.env};
  const config=fs.existsSync(path.join(root,'.env'))?fs.readFileSync(path.join(root,'.env'),'utf8'):'';
  for(const key of ['MOONSHOT_API_KEY','DEEPSEEK_API_KEY']){
    if(!env[key]){
      const line=config.split(/\r?\n/).find(s=>s.trimStart().startsWith(key+'='));
      if(line)env[key]=line.trim().slice(key.length+1).trim().replace(/^["']|["']$/g,'');
    }
    if(!env[key])throw Error('Missing '+key);
  }
  const temp=fs.mkdtempSync(path.join(os.tmpdir(),'quillwrite-phase1-'));
  let server,browser;
  try{
    const exe=path.join(temp,'server.exe');
    execFileSync(path.join(env.GOROOT,'bin','go.exe'),['build','-o',exe,'.'],{cwd:root,env,windowsHide:true,stdio:'pipe'});
    for(const file of ['index.html','favicon.png','favicon.svg'])fs.copyFileSync(path.join(root,file),path.join(temp,file));
    fs.mkdirSync(path.join(temp,'assets'));
    fs.copyFileSync(path.join(root,'assets','landscape.png'),path.join(temp,'assets','landscape.png'));
    const port=await new Promise((resolve,reject)=>{const s=net.createServer();s.on('error',reject);s.listen(0,'127.0.0.1',()=>{const p=s.address().port;s.close(()=>resolve(p));});});
    const url='http://127.0.0.1:'+port;
    server=spawn(exe,[],{cwd:temp,env:{...env,WORKBENCH_ADDR:'127.0.0.1:'+port,WORKBENCH_DB:path.join(temp,'test.db')},windowsHide:true,stdio:'ignore'});
    let ready=false;
    for(let i=0;i<120;i++){try{if((await fetch(url+'/health')).ok){ready=true;break;}}catch{}await sleep(250);}
    assert.ok(ready,'isolated server failed to start');
    browser=await chromium.launch({channel:'msedge',headless:true});
    const ctx=await browser.newContext({permissions:['clipboard-read','clipboard-write'],viewport:{width:1440,height:900}});
    const page=await ctx.newPage();
    await page.goto(url);await page.locator('#guest-enter').click();await page.locator('#topic').waitFor();
    await page.locator('#topic').fill('综合这些材料，直接写一段汇报稿。');
    await page.locator('#materials').setInputFiles([path.join(fixtures,'plan.pptx'),path.join(fixtures,'sales.xlsx')]);
    const png=fs.readFileSync(path.join(fixtures,'notes.png')).toString('base64');
    await page.evaluate(async b64=>{
      const bytes=Uint8Array.from(atob(b64),c=>c.charCodeAt(0));
      await navigator.clipboard.write([new ClipboardItem({'image/png':new Blob([bytes],{type:'image/png'})})]);
    },png);
    await page.locator('#topic').focus();await page.keyboard.press('Control+V');
    await page.waitForFunction(()=>document.querySelectorAll('#selected-materials .material-chip').length===3);
    const accepted=page.waitForResponse(r=>new URL(r.url()).pathname==='/api/runs'&&r.request().method()==='POST',{timeout:180000});
    const start=Date.now();await page.locator('#submit').click();const response=await accepted;
    assert.equal(response.status(),202);const receipt=await response.json();
    let run;
    for(let i=0;i<480;i++){
      const r=await ctx.request.get(url+'/api/runs/'+receipt.run_id);run=await r.json();
      if(run.status==='completed'||run.status==='failed'||run.status==='awaiting_outline_approval')break;
      await sleep(500);
    }
    assert.equal(run.status,'completed',run.result);
    for(const fact of ['下月','12.5','试点','推广'])assert.ok(run.result.includes(fact),'missing '+fact);
    await page.waitForFunction(()=>document.querySelector('#messages').textContent.includes('12.5'),null,{timeout:30000});
    console.log('PASS real browser PPTX + XLSX + Ctrl+V PNG',Date.now()-start+'ms');
    console.log(run.result);
  }finally{
    if(browser)await browser.close();
    if(server){server.kill();await new Promise(r=>{if(server.exitCode!==null)r();else{server.once('exit',r);setTimeout(r,3000);}});}
    const resolved=path.resolve(temp),base=path.resolve(os.tmpdir());
    if(path.dirname(resolved)===base&&path.basename(resolved).startsWith('quillwrite-phase1-'))fs.rmSync(resolved,{recursive:true,force:true});
  }
}
main().catch(e=>{console.error(e);process.exitCode=1;});
