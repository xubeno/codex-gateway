'use strict'

// This file runs before app.js. Read the bridge and DOM only when the window is ready.
const usagePage = (() => {
 let days=1, focus=null, serial=0, report=null, signature='', showIdle=false
 const keyRef=r=>r.KeyID?'id:'+r.KeyID:'legacy:'+r.Key
 const states={enabled:'启用中',disabled:'已停用',archived:'已归档',legacy:'旧版记录'}

 function metric(r,field,samples){
  if(!r.Requests)return '0'
  const n=r[samples]
  if(!n)return '—'
  const partial=n<r.Requests?`<sup title="仅 ${number(n)} / ${number(r.Requests)} 次请求有此数据">*</sup>`:''
  return number(field==='Uncached'?r.CacheInput-r.Cached:r[field])+partial
 }
 function pct(n,d){return d?Number((100*n/d).toFixed(1))+'%':'—'}
 function rate(r){
  if(r.CacheRate==null)return '—'
  return `<span title="命中 ${number(r.Cached)} / ${number(r.CacheInput)} 个输入 Token，覆盖 ${number(r.CacheSamples)} 次请求">${r.CacheRate}%${r.CacheSamples<r.Requests?'<sup>*</sup>':''}</span>`
 }
 function latency(r){
  return r.AverageMillis==null?'—':r.AverageMillis<1000?r.AverageMillis+' ms':(r.AverageMillis/1000).toFixed(2)+' s'
 }
 function tile(type,title,value,caption){
  return `<div><span><i>${icon(type)}</i>${title}</span><strong>${value}</strong>${caption?'<small>'+caption+'</small>':''}</div>`
 }
 function tiles(s){
  const failures=s.Requests-s.Success
  const requests=number(s.Requests)+' 次请求'+(failures?` · <em>${number(failures)} 次失败</em>`:'')
  const hit=s.CacheSamples?`命中 ${number(s.Cached)} / ${number(s.CacheInput)}`:''
  const miss=s.CacheSamples?'未命中 '+metric(s,'Uncached','CacheSamples'):''
  const reasoning=s.ReasoningSamples?'其中推理 '+metric(s,'Reasoning','ReasoningSamples'):''
  return `<article class="usageTiles">${tile('box','总 Token',metric(s,'Tokens','TokenSamples'),requests)}
   ${tile('input','输入 Token',metric(s,'Input','InputSamples'),miss)}
   ${tile('output','输出 Token',metric(s,'Output','OutputSamples'),reasoning)}
   ${tile('cache','缓存命中率',rate(s),hit)}</article>`
 }
 function identifier(k){
  const r=k.Summary
  return [r.KeyID?'#'+r.KeyID:'',k.Mask?'…'+esc(k.Mask.slice(-6)):'',states[k.State]].filter(Boolean).join(' · ')
 }
 function nameCell(k,index){
  const name=esc(k.Summary.Key||'未命名')
  return `<button class="keyName" data-group="${index}" title="查看 ${name} 的模型用量">${name}</button><small>${identifier(k)}</small>`
 }
 function lastUsed(r){
  if(!r.Last)return '—'
  const text=days===1?r.Last.slice(11):days===0?r.Last.slice(0,10):r.Last.slice(5,16)
  return `<span title="${esc(r.Last)}">${esc(text)}</span>`
 }
 function row(r,first,total,model,action=''){
  const failed=r.Requests-r.Success
  const warning=failed?`<small><em>${number(failed)} 次失败</em></small>`:''
  const share=r.TokenSamples&&total.Tokens>0&&total.TokenSamples>r.TokenSamples?
    `<small title="占当前范围内已知总 Token 的比例">占 ${pct(r.Tokens,total.Tokens)}</small>`:''
  const cached=r.CacheSamples?`<small>命中 ${metric(r,'Cached','CacheSamples')}</small>`:''
  const reasoning=model&&r.ReasoningSamples?`<small>推理 ${metric(r,'Reasoning','ReasoningSamples')}</small>`:''
  return `<tr><td>${first}</td><td title="请求成功率 ${pct(r.Success,r.Requests)}">${number(r.Requests)}${warning}</td>
    <td><b>${metric(r,'Tokens','TokenSamples')}</b>${share}</td><td>${metric(r,'Input','InputSamples')}</td>
    <td>${metric(r,'Output','OutputSamples')}${reasoning}</td><td>${rate(r)}${cached}</td>
    <td>${model?latency(r):lastUsed(r)}</td>${model?'':'<td>'+action+'</td>'}</tr>`
 }
 function trend(points){
  if(!points?.length)return ''
  const peak=Math.max(...points.map(p=>p.Tokens))
  const max=peak||Math.max(...points.map(p=>p.Requests))
  if(!max)return ''
  const scale=peak?'Token 用量':'请求数'
  const selected=points.findLastIndex(p=>(peak?p.Tokens:p.Requests)===max)
  const bars=points.map((p,i)=>{
   const value=peak?p.Tokens:p.Requests
   const partial=p.TokenSamples<p.Requests
   const amount=partial&&!p.TokenSamples?'Token 未知':number(p.Tokens)+' Token'+(partial?`（${p.TokenSamples}/${p.Requests} 次已知）`:'')
   const label=`${p.Date}　${amount} · ${number(p.Requests)} 次请求`
   const mark=points.length===7||(i%7===0&&i<points.length-3)||i===points.length-1
   const date=mark?p.Date.slice(5).replace('-','/'):''
   return `<button class="dayBar" aria-label="${esc(label)}" aria-pressed="${i===selected}" data-day="${i}">
     <span><i style="height:${100*value/max}%" class="${value?'filled':''} ${partial&&peak?'partial':''}"></i>${peak&&partial&&!p.TokenSamples?'<b>—</b>':''}</span>
     <small>${date}</small></button>`
  })
  return `<article class="trend"><div class="row"><h2>每日${peak?' ':''}${scale}</h2>
    <span class="push" id="dayDetail"></span></div>
    <div class="days" role="group" aria-label="每日${scale}趋势">${bars.join('')}</div></article>`
 }
 function selectDay(button){
  if(!button)return
  const old=$('usageContent').querySelector('.dayBar[aria-pressed="true"]')
  if(old!==button){
   old?.setAttribute('aria-pressed','false')
   button.setAttribute('aria-pressed','true')
  }
  $('dayDetail').textContent=button.getAttribute('aria-label')
 }
 function draw(){
  // A retired key has no row outside its active dates. Keep the selected
  // key visible with zero requests rather than showing the global figures.
  const group=focus&&(report.Keys.find(k=>keyRef(k.Summary)===keyRef(focus))||
    {Summary:{...focus,Requests:0,Success:0,CacheSamples:0},State:focus.KeyID?'archived':'legacy'})
  const s=group?group.Summary:report.Summary
  const scope=$('usageScope')
  scope.hidden=!group
  scope.innerHTML=group?`<button class="link" data-tab="usage"><i>${icon('back')}</i>全部密钥</button><b>${esc(s.Key||'未命名')}</b><span class="small">${identifier(group)}</span>`:''
  const head=[group?'模型':'API Key','请求','总 Token','输入','输出','缓存命中率',...(group?['平均耗时']:['最近使用',''])]
  const rows=group?(group.Models||[]).map(m=>row(m,`<b title="${esc(m.Model)}">${esc(m.Model||'未知模型')}</b>`,s,true))
    :report.Keys.flatMap((k,i)=>k.Summary.Requests||showIdle?
      [row(k.Summary,nameCell(k,i),s,false,`<button class="link" data-group="${i}">详情<i>${icon('right')}</i></button>`)]:[])
  const caption=group?'按模型统计':'按密钥统计'
  const idle=group?0:report.Keys.filter(k=>!k.Summary.Requests).length
  const hint=group&&s.Last?'最近使用　'+esc(s.Last):idle?
    `<button class="link" data-idle>${showIdle?'隐藏':'显示'}未使用的 ${idle} 把密钥</button>`:''
  const incomplete=s.Requests>0&&[s.TokenSamples,s.InputSamples,s.OutputSamples,s.CacheSamples,s.ReasoningSamples].some(n=>n>0&&n<s.Requests)
  const gap=!group&&report.UnattributedRequests
  const notes=[]
  if(incomplete)notes.push('* 仅统计返回该指标的请求。')
  if(gap)notes.push(`旧版概览另有 ${number(gap)} 次请求缺少明细，无法按密钥统计，未计入本页。`)
  const empty=group?'这把密钥在所选时段内没有请求。':gap?'这段时间没有可按密钥统计的明细。':
    state?.Gateway.Connected?'所选时段内没有推理请求。通过本机网关调用后会自动更新。':
      '所选时段内没有推理请求。<button class="link" data-tab="home">前往概览连接 Codex</button>'
  $('usageContent').innerHTML=tiles(s)+trend((group||report).Trend)+`<article class="statsPanel">
    <div class="row tableHead"><h2>${caption}</h2><span class="push small">${hint}</span></div>
    <div class="statsScroller">${table(head,rows,empty)}</div>
    </article>`+notes.map(n=>`<p class="note">${n}</p>`).join('')
  selectDay($('usageContent').querySelector('.dayBar[aria-pressed="true"]'))
  $('usageLegacy').hidden=group?group.State!=='legacy':!report.Keys.some(k=>k.State==='legacy')
 }
 async function load(){
  if(!window.go?.main?.App)return
  const turn=++serial
  $('usageContent').setAttribute('aria-busy','true')
  try{
   const next=await api().Usage(days)
   if(turn!==serial)return
   report=next
   draw()
  }catch(err){
   if(turn!==serial)return
   report=null
   $('usageScope').hidden=true
   $('usageLegacy').hidden=true
   $('usageContent').innerHTML=`<article class="empty">读取统计失败，${esc(err)}<button class="link" data-tab="usage">重试</button></article>`
  }finally{
   if(turn===serial)$('usageContent').removeAttribute('aria-busy')
  }
 }
 function open(id){
  focus=id?{KeyID:id,Key:state?.Gateway.Keys?.find(k=>k.ID===id)?.Name}:null
  load()
 }
 function changed(g){
  const key=JSON.stringify([g.Keys,g.Today,g.Connected,g.Records?.[0],new Date().toDateString()])
  if(key===signature)return
  signature=key
  if(!$('usage').hidden)load()
 }
 const page=document.getElementById('usage')
 for(const event of ['pointerover','focusin'])page.addEventListener(event,e=>selectDay(e.target.closest('.dayBar')))
 page.addEventListener('click',e=>{
  if(e.target.closest('.dayBar'))return selectDay(e.target.closest('.dayBar'))
  if(e.target.closest('[data-idle]')&&report){
    showIdle=!showIdle
    draw()
    return
  }
  const period=e.target.closest('button[data-days]')
  if(period){
    days=Number(period.dataset.days)
    for(const b of $('usage').querySelectorAll('[data-days]'))b.setAttribute('aria-pressed',String(period===b))
    load()
    return
  }
  const b=e.target.closest('button[data-group]')
  if(b&&report){
    const group=report.Keys[Number(b.dataset.group)]
    const {KeyID,Key}=group.Summary
    focus={KeyID,Key}
    draw()
    window.scrollTo(0,0)
  }
 })
 return {changed,open}
})()

function renderHistory(){
 const filter=$('logFilter')
 const logs=state?.Gateway.Records||[]
 const key=r=>r.KeyID?'#'+r.KeyID:'旧版 · '+r.Key
 const names=new Map(logs.map(r=>[key(r),r.KeyID?r.Key+' · #'+r.KeyID:key(r)]))
 const current=filter.value
 filter.innerHTML='<option value="">全部密钥</option>'+Array.from(names,([id,name])=>`<option value="${esc(id)}">${esc(name)}</option>`).join('')
 filter.value=names.has(current)?current:''
 const selected=logs.filter(r=>!filter.value||filter.value===key(r))
 const count=n=>n==null||n<0?'—':number(n)
 const rows=selected.map(r=>{
  const rate=r.Input>0&&r.Cached>=0?Number((100*r.Cached/r.Input).toFixed(1))+'%':'—'
  return `<tr><td>${esc(r.Time.slice(11))}<small>${esc(r.Time.slice(5,10))}</small></td>
   <td title="${esc(r.Key)}">${esc(r.Key||'未命名')}<small>${r.KeyID?'#'+r.KeyID:'旧版'}</small></td>
   <td title="${esc(r.Model)}">${esc(r.Model)}<small>${esc(r.Route)}</small></td>
   <td class="${r.Status===200?'good':'bad'}" title="${esc(r.Detail)}">${r.Status} ${r.Status===200?'成功':esc(r.Detail||'失败')}</td>
   <td><b>${count(r.Tokens)}</b></td><td>${count(r.Input)}<small>输出 ${count(r.Output)}</small></td>
   <td>${count(r.Cached)}<small>${rate}</small></td><td>${count(r.Reasoning)}</td><td>${(r.Millis/1000).toFixed(2)} s</td></tr>`
 })
 $('history').innerHTML=table(['时间','API Key','模型 / 接口','状态','总 Token','输入 / 输出','缓存命中','推理','耗时'],rows,'暂无推理请求')
}
