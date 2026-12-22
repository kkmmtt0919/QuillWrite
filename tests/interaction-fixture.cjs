// Synthetic browser fixture. Every request is intercepted; no real account or model is used.
const fs=require('node:fs'),path=require('node:path');
const root=path.join(__dirname,'..'),origin='http://quillwrite.test';
const html=fs.readFileSync(path.join(root,'index.html'),'utf8');
const runtime=path.join(process.env.USERPROFILE||'','.cache/codex-runtimes/codex-primary-runtime/dependencies/node/node_modules/playwright');
const {chromium}=require(fs.existsSync(runtime)?runtime:'playwright');
const prose='清晨的山路上，薄雾慢慢散开。🙂重复句。\n\n沿着溪边走去，远处的灯火仍然温暖。[1.1]\n\n'+
  '每一步都值得慢慢记录，留下一段安静的时光。'.repeat(8)+'\n\n🙂重复句。春天已经到了。[W1]';
const copy=x=>JSON.parse(JSON.stringify(x));
async function install(context,{visual=false}={}){
  const conversations={},runs={},posts=[],uploads=[],previews=[],accepts=[],restores=[],gates=new Map();
  let next=10,web={enabled:false,available:true},webFailure=false,previewFailure=false,acceptFailure=false,runsFailure=false,previewGate=null;
  const sources=[{id:'W1',read_status:'read',title:'山路资料',domain:'example.org',url:'https://example.org/source'}];
  function addDoc(cid,id,text=prose,parent=null){
    const c=conversations[cid],version=parent?(runs[parent].document_version||1)+1:1,reply='a'+id;
    runs[id]={id,task_id:'task-'+cid,intent:'create',status:'completed',document_version:version,
      reply_message_id:reply,result:text,parent_run_id:parent||undefined,
      evidence:[{id:'1.1',name:'山路笔记',text:'溪边有一条山路。'}],research:{status:'complete',sources}};
    c.messages.push({id:'u'+id,role:'user',content:'写一篇山路随笔',run_id:id},
      {id:reply,role:'assistant',kind:'reply',content:text,run_id:id});
    c.active_run_id=id;return id;
  }
  for(const id of (visual?[]:['A','B'])){
    conversations[id]={id,title:'同名对话',messages:[],memory:{enabled:true,recent_turns:6}};
  }
  if(!visual){
    addDoc('A','1');
    for(let i=0;i<24;i++){
      const id='h'+i,content='阅读位置测试。山间有风，纸上有光。'.repeat(18);
      conversations.A.messages.unshift({id:'hu'+i,role:'user',content:'继续记录 '+i,run_id:id},
        {id:'ha'+i,role:'assistant',kind:'reply',content,run_id:id});
      runs[id]={id,intent:'chat',status:'completed',result:content};
    }
    addDoc('B','2','另一篇稿件。');
  }
  function holdNext(id){
    let start,release;const started=new Promise(r=>start=r),wait=new Promise(r=>release=r);
    gates.set(id,{start,wait});return {started,release};
  }
  await context.addInitScript(()=>{
    window.fixtureStreams=[];
    window.EventSource=class extends EventTarget{
      constructor(url){super();this.url=url;window.fixtureStreams.push(this);queueMicrotask(()=>this.onopen?.());}
      close(){this.closed=true;}
      send(type,data){this.dispatchEvent(new MessageEvent(type,{data:JSON.stringify(data)}));}
    };
  });
  await context.route('**/*',async route=>{
    const req=route.request(),url=new URL(req.url()),p=url.pathname,method=req.method();
    const json=(data,status=200)=>route.fulfill({status,json:data});
    if(url.origin!==origin)return route.abort();
    if(p==='/')return route.fulfill({contentType:'text/html; charset=utf-8',body:html});
    if(p==='/assets/landscape.png')return route.fulfill({path:path.join(root,'assets','landscape.png'),contentType:'image/png'});
    if(p==='/api/auth/session')return json({user:{id:'fixture',username:'测试用户',role:'user'}});
    if(p==='/api/preferences')return json({font_size:18,send_key:'ctrl_enter',context_enabled:true,recent_turns:6});
    if(p==='/api/web/settings'){
      if(method==='PUT'){if(webFailure)return json({},503);web={...web,...req.postDataJSON()};}
      return json(web);
    }
    if(p==='/api/conversations'){
      if(method==='POST'){
        const id='C'+next++;conversations[id]={id,title:'新对话',messages:[],memory:{enabled:true,recent_turns:6}};
        return json(conversations[id],201);
      }
      return json(Object.values(conversations).map(({id,title})=>({id,title})));
    }
    const conversationMatch=p.match(/^\/api\/conversations\/([^/]+)$/);
    if(conversationMatch){
      const id=conversationMatch[1],c=conversations[id];if(!c)return json({},404);
      if(method==='PATCH'){c.title=req.postDataJSON().title;return json(c);}
      const snapshot=copy({conversation:c,runs});
      const gate=gates.get(id);if(gate){gates.delete(id);gate.start();await gate.wait;}
      return json(snapshot);
    }
    if(p.startsWith('/api/conversations/')&&p.includes('/messages/'))return json({},404);
    if(p==='/api/materials/parse'){
      uploads.push(req.postDataBuffer()?.length||0);
      return json({materials:[{id:'file-'+uploads.length,name:'附件',characters:4}]});
    }
    if(p==='/api/runs'&&method==='POST'){
      const input=req.postDataJSON(),c=conversations[input.conversation_id];posts.push(input);
      if(runsFailure){runsFailure=false;return json({},422);}
      if(visual)c.title='山路清晨随笔';
      const id='r'+next++,reply='a'+id,user='u'+id;
      runs[id]={id,intent:'create',status:'running',writing_mode:'direct',reply_message_id:reply};
      c.messages.push({id:user,role:'user',content:input.topic,client_id:input.client_message_id,run_id:id},
        {id:reply,role:'assistant',kind:'pending',run_id:id});
      return json({run_id:id,message_id:user,reply_message_id:reply},202);
    }
    const edit=p.match(/^\/api\/conversations\/([^/]+)\/document-edits\/(preview|accept|restore)$/);
    if(edit){
      const [,cid,action]=edit,input=req.postDataJSON(),c=conversations[cid];
      if(action==='preview'){
        previews.push(input);
        if(previewGate){const gate=previewGate;previewGate=null;gate.start();await gate.wait;}
        if(previewFailure)return json({},500);
        try{return await json({preview_id:'preview-'+previews.length,replacement:'新的句子。'});}catch{return;}
      }
      if(action==='accept'){
        accepts.push(input);if(acceptFailure)return json({},503);
        const preview=previews[Number(input.preview_id.split('-')[1])-1],base=runs[preview.base_run_id];
        if(c.active_run_id!==base.id)return json({},409);
        const chars=Array.from(base.result),s=preview.selection;
        const id=addDoc(cid,'e'+next++,chars.slice(0,s.start).join('')+'新的句子。'+chars.slice(s.end).join(''),base.id);
        runs[id].document_change={kind:'selection_edit',source_run_id:base.id};
        c.messages.at(-2).kind='action';
        return json({run_id:id,document_version:runs[id].document_version});
      }
      restores.push(input);const base=runs[input.base_run_id];
      if(c.active_run_id!==base.id||base.document_version!==input.document_version)return json({},409);
      const id=addDoc(cid,'e'+next++,runs[input.source_run_id].result,base.id);
      runs[id].document_change={kind:'restore',source_run_id:input.source_run_id};
      c.messages.at(-2).kind='action';
      return json({run_id:id,document_version:runs[id].document_version});
    }
    return json({},404);
  });
  function finish(cid,text=prose){
    const c=conversations[cid],message=c.messages.at(-1),run=runs[message.run_id];
    Object.assign(message,{kind:'reply',content:text});
    Object.assign(run,{status:'completed',result:text,document_version:1});
    c.active_run_id=run.id;
  }
  return {conversations,runs,posts,uploads,previews,accepts,restores,holdNext,addDoc,finish,
    failWeb:value=>webFailure=value,failPreview:value=>previewFailure=value,failAccept:value=>acceptFailure=value,
    failNextRun:()=>runsFailure=true,holdPreview:()=>{
      let start,release;const started=new Promise(r=>start=r),wait=new Promise(r=>release=r);
      previewGate={start,wait};return {started,release};
    }};
}
async function selectSourceRange(page,runID,source,needle){
  const body=page.locator('[data-document-run-id="'+runID+'"]');
  await body.scrollIntoViewIfNeeded();
  await page.evaluate(({runID,source,needle})=>{
    const body=document.querySelector('[data-document-run-id="'+runID+'"]'),start=source.lastIndexOf(needle),parts=[];
    if(start<0)throw Error('missing source text');
    function visit(node){
      if(node.nodeType===Node.TEXT_NODE)parts.push({node,length:node.length});
      else if(node.matches?.('.citation-ref'))parts.push({node,length:node.dataset.citationId.length+2,link:true});
      else for(const child of node.childNodes)visit(child);
    }
    visit(body);
    function locate(offset){
      for(const part of parts){
        if(offset<=part.length){
          if(!part.link)return [part.node,offset];
          const parent=part.node.parentNode,index=Array.prototype.indexOf.call(parent.childNodes,part.node);
          if(offset===0)return [parent,index];
          if(offset===part.length)return [parent,index+1];
          throw Error('partial citation');
        }
        offset-=part.length;
      }
      throw Error('source offset');
    }
    const [a,x]=locate(start),[b,y]=locate(start+needle.length),range=document.createRange();
    range.setStart(a,x);range.setEnd(b,y);
    const selection=getSelection();selection.removeAllRanges();selection.addRange(range);
  },{runID,source,needle});
  await page.locator('#selection-toolbar').waitFor({state:'visible'});
}
module.exports={install,chromium,origin,prose,selectSourceRange};
