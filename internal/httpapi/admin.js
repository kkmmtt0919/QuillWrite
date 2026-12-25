'use strict';
const $ = id => document.getElementById(id);
const modules = [
  ['overview','数据概览','工作概览'], ['users','用户管理','用户运营'],
  ['members','会员管理','用户运营'], ['usage','用量统计','用户运营'],
  ['plans','套餐配置','商业配置'], ['feedback','用户反馈','系统管理'],
  ['audit','操作日志','系统管理']
];
const icons={
  overview:'M3 3h8v8H3z M13 3h8v5h-8z M13 10h8v11h-8z M3 13h8v8H3z',
  users:'M16 21v-2a4 4 0 0 0-4-4H8a4 4 0 0 0-4 4v2 M10 11a4 4 0 1 0 0-8 4 4 0 0 0 0 8z M20 21v-2a4 4 0 0 0-3-3.9 M16 3.1a4 4 0 0 1 0 7.8',
  members:'M12 3l8 4v5c0 5-4 8-8 9-4-1-8-4-8-9V7z M9 12l2 2 4-4',
  usage:'M4 20h16 M6 17v-6 M12 17V5 M18 17V9',
  plans:'M3 7l9-4 9 4-9 4z M3 12l9 4 9-4 M3 17l9 4 9-4',
  feedback:'M4 4h16v12H9l-5 4z M8 9h8 M8 12h5',
  audit:'M6 3h9l4 4v14H6z M14 3v5h5 M9 12h7 M9 16h7'
};
function makeIcon(id) {
  const ns='http://www.w3.org/2000/svg',svg=document.createElementNS(ns,'svg');
  svg.setAttribute('viewBox','0 0 24 24');svg.setAttribute('aria-hidden','true');
  const p=document.createElementNS(ns,'path');p.setAttribute('d',icons[id]);svg.append(p);return svg;
}
const labels = {
  guest:'游客',free:'免费版',pro:'翎书 Pro',admin:'管理员',user:'用户',registered:'注册用户',
  writing:'写作字数',research:'联网次数',pages:'文件页数',multi_files:'单次文件数',
  chars_per_page:'非分页每页字符',monthly_price:'月付价格（元）',year_price:'年付价格（元）',
  early_price:'早鸟年付价格（元）',early_enabled:'启用早鸟价',
  model_tokens:'模型 Token',model_tokens_unknown:'模型用量未知的调用',search:'搜索请求',ocr:'OCR 页数',
  issue:'问题反馈',suggestion:'功能建议',pending:'待处理',resolved:'已处理',
  active:'有效',expired:'已到期',revoked:'已撤销',scheduled:'未开始',
  grant:'开通或延长 Pro',revoke:'撤销 Pro',adjust:'补额度',freeze:'冻结或解冻',test:'测试权限',
  plan:'套餐变更',grant_admin:'授予管理员',feedback_status:'反馈状态变更',
  role:'身份',test_plan:'测试档',test_exempt:'测试免扣',frozen:'冻结',owner:'账号',
  first_seen:'首次访问',last_active:'最近活跃',starts:'开始时间',expires:'到期时间',
  adjustment:'补充额度',used:'已使用',reserved:'预留',name:'名称',
  settled:'已结算',recovered:'已恢复',recorded:'已记录'
};
const label = v => labels[v] || String(v ?? '—');
const num = v => Number(v || 0).toLocaleString('zh-CN');
const date = v => {
  if (!v) return '—';
  const d = new Date(typeof v === 'number' ? v * 1000 : v);
  return Number.isNaN(d.getTime()) ? '—' : new Intl.DateTimeFormat('zh-CN',{
    timeZone:'Asia/Shanghai',year:'numeric',month:'2-digit',day:'2-digit',hour:'2-digit',minute:'2-digit',hourCycle:'h23'
  }).format(d);
};
function day(v) {
  if (!v) return '';
  return new Intl.DateTimeFormat('en-CA',{timeZone:'Asia/Shanghai',year:'numeric',month:'2-digit',day:'2-digit'})
    .formatToParts(new Date(v * 1000)).reduce((a,p)=>(a[p.type]=p.value,a),{});
}
function isoDay(v) {
  const d=day(v); return d ? d.year+'-'+d.month+'-'+d.day : '';
}
function el(tag, text, cls) {
  const n=document.createElement(tag);
  if (text !== undefined && text !== null) n.textContent=String(text);
  if (cls) n.className=cls;
  return n;
}
function button(text, fn, cls) {
  const b=el('button',text,cls); b.type='button'; b.addEventListener('click',fn); return b;
}
function field(title, control) {
  control.setAttribute('aria-label',title);
  const l=el('label',null,'field'); l.append(el('span',title),control); return l;
}
function select(options, value) {
  const s=el('select');
  for (const [v,t] of options) {const o=el('option',t);o.value=v;s.append(o);}
  s.value=value ?? ''; return s;
}
function input(type, value, placeholder) {
  const i=el('input');i.type=type;i.value=value ?? '';if(placeholder)i.placeholder=placeholder;return i;
}
async function api(path, body, signal) {
  const opts={signal};
  if (body) {opts.method='POST';opts.headers={'Content-Type':'application/json'};opts.body=JSON.stringify(body);}
  const r=await fetch('/api/admin/'+path,opts);
  let data;
  try {data=await r.json();} catch {throw Error('服务器返回格式异常。');}
  if (!r.ok) throw Error(data.error || '请求失败，请重试。');
  return data;
}
let toastTimer;
function toast(message) {
  $('toast').textContent=message;clearTimeout(toastTimer);
  toastTimer=setTimeout(()=>$('toast').textContent='',3500);
}
const state = Object.fromEntries(modules.map(([id])=>[id,{page:1,size:20,scroll:0}]));
state.overview.days=7;
let current='', request=null, sequence=0, focusMain=false;
const mobile=matchMedia('(max-width:760px)');
let desktopCollapsed=false, mobileOpen=false;
function navState() {
  document.body.classList.toggle('nav-collapsed',desktopCollapsed);
  document.body.classList.toggle('mobile-nav-open',mobileOpen);
  $('nav-scrim').hidden=!mobileOpen || !mobile.matches;
  const expanded=mobile.matches ? mobileOpen : !desktopCollapsed;
  $('nav-toggle').setAttribute('aria-expanded',String(expanded));
  $('nav-toggle').setAttribute('aria-label',expanded?'收起导航':'打开导航');
}
function closeNav(restore) {
  if (!mobileOpen) return;
  mobileOpen=false;navState();if(restore)$('nav-toggle').focus();
}
$('nav-toggle').onclick=()=>{
  if(mobile.matches) {
    mobileOpen=!mobileOpen;navState();
    if(mobileOpen) $('nav-links').querySelector('[aria-current=page]')?.focus();
  } else {desktopCollapsed=!desktopCollapsed;navState();}
};
$('nav-scrim').onclick=()=>closeNav(true);
document.addEventListener('keydown',e=>{
  if(!mobileOpen)return;
  if(e.key==='Escape'){e.preventDefault();closeNav(true);}
  if(e.key==='Tab') {
    const links=[$('nav-toggle'),...$('nav-links').querySelectorAll('a')],i=links.indexOf(document.activeElement);
    if(e.shiftKey&&i<=0){e.preventDefault();links.at(-1).focus();}
    else if(e.shiftKey&&i===1){e.preventDefault();links[0].focus();}
    else if(!e.shiftKey&&i===0){e.preventDefault();links[1].focus();}
    else if(!e.shiftKey&&i===links.length-1){e.preventDefault();links[0].focus();}
  }
});
mobile.addEventListener('change',()=>{mobileOpen=false;navState();});
function buildNav() {
  const root=$('nav-links');let group='', box;
  for(const [id,title,g] of modules) {
    if(group!==g){group=g;box=el('div',null,'nav-group');box.append(el('div',g,'nav-label'));root.append(box);}
    const a=el('a',null,'nav-link');a.href='#'+id;a.dataset.module=id;
    const sym=el('span',null,'nav-symbol');sym.setAttribute('aria-hidden','true');sym.append(makeIcon(id));
    a.append(sym,el('span',title));a.onclick=()=>{
      if(!mobileOpen)return;
      if(location.hash===a.hash){closeNav(false);$('main').focus({preventScroll:true});return;}
      focusMain=true;closeNav(false);
    };box.append(a);
  }
}
function go(id, changes) {
  if(changes) Object.assign(state[id],changes);
  if(location.hash==='#'+id) load(false);
  else location.hash=id;
}
function navigate() {
  const id=location.hash.slice(1);
  const next=modules.some(m=>m[0]===id)?id:'overview';
  if(current)state[current].scroll=$('main').scrollTop;
  current=next;closeNav(false);
  for(const a of $('nav-links').querySelectorAll('a')) {
    if(a.dataset.module===current)a.setAttribute('aria-current','page');else a.removeAttribute('aria-current');
  }
  if(focusMain){$('main').focus({preventScroll:true});focusMain=false;}
  load(true);
}
function head(title, description) {
  const h=el('div',null,'page-head'), left=el('div');
  left.append(el('div','翎书 · 管理后台','eyebrow'),el('h1',title),el('p',description,'subtle'));
  h.append(left);return h;
}
function panel(title, action) {
  const p=el('section',null,'panel'), h=el('div',null,'panel-head');h.append(el('h2',title));
  if(action)h.append(action);p.append(h);return p;
}
function empty(text='暂无记录。') {return el('div',text,'empty');}
function loadError(root, err) {
  const box=el('div',null,'error');box.append(el('p',err.message||'加载失败。'),button('重试',()=>load(false)));
  root.replaceChildren(box);
}
const endpoints={users:'accounts',members:'memberships',usage:'usage',feedback:'feedback',audit:'audit'};
function params(s) {
  const p=new URLSearchParams();
  for(const k of ['page','size','q','plan','status','sort','owner','resource','kind','from','to','active','member_status']) {
    if(s[k]!==undefined&&s[k]!==''&&s[k]!==false) p.set(k,s[k]===true?'1':String(s[k]));
  }
  return p;
}
async function load(restore) {
  if(!current)return;
  if(request)request.abort();request=new AbortController();
  const signal=request.signal, seq=++sequence, id=current, root=$('page'), s=state[id];
  const scroll=restore?s.scroll:$('main').scrollTop;
  root.replaceChildren(el('div','正在加载…','loading'));
  try {
    if(id==='overview') {
      const data=await api('summary?days='+s.days,null,signal);
      if(seq!==sequence)return;renderOverview(root,data);
    } else if(id==='plans') {
      const data=await api('plans',null,signal);
      if(seq!==sequence)return;renderPlans(root,data);
    } else {
      const query=params(s).toString();
      const [data,costs]=await Promise.all([
        api(endpoints[id]+'?'+query,null,signal),
        id==='usage'?api('costs?'+query,null,signal):Promise.resolve(null)
      ]);
      if(seq!==sequence)return;
      if(data.total && data.page>Math.ceil(data.total/data.size)) {
        s.page=Math.ceil(data.total/data.size);return load(false);
      }
      renderList(root,id,data,costs);
    }
    $('main').scrollTop=scroll;
  } catch(e) {
    if(e.name!=='AbortError'&&seq===sequence)loadError(root,e);
  }
}
function costRows(costs) {
  const box=el('div');
  if(!costs?.length){box.append(empty('所选期间暂无成本记录。'));return box;}
  for(const c of costs) {
    const row=el('div',null,'cost-row');
    const amount=c.unknown ? (c.cost_microyuan==null?'金额未获取':'已知 ¥'+(c.cost_microyuan/1000000).toFixed(4)+'，另有金额未知') :
      c.cost_microyuan==null?'金额未获取':'¥'+(c.cost_microyuan/1000000).toFixed(4);
    row.append(el('span',label(c.category)+' · '+num(c.quantity)),el('strong',amount));box.append(row);
  }
  return box;
}
function statCard(title,value,caption,fn) {
  const b=button('',fn,'stat-card');b.append(el('span',title),el('strong',num(value)),el('small',caption));return b;
}
function renderOverview(root,d) {
  root.replaceChildren();
  const h=head('数据概览','查看用户增长、会员状态与资源消耗。'), seg=el('div',null,'segmented');
  for(const [days,title] of [[1,'今日'],[7,'近 7 天'],[30,'近 30 天']]) {
    const b=button(title,()=>{state.overview.days=days;load(false);});
    b.setAttribute('aria-pressed',String(state.overview.days===days));seg.append(b);
  }
  h.append(seg);root.append(h);
  const grid=el('div',null,'stat-grid');
  grid.append(
    statCard('注册用户',d.registered,'累计注册 · 期间新增 '+num(d.new_registered),()=>go('users',{page:1,plan:'registered',q:'',status:'',active:false})),
    statCard('活跃用户',d.active,'所选期间有访问记录',()=>go('users',{page:1,plan:'',q:'',status:'',active:true,from:isoDay(d.from),to:isoDay(d.to-1)})),
    statCard('有效 Pro',d.active_pro,'当前有效会员',()=>go('members',{page:1,q:'',status:'',member_status:'active'})),
    statCard('新增反馈',d.new_feedback,'所选期间收到',()=>go('feedback',{page:1,q:'',kind:'',status:'',from:isoDay(d.from),to:isoDay(d.to-1)}))
  );root.append(grid);
  if(d.unknown_registered || d.activity_start>d.from) {
    root.append(el('p',(d.unknown_registered?'有 '+num(d.unknown_registered)+' 个旧账号缺少注册时间，未计入新增趋势。 ':'')+
      (d.activity_start>d.from?'活跃记录从 '+date(d.activity_start)+' 开始，之前的数据缺失。':''),'subtle'));
  }
  const trend=panel('用户增长与资源趋势');
  const controls=el('div',null,'filter-row'), metric=select([['users','用户增长'],['writing','写作字数'],['research','联网次数'],['pages','文件页数'],['model_tokens','已知模型 Token']], 'users');
  controls.append(field('趋势指标',metric));trend.append(controls);
  const graph=el('div'), draw=()=>{
    graph.replaceChildren();const key=metric.value, rows=d.trend||[];
    const missingActivity=r=>r.day+86400<=d.activity_start;
    const values=rows.map(r=>key==='users'?[r.registered,missingActivity(r)?0:r.active]:key==='model_tokens'?
      [(r.costs||[]).filter(c=>c.category==='model_tokens').reduce((a,c)=>a+c.quantity,0),0]:[r.usage?.[key]||0,0]);
    const max=Math.max(1,...values.flat()), chart=el('div',null,'chart');
    rows.forEach((r,i)=>{
      const col=el('div',null,'bar-column');
      col.title=isoDay(r.day)+' · '+(key==='users'?'新增 '+num(values[i][0])+'，活跃 '+(missingActivity(r)?'记录缺失':num(values[i][1])):label(key)+' '+num(values[i][0]));
      for(const [j,v] of values[i].entries()) {
        if(j===1&&key!=='users')continue;
        const b=el('div',null,'bar'+(j?' secondary':''));b.style.height=(v/max*100)+'%';col.append(b);
      }
      chart.append(col);
    });
    chart.setAttribute('role','img');chart.setAttribute('aria-label','按日'+(key==='users'?'新增和活跃':label(key))+'趋势');
    const legend=el('div',null,'legend');legend.append(el('span',isoDay(rows[0]?.day)+' 至 '+isoDay(rows.at(-1)?.day)));
    if(key==='users'){const a=el('span'),b=el('span');a.append(el('i'),document.createTextNode('新增注册'));b.append(el('i',null,'gold'),document.createTextNode('活跃用户'));legend.append(a,b);}
    graph.append(chart,legend);
    if(key==='model_tokens') {
      const unknown=rows.reduce((n,r)=>n+(r.costs||[]).filter(c=>c.category==='model_tokens_unknown').reduce((a,c)=>a+c.quantity,0),0);
      if(unknown)graph.append(el('p','另有 '+num(unknown)+' 次调用未返回 Token 用量。','subtle'));
    }
    if(key!=='users')graph.append(el('p','趋势仅统计已记录的资源消耗。','subtle'));
    const table=el('details');table.append(el('summary','查看每日数据'));
    for(const [i,r] of rows.entries())table.append(el('p',isoDay(r.day)+' · '+(key==='users'?'新增 '+num(values[i][0])+'，活跃 '+(missingActivity(r)?'记录缺失':num(values[i][1])):label(key)+' '+num(values[i][0])),'summary-row'));
    graph.append(table);
  };
  metric.onchange=draw;draw();trend.append(graph);root.append(trend);
  const split=el('div',null,'split'), costs=panel('期间调用成本');costs.append(costRows(d.costs));split.append(costs);
  const recent=panel('最近反馈',button('查看全部',()=>go('feedback',{page:1,q:'',status:'',kind:'',from:'',to:''})));
  for(const f of d.recent_feedback||[])recent.append(el('p',label(f.kind)+' · '+(f.username||f.owner)+' · '+f.description,'summary-row'));
  if(!d.recent_feedback?.length)recent.append(empty());split.append(recent);root.append(split);
  const audit=panel('最近管理操作',button('查看全部',()=>go('audit',{page:1,from:'',to:''})));
  for(const a of d.recent_audit||[])audit.append(el('p',date(a.at)+' · '+label(a.action)+' · '+a.actor+' → '+a.target,'summary-row'));
  if(!d.recent_audit?.length)audit.append(empty());root.append(audit);
}
const descriptions={
  users:'搜索和管理账号，查看状态、会员与测试权限。',
  members:'查看当前有效会员及到期时间，开通、延长或撤销 Pro。',
  usage:'按账号和日期查询额度明细与调用成本。',
  plans:'维护现有套餐权益、价格和早鸟配置。',
  feedback:'查看用户反馈并记录处理状态。',
  audit:'查看管理员操作及变更前后的内容。'
};
function filterForm(id, s) {
  const form=el('form',null,'filter-row'), fields={};
  const add=(key,title,control)=>{fields[key]=control;form.append(field(title,control));};
  if(['users','members','usage','feedback'].includes(id)) {
    const q=input('search',s.q,'用户名或账号 ID');add('q','搜索',q);
  }
  if(id==='users') {
    add('plan','等级',select([['','全部等级'],['registered','注册用户'],['free','免费版'],['pro','翎书 Pro'],['guest','游客']],s.plan||''));
  }
  if(id==='users'||id==='members') {
    add('status','状态',select([['','全部状态'],['normal','正常'],['frozen','冻结']],s.status||''));
    add('sort','排序',select([['','最近活跃'],['name','用户名'],['newest','注册时间'],...(id==='members'?[['expiry','到期时间']]:[])],s.sort||''));
  }
  if(id==='members')add('member_status','会员状态',select([['','全部会员'],...['active','expired','revoked','scheduled'].map(k=>[k,label(k)])],s.member_status||''));
  if(id==='usage') {
    add('resource','资源',select([['','全部资源'],...['writing','research','pages','model_tokens','model_tokens_unknown','search','ocr'].map(k=>[k,label(k)])],s.resource||''));
    if(s.owner) {const owner=input('text',s.owner);add('owner','账号 ID',owner);}
  }
  if(id==='feedback') {
    add('kind','分类',select([['','全部分类'],['issue','问题反馈'],['suggestion','功能建议']],s.kind||''));
    add('status','处理状态',select([['','全部状态'],['pending','待处理'],['resolved','已处理']],s.status||''));
  }
  if(id==='usage'||id==='feedback'||id==='audit'||s.active) {
    add('from','开始日期',input('date',s.from));add('to','结束日期',input('date',s.to));
  }
  if(s.active) {
    const active=button('清除活跃筛选',()=>{s.active=false;s.from='';s.to='';s.page=1;load(false);});
    form.append(active);
  }
  const submit=el('button','查询','primary');submit.type='submit';form.append(submit);
  form.append(button('重置',()=>{
    for(const key of ['q','plan','status','sort','owner','resource','kind','from','to','active','member_status'])delete s[key];
    s.page=1;load(false);
  }));
  form.onsubmit=e=>{
    e.preventDefault();
    for(const [key,c] of Object.entries(fields))s[key]=c.value.trim();
    if(s.from&&s.to&&s.from>s.to){toast('开始日期不能晚于结束日期。');return;}
    s.page=1;load(false);
  };
  return form;
}
function cell(row, title, content) {
  const td=el('td');td.dataset.label=title;
  if(content instanceof Node)td.append(content);else td.textContent=String(content??'—');
  row.append(td);return td;
}
function tag(text,warn=false) {return el('span',text,'tag'+(warn?' warn':''));}
function identityCell(r) {
  const n=el('span');n.append(el('strong',r.username||'未关联账号'),el('small',r.owner));return n;
}
function renderList(root,id,data,costs) {
  const s=state[id], module=modules.find(m=>m[0]===id);
  root.replaceChildren(head(module[1],descriptions[id]));
  const box=el('section',null,'panel');box.append(filterForm(id,s));
  if(id==='usage'){const summary=panel('筛选期间成本');summary.append(costRows(costs));root.append(summary);}
  if(!data.items.length)box.append(empty());
  else {
    const heads=id==='users'||id==='members'?['账号','等级','状态','最近活跃',...(id==='members'?['会员状态','到期时间']:[]),'操作']:
      id==='usage'?['账号','资源','数量','成本','时间','类型']:
      id==='feedback'?['账号','分类','内容','状态','时间','操作']:['操作者','对象','动作','时间','变更'];
    const wrap=el('div',null,'table-wrap'),table=el('table'),thead=el('thead'),hr=el('tr'),tbody=el('tbody');
    for(const t of heads)hr.append(el('th',t));thead.append(hr);
    for(const r of data.items) {
      const tr=el('tr');
      if(id==='users'||id==='members') {
        cell(tr,'账号',identityCell(r));
        const plan=el('span');plan.append(tag(label(r.plan)));
        if(r.role==='admin')plan.append(document.createTextNode(' · 管理员'));
        if(r.test_plan)plan.append(el('small','测试：'+label(r.test_plan)+(r.test_exempt?' · 免扣':'')));
        cell(tr,'等级',plan);cell(tr,'状态',tag(r.frozen?'冻结':'正常',!!r.frozen));
        cell(tr,'最近活跃',date(r.last_active));
        if(id==='members'){cell(tr,'会员状态',tag(label(r.subscription_status),r.subscription_status!=='active'));cell(tr,'到期时间',date(r.expires));}
        const b=button('管理',()=>openUser(r.owner,b));b.dataset.owner=r.owner;cell(tr,'操作',b);
      } else if(id==='usage') {
        cell(tr,'账号',identityCell(r));cell(tr,'资源',label(r.resource));cell(tr,'数量',num(r.delivered??r.amount));
        cell(tr,'成本',r.kind==='cost'?(r.cost_microyuan==null?'金额未获取':'¥'+(r.cost_microyuan/1000000).toFixed(4)):'—');
        cell(tr,'时间',date(r.at));
        const kind=el('span',r.kind==='cost'?'成本记录':'额度记录');kind.append(el('small',label(r.state)));cell(tr,'类型',kind);
      } else if(id==='feedback') {
        cell(tr,'账号',identityCell(r));cell(tr,'分类',label(r.kind));
        const excerpt=el('span',r.description.length>75?r.description.slice(0,75)+'…':r.description);cell(tr,'内容',excerpt);
        cell(tr,'状态',tag(label(r.status),r.status==='pending'));cell(tr,'时间',date(r.created_at));
        const b=button('详情',()=>openFeedback(r,b));cell(tr,'操作',b);
      } else {
        cell(tr,'操作者',r.actor);cell(tr,'对象',r.target);cell(tr,'动作',label(r.action));cell(tr,'时间',date(r.at));
        const det=el('details'),sum=el('summary','查看差异');det.append(sum,renderDiff(r.before_value,r.after_value));cell(tr,'变更',det);
      }
      tbody.append(tr);
    }
    table.append(thead,tbody);wrap.append(table);box.append(wrap);
  }
  const pager=el('div',null,'pager'), actions=el('div',null,'actions');
  const pages=Math.max(1,Math.ceil(data.total/data.size));
  pager.append(el('span','共 '+num(data.total)+' 条 · 第 '+data.page+' / '+pages+' 页'));
  const move=p=>{s.page=p;$('main').scrollTop=0;load(false);};
  const prev=button('上一页',()=>move(data.page-1)),next=button('下一页',()=>move(data.page+1));
  prev.disabled=data.page<=1;next.disabled=data.page>=pages;
  const size=select([['20','20 条'],['50','50 条'],['100','100 条']],String(data.size));
  size.setAttribute('aria-label','每页条数');size.onchange=()=>{s.size=Number(size.value);move(1);};
  actions.append(size,prev,next);pager.append(actions);box.append(pager);root.append(box);
}
function parseValue(v) {
  if(typeof v!=='string')return v;
  try{return JSON.parse(v);}catch{return v;}
}
function readable(v,key='') {
  if(v===null||v===undefined)return '—';
  if(typeof v==='boolean')return v?'是':'否';
  if(typeof v==='number'&&['starts','expires','first_seen','last_active'].includes(key))return date(v);
  if(typeof v==='string')return label(v);
  if(typeof v==='object')return Object.entries(v).map(([k,x])=>label(k)+'：'+readable(x,k)).join('，');
  return num(v);
}
function renderDiff(before,after) {
  const box=el('div',null,'diff'), a=parseValue(before), b=parseValue(after);
  if(a&&b&&typeof a==='object'&&typeof b==='object') {
    const keys=new Set([...Object.keys(a),...Object.keys(b)]);
    for(const k of keys)if(JSON.stringify(a[k])!==JSON.stringify(b[k]))
      box.append(el('p',label(k)+'：'+readable(a[k],k)+' → '+readable(b[k],k)));
    if(!box.childNodes.length)box.append(el('p','无字段变化'));
  } else box.append(el('p',readable(a)+' → '+readable(b)));
  return box;
}
const detail=$('detail'), detailBody=$('detail-body'), confirmDialog=$('confirm');
let detailRequest=null, detailSequence=0, detailTrigger=null, saving=false, confirmation=null;
function confirmAction(title,message,danger=false) {
  if(confirmation)return Promise.resolve(false);
  $('confirm-title').textContent=title;$('confirm-text').textContent=message;
  $('confirm-ok').className=danger?'danger':'primary';
  return new Promise(resolve=>{
    confirmation=resolve;
    $('confirm-ok').onclick=()=>confirmDialog.close('yes');
    $('confirm-cancel').onclick=()=>confirmDialog.close('no');
    confirmDialog.returnValue='';confirmDialog.showModal();$('confirm-cancel').focus();
  });
}
confirmDialog.addEventListener('close',()=>{
  const resolve=confirmation;confirmation=null;if(resolve)resolve(confirmDialog.returnValue==='yes');
});
function showDetail(title,trigger) {
  detailTrigger=trigger;detailSequence++;
  if(detailRequest)detailRequest.abort();
  detailRequest=new AbortController();
  $('detail-title').textContent=title;detailBody.replaceChildren(el('div','正在加载…','loading'));
  if(!detail.open)detail.showModal();$('detail-close').focus();
  return [detailSequence,detailRequest.signal];
}
$('detail-close').onclick=()=>{if(!saving)detail.close();};
detail.addEventListener('cancel',e=>{if(saving)e.preventDefault();});
detail.addEventListener('close',()=>{
  if(detailRequest)detailRequest.abort();detailSequence++;
  const owner=detailTrigger?.dataset.owner;
  const target=detailTrigger?.isConnected?detailTrigger:owner?
    [...document.querySelectorAll('button[data-owner]')].find(b=>b.dataset.owner===owner):null;
  (target||$('main')).focus();detailTrigger=null;
});
async function openUser(id,trigger) {
  const [seq,signal]=showDetail('用户详情',trigger);
  try {
    const d=await api('accounts/'+encodeURIComponent(id),null,signal);
    if(seq!==detailSequence)return;renderUser(d,id);
  } catch(e) {
    if(e.name!=='AbortError'&&seq===detailSequence) {
      detailBody.replaceChildren(el('p',e.message,'error'),button('重试',()=>openUser(id,trigger)));
    }
  }
}
function section(title) {
  const n=el('section',null,'drawer-section');n.append(el('h3',title));return n;
}
function renderUser(d,id) {
  const u=d.user,a=d.access,m=d.membership;
  detailBody.replaceChildren();
  const info=section('账号信息');
  info.append(el('p',(u.username||'未关联账号')+' · '+u.owner),el('p','身份：'+label(m.plan)+(a.role==='admin'?' · 管理员':'')),
    el('p','状态：'+(a.frozen?'冻结':'正常')),el('p','到期日：'+date(m.expires)),el('p','最近活跃：'+date(a.last_active)));
  if(a.test_plan)info.append(el('p','测试：'+label(a.test_plan)+(a.test_exempt?' · 免扣':'') ));
  detailBody.append(info);
  const quotas=section('本周期额度');
  for(const k of ['writing','research','pages']) {
    const q=m.quotas?.[k];if(!q)continue;
    const n=el('div',null,'quota'),line=el('div',null,'quota-line'),bar=el('div',null,'progress'),fill=el('span');
    line.append(el('span',label(k)),el('span','剩余 '+num(q.remaining)+' / '+num(q.limit)));
    fill.style.width=(q.limit?Math.min(100,Math.max(0,q.remaining/q.limit*100)):0)+'%';
    bar.append(fill);n.append(line,bar);quotas.append(n);
  }
  quotas.append(button('查看用量明细',()=>{if(saving)return;detail.close();go('usage',{owner:id,q:'',page:1,from:'',to:'',resource:''});}));
  detailBody.append(quotas);
  const ops=section('账号操作'),form=el('form',null,'stack');
  const action=select([['grant','开通或延长 Pro'],['revoke','撤销 Pro'],['adjust','补额度'],
    ['freeze',a.frozen?'解冻账号':'冻结账号'],['test','设置测试权限']],'grant');
  const controls=el('div',null,'stack'),save=el('button','继续确认','primary');save.type='submit';
  let getFields=()=>({});
  function update() {
    controls.replaceChildren();save.className=['revoke','freeze'].includes(action.value)&&!(action.value==='freeze'&&a.frozen)?'danger':'primary';
    if(action.value==='grant') {
      const n=input('number',1);n.min=1;n.max=120;n.required=true;controls.append(field('延长月数',n));
      getFields=()=>({months:Number(n.value)});
    } else if(action.value==='adjust') {
      const resource=select(['writing','research','pages'].map(k=>[k,label(k)]),'writing'),n=input('number',1);
      n.min=1;n.max=100000000;n.required=true;controls.append(field('资源',resource),field('补充数量',n));
      getFields=()=>({resource:resource.value,amount:Number(n.value)});
    } else if(action.value==='test') {
      const p=select([['','无测试权限'],...['guest','free','pro'].map(k=>[k,label(k)])],a.test_plan||'');
      const exempt=input('checkbox');exempt.checked=!!a.test_exempt;
      controls.append(field('测试档',p),field('测试免扣',exempt));getFields=()=>({test_plan:p.value,test_exempt:!!p.value&&exempt.checked});
    } else {getFields=()=>action.value==='freeze'?{frozen:!a.frozen}:{};}
  }
  action.onchange=update;update();form.append(field('操作',action),controls,save);
  form.onsubmit=async e=>{
    e.preventDefault();if(saving)return;
    const payload={action:action.value,target:id,...getFields()};
    let change=label(payload.action);
    if(payload.action==='grant')change+=' '+payload.months+' 个月';
    if(payload.action==='adjust')change+=' · '+label(payload.resource)+' '+num(payload.amount);
    if(payload.action==='freeze')change=payload.frozen?'冻结账号':'解冻账号';
    if(payload.action==='test')change+=' · '+(payload.test_plan?label(payload.test_plan):'无')+' · '+(payload.test_exempt?'免扣':'正常扣减');
    const ok=await confirmAction('确认账号变更','账号：'+(u.username||id)+'\nID：'+id+'\n变更：'+change,
      payload.action==='revoke'||(payload.action==='freeze'&&payload.frozen));
    if(!ok||saving)return;
    saving=true;save.disabled=true;
    try {
      await api('change',payload);toast('账号变更已保存');
      await load(false);
      if(detail.open)await openUser(id,detailTrigger);
    } catch(err){toast(err.message);} finally {saving=false;save.disabled=false;}
  };
  ops.append(form);detailBody.append(ops);
}
function openFeedback(f,trigger) {
  showDetail('反馈详情',trigger);
  detailBody.replaceChildren();
  const s=section(label(f.kind));
  s.append(el('p',(f.username||'未关联账号')+' · '+f.owner),el('p',date(f.created_at)),
    el('p','状态：'+label(f.status)),el('p',f.description,'diff'));
  const next=f.status==='resolved'?'pending':'resolved';
  const b=button(next==='resolved'?'标记已处理':'恢复待处理',async()=>{
    if(saving)return;
    if(!await confirmAction('确认反馈状态','反馈：'+f.id+'\n状态：'+label(f.status)+' → '+label(next)))return;
    if(saving)return;saving=true;b.disabled=true;
    try {
      await api('feedback/'+encodeURIComponent(f.id)+'/status',{status:next});
      toast('反馈状态已保存');detail.close();await load(false);
    } catch(e){toast(e.message);} finally{saving=false;b.disabled=false;}
  },'primary');
  s.append(b);detailBody.append(s);
}
function renderPlans(root,plans) {
  root.replaceChildren(head('套餐配置',descriptions.plans));
  const grid=el('div',null,'plan-grid');
  for(const p of plans) {
    const box=panel(label(p.name)), form=el('form'), fields=el('div',null,'plan-fields'), controls={};
    for(const k of ['writing','research','pages','multi_files','chars_per_page','monthly_price','year_price','early_price','early_enabled']) {
      const i=input(k==='early_enabled'?'checkbox':'number',p[k]);
      if(k==='early_enabled')i.checked=!!p[k];else {i.min=['writing','chars_per_page'].includes(k)?1:0;i.required=true;i.step=1;}
      controls[k]=i;fields.append(field(label(k),i));
    }
    const save=el('button','保存套餐','primary');save.type='submit';form.append(fields,save);
    form.onsubmit=async e=>{
      e.preventDefault();if(saving)return;
      const plan={name:p.name};
      for(const [k,i] of Object.entries(controls))plan[k]=i.type==='checkbox'?i.checked:Number(i.value);
      const changes=Object.keys(controls).filter(k=>plan[k]!==p[k]).map(k=>label(k)+'：'+readable(p[k])+' → '+readable(plan[k]));
      if(!changes.length){toast('套餐内容没有变化。');return;}
      if(!await confirmAction('确认套餐变更',label(p.name)+'\n'+changes.join('\n')))return;
      if(saving)return;saving=true;save.disabled=true;
      try {await api('change',{action:'plan',plan});Object.assign(p,plan);toast('套餐已保存');}
      catch(err){toast(err.message);}finally{saving=false;save.disabled=false;}
    };
    box.append(form);grid.append(box);
  }
  root.append(grid);
}
buildNav();navState();
window.addEventListener('hashchange',navigate);
if(!location.hash || !modules.some(m=>m[0]===location.hash.slice(1)))history.replaceState(null,'','#overview');
navigate();
api('identity').then(u=>$('admin-identity').textContent='管理员 · '+u.username)
  .catch(()=>$('admin-identity').textContent='管理员身份未获取');
