'use strict'
const $ = id=>document.getElementById(id)
const paths={
 terminal:'M5 7l5 5-5 5m7 0h6',copy:'M9 9h11v12H9z M15 6V3H4v12h2', lock:'M5 10h14v11H5z M8 10V7a4 4 0 118 0v3m-4 4v3',
 settings:'M9 4l1-2h4l1 2 2 1 2-.1 2 3.5-1.5 2v3l1.5 2-2 3.5-2-.1-2 1-1 2h-4l-1-2-2-1-2 .1-2-3.5 1.5-2v-3L3 8.4l2-3.5L7 5z M15 12a3 3 0 11-6 0 3 3 0 016 0',
 external:'M6 18L18 6M7 6h11v11', right:'M10 6l6 6-6 6',stop:'M8 6v12M16 6v12',start:'M6 4l13 8-13 8z',
 arrows:'M4 8h16l-4-4M20 16H4l4 4',box:'M12 2L3 7v10l9 5 9-5V7z M3 7l9 5 9-5M12 12v10M7 5l9 5',
 check:'M21 12a9 9 0 11-18 0 9 9 0 0118 0M8 12l3 3 5-6',time:'M21 12a9 9 0 11-18 0 9 9 0 0118 0M12 7v5l3 2',
 add:'M12 4v16M4 12h16',trash:'M3 6h18M9 6V3h6v3M6 6l1 15h10l1-15M10 10v7M14 10v7',
 refresh:'M20 11a8 8 0 10-2 7 M20 5v6h-6',x:'M6 6l12 12M6 18L18 6',
 inbox:'M3 14L6 5h12l3 9v5H3zM3 14h6l1 2h4l1-2h6',
 input:'M12 3v12m-5-5 5 5 5-5M4 16v4h16v-4',output:'M12 15V3m-5 5 5-5 5 5M4 16v4h16v-4',
 cache:'M21 12a9 9 0 11-9-9m0 4a5 5 0 105 5m-5 0 8-8m-4 0v4h4',
 back:'M20 12H4m6-6-6 6 6 6'
}
const icon=name=>`<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="${name==='terminal'?2.2:1.7}" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d="${paths[name]}"/></svg>`
document.querySelectorAll('[data-icon]').forEach(el=>el.innerHTML=icon(el.dataset.icon))
const esc=value=>String(value??'').replace(/[&<>"']/g,c=>({'&':'&amp;','<':'&lt;','>':'&gt;','"':'&quot;',"'":'&#39;'}[c]))
const api=()=>window.go.main.App
const number=n=>Number(n).toLocaleString('zh-CN')
const time=s=>new Date(s*1000).toLocaleTimeString('zh-CN',{hour:'2-digit',minute:'2-digit',hour12:false})
const busy=new Set()
let state,selected=0,toastTimer,requestNumber=0,submitAction
function toast(text){
 clearTimeout(toastTimer)
 $('toast').textContent=String(text)
 $('toast').hidden=false
 toastTimer=setTimeout(()=>$('toast').hidden=true,3600)
}
function tab(name,keyID){
 for(const id of ['home','logs','keys','usage'])$(id).hidden=id!==name
 document.querySelectorAll('.tabs button').forEach(e=>e.classList.toggle('current',e.dataset.tab===name))
 if(name==='usage')usagePage.open(keyID)
 if(name==='logs'){$('logFilter').value='';renderHistory()}
 window.scrollTo(0,0)
}
function modal(title,content,action,label='确认',danger=false){
 $('dialogTitle').textContent=title
 $('content').innerHTML=content
 $('modalError').hidden=true
 $('submit').textContent=label
 $('submit').classList.toggle('danger',danger)
 $('cancel').hidden=!action
 submitAction=action
 if(!$('modal').open)$('modal').showModal()
 $('content').querySelector('input')?.focus()
}
$('close').onclick=$('cancel').onclick=()=>$('modal').close()
$('form').onsubmit=async e=>{
 e.preventDefault()
 const action=submitAction
 $('submit').disabled=true
 try{
  if(action)await action()
  if(submitAction===action)$('modal').close()
  await sync()
 }catch(err){
  $('modalError').textContent=String(err)
  $('modalError').hidden=false
 }finally{$('submit').disabled=false}
}
function confirmAction(title,desc,action,label){
 modal(title,`<p>${esc(desc)}</p>`,action,label,true)
}
function table(head,rows,empty){
 return `<table><thead><tr>${head.map(s=>'<th>'+s+'</th>').join('')}</tr></thead><tbody>${rows.join('')}</tbody></table>`+(rows.length?'':`<div class="empty"><i>${icon('inbox')}</i>${empty}</div>`)
}
function recentLogs(records){
 const head=['时间','模型','接口','状态','Token','耗时']
 const rows=records.map(r=>`<tr><td>${esc(r.Time.slice(11))}</td><td title="${esc(r.Model)}">${esc(r.Model)}</td><td>${esc(r.Route)}</td><td class="${r.Status===200?'good':'bad'}" title="${esc(r.Detail)}">${r.Status} ${r.Status===200?'成功':'失败'}</td><td>${r.Tokens<0?'—':number(r.Tokens)}</td><td>${(r.Millis/1000).toFixed(2)} s</td></tr>`)
 return table(head,rows,'暂无推理请求')
}
function quota(w,fallback){
 let duration=w.Minutes>0?(w.Minutes%1440===0?w.Minutes/1440+' 天':w.Minutes%60===0?w.Minutes/60+' 小时':w.Minutes+' 分钟'):fallback
 const left=w.Remaining
 const reset=w.Reset?new Date(w.Reset*1000).toLocaleDateString('zh-CN',{month:'numeric',day:'numeric'})+' '+time(w.Reset)+' 重置':''
 return `<div class="row quota"><b>${duration}</b><span>${left==null?'暂无数据':'剩余 '+Number(left.toFixed(1))+'%'}</span><span class="small push">${esc(reset)}</span></div><div class="bar"><div class="${left<15?'low':''}" style="width:${left||0}%"></div></div>`
}
function keyRow(k){
 const btn=(label,cmd,danger=false)=>`<button class="link ${danger?'danger':''}" data-key="${k.ID}" data-action="${cmd}">${label}</button>`
 return `<tr><td title="${esc(k.Name)}">${esc(k.Name)}<small>#${k.ID}</small></td><td><code class="mask">${esc(k.Mask)}</code></td><td><span class="pill ${k.Enabled?'on':''}">${k.Enabled?'启用中':'已停用'}</span></td><td>${btn('用量','usage')}${k.Enabled?btn('复制','copy'):''}${btn(k.Enabled?'停用':'启用',k.Enabled?'disable':'enable')}${btn('重置','rotate')}${btn('删除','delete',true)}</td></tr>`
}
function render(){
 const g=state.Gateway, keys=g.Keys||[], day=g.Today
 $('warning').hidden=!g.Problem
 $('warning').textContent=g.Problem
 $('running').textContent=g.Running?'运行中':'已停止'
 $('running').classList.toggle('on',g.Running)
 $('power').innerHTML=`<i>${icon(g.Running?'stop':'start')}</i>${g.Running?'停止网关':'启动网关'}`
 $('power').disabled=false
 $('address').textContent=g.URL
 $('copyAddress').disabled=!g.Running
 const enabled=keys.filter(k=>k.Enabled)
 const chosen=enabled.find(k=>k.ID===selected)||enabled[0]
 selected=chosen?.ID||0
 const options=enabled.map(k=>`<option value="${k.ID}">${esc(k.Name)}</option>`).join('')
 if($('keyChoice').dataset.options!==options){
  $('keyChoice').innerHTML=options
  $('keyChoice').dataset.options=options
 }
 $('keyChoice').value=String(selected)
 $('keyMask').textContent=chosen?.Mask||'请先启用一个密钥'
 $('copyKey').disabled=!chosen
 $('keyChoice').hidden=!chosen
 $('keyTable').innerHTML=table(['密钥名称','API Key','状态','操作'],keys.map(keyRow),'暂无密钥')
 const ready=g.Connected&&!g.Connecting
 $('signedIn').hidden=!ready
 $('refresh').hidden=!ready
 $('signedOut').hidden=ready
 $('login').disabled=false
 $('login').innerHTML=g.Connecting?'取消授权':'连接 Codex<i>'+icon('external')+'</i>'
 $('loginTitle').textContent=g.Connecting?'等待浏览器授权':'尚未连接账号'
 $('loginHint').textContent=g.Connecting?'完成浏览器授权后，返回此处。':'在浏览器中登录并授权。'
 if(ready){
  $('account').textContent=g.Label
  $('plan').textContent=g.Plan
  $('windows').innerHTML=quota(g.Quota.Short,'短期额度')+quota(g.Quota.Long,'长期额度')
  $('updated').textContent=g.Quota.Updated?time(g.Quota.Updated)+' 更新':'等待同步额度'
  $('models').textContent=(g.ModelRefreshFailed?'模型查询失败':g.ModelsUpdated?'可用模型 · '+(g.Models?.length||0):'查询模型中…')
  if($('modal').open&&$('modelCatalogue'))renderCatalogue(g)
 }
 $('requests').textContent=number(day.Requests)
 $('tokens').textContent=day.Unknown===day.Requests&&day.Unknown?'—':number(day.Tokens)+(day.Unknown?' +':'')
 $('tokens').title=day.Unknown?day.Unknown+' 次请求未返回用量':''
 $('rate').textContent=day.Requests?Number((100*day.Success/day.Requests).toFixed(1))+'%':'—'
 $('latency').textContent=day.Requests?(day.Millis/day.Requests/1000).toFixed(2)+' s':'—'
 const records=g.Records||[]
 const detail=JSON.stringify(records)
 if(detail!==render.last){
  render.last=detail
  $('recent').innerHTML=recentLogs(records.slice(0,4))
  renderHistory()
 }
 usagePage.changed(g)
}
async function sync(){
 if(!window.go?.main?.App)return
 const n=++requestNumber
 try{
  const result=await api().State()
  if(n!==requestNumber)return
  const reloadAccount=!state && result.Gateway.Connected
  state=result; render()
  if(reloadAccount)refresh()
 }catch(e){$('warning').textContent=String(e);$('warning').hidden=false}
}
async function doAction(key,fn,message){
 if(busy.has(key))return
 busy.add(key)
 try{await fn();if(message)toast(message)}
 catch(e){toast(e)}
 finally{busy.delete(key);await sync()}
}
function refresh(){
 return doAction('check',async()=>{
   $('refresh').disabled=true
   $('refresh').textContent='查询中…'
   try{await api().Check()}
   finally{$('refresh').disabled=false;$('refresh').innerHTML='<i>'+icon('refresh')+'</i>刷新'}
 },'已更新模型和订阅额度')
}
function signIn(){
 if(state.Gateway.Connecting){doAction('cancel',()=>api().Cancel());return}
 doAction('login',async()=>{
  const login=api().SignIn()
  setTimeout(sync,150)
  await login
  toast('已连接 Codex')
  await sync()
  await refresh()
 })
}
$('power').onclick=()=>{
 const g=state.Gateway
 if(g.Running&&g.Active)confirmAction('停止网关','将中断当前正在处理的请求。',()=>api().Stop(),'停止')
 else doAction('power',()=>g.Running?api().Stop():api().Start(g.Port))
}
$('keyChoice').onchange=e=>{selected=Number(e.target.value);render()}
$('copyAddress').onclick=()=>doAction('url',()=>api().CopyAddress(),'已复制 Base URL')
const copyKey=id=>doAction('copy',()=>api().CopyKey(id),'已复制完整 API Key，请妥善保管')
$('copyKey').onclick=()=>copyKey(selected)
$('login').onclick=signIn
$('refresh').onclick=refresh
function renderCatalogue(g){
 const list=g.Models||[]
 const box=$('modelCatalogue')
 const stamp=JSON.stringify([g.ModelsUpdated,g.ModelRefreshFailed,list])
 if(box.dataset.stamp!==stamp){
  box.dataset.stamp=stamp
  const stampText=g.ModelsUpdated?new Date(g.ModelsUpdated*1000).toLocaleString('zh-CN',{hour12:false}):''
  const headline=list.length?`${list.length} 个模型 · ${esc(stampText)} 更新`:'正在查询模型目录…'
  const warning=g.ModelRefreshFailed?(list.length?'刷新失败，以下是上次成功查询的目录。':'模型查询失败，请刷新重试。'):''
  box.innerHTML=`${warning?'<div class="bad">'+warning+'</div>':''}
    ${list.length||!warning?'<div class="small">'+headline+'</div>':''}
    <div class="modelList">${list.map(id=>`<code>${esc(id)}</code>`).join('')}</div>`
 }
 $('refreshModels').disabled=busy.has('check')
}
$('models').onclick=()=>{
 modal('账号可用模型','<div id="modelCatalogue"></div><button class="link" type="button" id="refreshModels">刷新模型列表</button>',null,'关闭')
 renderCatalogue(state.Gateway)
 $('refreshModels').onclick=()=>{refresh();renderCatalogue(state.Gateway)}
}
$('add').onclick=()=>modal('新建密钥','<label for="name">密钥名称</label><input required id="name" maxlength="28" placeholder="例如：本机 IDE">',async()=>{
 selected=await api().CreateKey($('name').value)
 toast('密钥已生成，请点击复制')
},'创建')
$('clear').onclick=()=>confirmAction('清空请求日志','删除所有请求明细，包括未筛选的密钥。保留用量统计。',()=>api().ClearLogs(),'清空')
$('logFilter').onchange=renderHistory
document.addEventListener('click',event=>{
 const b=event.target.closest('button')
 if(!b)return
 if(b.dataset.tab)tab(b.dataset.tab)
 if(!b.dataset.key)return
 const id=Number(b.dataset.key),cmd=b.dataset.action
 if(cmd==='usage')return tab('usage',id)
 if(cmd==='copy')return copyKey(id)
 const change=()=>api().ChangeKey(id,cmd)
 if(cmd==='rotate')confirmAction('重置密钥','旧密钥将立即失效。请将新密钥更新到使用它的客户端中。',change,'重置')
 else if(cmd==='delete')confirmAction('删除密钥','该密钥将立即失效且无法恢复。',change,'删除')
 else doAction('key'+id,change)
})
$('settings').onclick=()=>{
 if(!state)return
 const g=state.Gateway
 modal('网关设置',`<label for="port">本机端口</label><input id="port" type="number" min="1024" max="65535" value="${g.Port}" required>
 <p>仅监听 127.0.0.1。更换端口将启动网关并更新 Base URL。</p>
 <label><input type="checkbox" id="auto" ${state.AutoStart?'checked':''}>登录 Windows 后自动启动</label>
 <p>${state.Tray?'关闭窗口后网关继续在托盘运行。':'托盘不可用，关闭窗口将退出程序。'}</p>
 <div class="rule">${g.Connected?'<button type="button" class="link" id="relogin">重新授权</button><button type="button" class="link danger" id="unlink">断开账号</button>':''}
 <button type="button" id="exit" class="link danger push">退出应用</button></div>`,async()=>{
  const port=Number($('port').value)
  if(port!==g.Port||!g.Running&&g.Problem)await api().Start(port)
  if($('auto').checked!==state.AutoStart)await api().AutoStart($('auto').checked)
  toast('设置已保存')
 },'保存')
 $('exit').onclick=()=>api().Exit()
 if(g.Connected){
  $('relogin').onclick=()=>{$('modal').close();tab('home');signIn()}
  $('unlink').onclick=()=>confirmAction('断开 Codex 账号','停止网关并清除本应用保存的账号授权。所有旧密钥将失效，重新生成一把默认密钥。',()=>api().Disconnect(),'断开并重置')
 }
}
window.addEventListener('focus',sync)
sync()
setInterval(sync,1800)
