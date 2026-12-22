// Real local accounts and UI, with a delayed parse response and no external API calls.
const fs=require('node:fs'),path=require('node:path'),os=require('node:os'),net=require('node:net');
const {spawn,execFileSync}=require('node:child_process'),assert=require('node:assert/strict');
const runtime=path.join(process.env.USERPROFILE||'','.cache/codex-runtimes/codex-primary-runtime/dependencies/node/node_modules/playwright');
const {chromium}=require(fs.existsSync(runtime)?runtime:'playwright');
const root=path.resolve(__dirname,'..'),sleep=ms=>new Promise(r=>setTimeout(r,ms));

async function main(){
  const temp=fs.mkdtempSync(path.join(os.tmpdir(),'quillwrite-accounts-'));
  let server,browser,release;
  try{
    const exe=path.join(temp,'server.exe');
    execFileSync(path.join(process.env.GOROOT,'bin','go.exe'),['build','-o',exe,'.'],{cwd:root,windowsHide:true,stdio:'pipe'});
    for(const file of ['index.html','favicon.png','favicon.svg'])fs.copyFileSync(path.join(root,file),path.join(temp,file));
    fs.mkdirSync(path.join(temp,'assets'));
    fs.copyFileSync(path.join(root,'assets','landscape.png'),path.join(temp,'assets','landscape.png'));
    const port=await new Promise((resolve,reject)=>{const s=net.createServer();s.on('error',reject);s.listen(0,'127.0.0.1',()=>{const p=s.address().port;s.close(()=>resolve(p));});});
    const url='http://127.0.0.1:'+port;
    server=spawn(exe,[],{cwd:temp,env:{...process.env,WORKBENCH_ADDR:'127.0.0.1:'+port,WORKBENCH_DB:path.join(temp,'test.db')},windowsHide:true,stdio:'ignore'});
    let ready=false;
    for(let i=0;i<120;i++){try{if((await fetch(url+'/health')).ok){ready=true;break;}}catch{}await sleep(250);}
    assert.ok(ready,'local server did not start');
    for(const username of ['fixtureAlice','fixtureBob']){
      const r=await fetch(url+'/api/auth/register',{method:'POST',headers:{'Content-Type':'application/json'},body:JSON.stringify({username,password:'fixture-password-123'})});
      assert.ok(r.ok,'fixture account creation failed');
    }
    browser=await chromium.launch({channel:'msedge',headless:true});
    const page=await browser.newPage();
    let posts=0;
    page.on('request',r=>{if(new URL(r.url()).pathname==='/api/runs'&&r.method()==='POST')posts++;});
    await page.goto(url);await page.locator('#auth-username').waitFor();
    const auth=async (name,action)=>{
      await page.locator('#auth-username').fill(name);await page.locator('#auth-password').fill('fixture-password-123');
      await page.locator('#auth-form button[value="'+action+'"]').click();
      await page.locator('#topic').waitFor();
      await page.waitForFunction(n=>document.querySelector('#account-name').textContent===n,name.toLowerCase());
    };
    const switchAccount=async()=>{await page.locator('#account-trigger').click();await page.locator('#account-open').click();};
    const paste=async()=>{
      await page.locator('#topic').evaluate(el=>{
        const dt=new DataTransfer();dt.items.add(new File([new Uint8Array([1,2,3])],'image.png',{type:'image/png'}));
        el.dispatchEvent(new ClipboardEvent('paste',{clipboardData:dt,bubbles:true,cancelable:true}));
      });
      assert.equal(await page.locator('#selected-materials .material-chip').count(),1);
    };
    await auth('fixtureAlice','login');
    await page.locator('#topic').fill('Alice 的草稿');await paste();
    await page.route('**/api/materials/parse?**',async route=>{
      await new Promise(r=>release=r);
      try{await route.fulfill({json:{materials:[{id:'late',name:'截图-001.png',characters:1}]}});}catch{}
    });
    const reading=page.waitForRequest(r=>new URL(r.url()).pathname==='/api/materials/parse');
    await page.locator('#submit').click();await reading;await page.locator('#stop-generation').click();
    await switchAccount();await auth('fixtureBob','login');
    await page.locator('#topic').fill('Bob 的新草稿');if(release)release();
    await page.waitForTimeout(300);
    assert.equal(await page.locator('#topic').inputValue(),'Bob 的新草稿');
    assert.equal(await page.locator('#selected-materials .material-chip').count(),0);
    assert.equal(posts,0,'late parse must not start writing');
    console.log('PASS real account switch, stop, late parse isolation and draft preservation');
  }finally{
    if(release)release();if(browser)await browser.close();
    if(server){server.kill();await new Promise(r=>{if(server.exitCode!==null)r();else{server.once('exit',r);setTimeout(r,3000);}});}
    const resolved=path.resolve(temp),base=path.resolve(os.tmpdir());
    if(path.dirname(resolved)===base&&path.basename(resolved).startsWith('quillwrite-accounts-'))fs.rmSync(resolved,{recursive:true,force:true});
  }
}
main().catch(e=>{console.error(e);process.exitCode=1;});
