const test = require('node:test')
const assert = require('node:assert/strict')
const {readFileSync} = require('node:fs')
const {join} = require('node:path')
const vm = require('node:vm')
const html = readFileSync(join(__dirname, 'home.html'), 'utf8')
const code = html.slice(html.indexOf('async function fillHomePlots'), html.indexOf('function discoveryCard'))

async function exercise(results, limit=3, hidden=false, override=undefined) {
  const calls = []
  const panels = results.map((result,i)=>({
    loadPlot: async()=>result===null ? undefined : async()=>{calls.push(i);return result}
  }))
  const fill = vm.runInNewContext(code+';fillHomePlots',{homeTranslations:limit,document:{hidden}})
  await fill({isConnected:true,querySelectorAll:()=>panels},override)
  return calls
}

test('跳过缓存和无简介卡片，按顺序补足本轮额度', async()=>{
  assert.deepEqual(await exercise([null,null,null,true,true,null,true,true]),[3,4,6])
})
test('首次请求失败后停止，隐藏页面或禁用时不请求', async()=>{
  assert.deepEqual(await exercise([true,false,true]),[0,1])
  assert.deepEqual(await exercise([true],0),[])
  assert.deepEqual(await exercise([true,true],3,false,0),[])
  assert.deepEqual(await exercise([true],3,true),[])
})
test('等待期间已由用户处理的卡片不消耗自动额度', async()=>{
  assert.deepEqual(await exercise([undefined,true,true],1),[0,1])
})

const select = vm.runInNewContext(html.slice(html.indexOf('function homeAdvicePicks('),html.indexOf('async function showHomeAdvice('))+';homeAdvicePicks')
test('精选交替展示可播作品和新发现，保留组内排序并排除受限项',()=>{
  const rows = Array.from({length:24},(_,id)=>({id,playable:id>=12}))
  const picks = select([{id:-1,version:{blocked:true}},...rows])
  assert.deepEqual(Array.from(picks,x=>x.id),[12,0,13,1,14,2,15,3,16,4,17,5])
})
test('任一类不足时用另一类补足，不重复或超过十二项',()=>{
  for(let ready=0;ready<=13;ready++)for(let fresh=0;fresh<=13;fresh++){
    const rows=Array.from({length:ready+fresh},(_,i)=>({playable:i<ready}))
    const result=select(rows)
    assert.equal(result.length,Math.min(rows.length,12))
    assert.equal(new Set(result).size,result.length)
    assert.ok(result.filter(x=>x.playable).length>=Math.min(6,ready))
    assert.ok(result.filter(x=>!x.playable).length>=Math.min(6,fresh))
  }
})

test('最近发现按首次导入时间排序，忽略无依据的作品并保持原排序不变',()=>{
 const recent=vm.runInNewContext(html.slice(html.indexOf('function recentImports('),html.indexOf('function homeAdvicePicks('))+';recentImports')
 const rows=Array.from({length:16},(_,id)=>({id,summary:{firstImportedAt:id===0?200000:id===15?undefined:100000}}))
 assert.deepEqual(Array.from(recent(rows),x=>x.id),[0,14,13,12,11,10,9,8,7,6,5,4])
 assert.equal(rows[1].id,1)
 rows[1].summary.hasPlot=true
 rows[1].summary.firstImportedAt=100000-11725
 assert.deepEqual(Array.from(recent(rows),x=>x.id).slice(0,3),[0,1,14])
})

test('想看预览排除已有作品和未选择项，未知用量单列',()=>{
 const ctx={}
 vm.runInNewContext(html.slice(html.indexOf('function wantedPreview('),html.indexOf('function showWantedPreview(')),ctx)
 const row=(code,version,choice='want')=>({summary:{code},interest:{choice},version})
 const v={height:1080,estimatedBytes:2097152}
 const plan=ctx.wantedPreview([row('A',v),row('B',v),row('C'),row('D',v,'skip'),row('E',{blocked:true,reason:'版本冲突'}),row('F',v,'')],new Set(['A']))
 assert.equal(plan.entries.length,4)
 assert.equal(plan.bytes,2097152)
 assert.equal(plan.unknown,2)
 assert.equal(plan.existing,1)
 assert.match(plan.entries[3].reason,/版本冲突/)
})

test('已评价馆藏从想看直接续播，未匹配作品仅能查看候选',()=>{
 const nodes=[],events=[]
 function el(tag,cls,text){
  const node={tag,text,append(){}}
  nodes.push(node)
  return node
 }
 const media={privateCode:'A',p:{rating:'like',t:30}}
 const ctx={items:[media],el,indexEvidence:()=>null,btn:(text,click)=>Object.assign(el('button','',text),{click}),
  seconds:String,detail:x=>events.push(['详情',x]),play:x=>events.push(['播放',x]),openReview:id=>events.push(['审核',id])}
 vm.runInNewContext(html.slice(html.indexOf('function wantedPreview('),html.indexOf('async function loadDiscoveryHome(')),ctx)
 const rows=['A','B'].map((code,id)=>({id,summary:{code},interest:{choice:'want'}}))
 ctx.showWantedPreview(el('div'),rows,new Map([['A',media]]),true)
 assert.ok(nodes.some(n=>n.text==='已喜欢'))
 assert.equal(events.length,0)
 nodes.find(n=>n.text==='续播 30').click()
 nodes.find(n=>n.text==='查看候选资料').click()
 assert.deepEqual(events,[['详情',media],['播放',media],['审核',1]])
})

test('预演区分当日容量、并发、超限和待核，不计入已有馆藏',()=>{
 const ctx={}
 vm.runInNewContext(html.slice(html.indexOf('function previewBudget('),html.indexOf('function previewLimitsEditor(')),ctx)
 const row=(estimatedBytes,blocked=false,owned=false)=>({owned,x:{version:{estimatedBytes,blocked,height:1080}}})
 const rows=[row(5,false,true),row(2,true),row(0),row(11),row(6),row(5),row(4),row(1)]
 const plan=ctx.previewBudget(rows,{tasks:2,bytes:10,parallel:1})
 assert.deepEqual([...plan.outcomes],['','资料待核','资料待核','单项超过每日上限','模拟首批','延后 · 剩余额度不足','等待并发空位','延后 · 任务数已满'])
 assert.equal(plan.bytes,10)
 assert.equal(plan.tasks,2)
 assert.equal(ctx.previewBudget(rows,{tasks:2,bytes:10}).tasks,0)
})

test('两栏同时加载时最近发现优先，共享剩余额度及失败状态',async()=>{
 const fill=vm.runInNewContext(code+';fillHomePlots',{document:{hidden:false}})
 for(const success of [true,false]){
  const calls=[],budget={remaining:2}
  let start
  const delay=new Promise(resolve=>{start=resolve})
  const box=(ids,wait)=>({isConnected:true,querySelectorAll:()=>ids.map(id=>({loadPlot:async()=>{
   await wait
   return async()=>{calls.push(id);return success}
  }}))})
  const recent=fill(box([1],delay),budget)
  const featured=fill(box([2,3]),budget)
  start()
  await Promise.all([recent,featured])
  assert.deepEqual(calls,success?[1,2]:[1])
  assert.equal(budget.remaining,0)
 }
})

test('索引线索仅展示整包标注，不计入单文件预算',()=>{
 const lines=[]
 const ctx={el(tag,cls,text){if(text)lines.push(text);return {append(){}}}}
 vm.runInNewContext(html.slice(html.indexOf('function indexEvidence('),html.indexOf('function previewLimitsEditor(')),ctx)
 const summary={code:'A',indexHints:[{height:1080,subtitleHint:true,packageBytes:4294967296}]}
 ctx.indexEvidence(summary)
 assert.ok(lines.some(x=>x.includes('1080p')&&x.includes('整包')&&x.includes('中文字幕')))
 const plan=ctx.wantedPreview([{summary,interest:{choice:'want'}}],new Set())
 assert.match(plan.entries[0].reason,/待核实交付版本/)
 const empty={code:'B',indexEmptyAt:1700000000}
 ctx.indexEvidence(empty)
 assert.ok(lines.some(x=>x.includes('抽样未命中')))
 const missing=ctx.wantedPreview([empty,{code:'C'}].map(summary=>({summary,interest:{choice:'want'}})),new Set())
 assert.match(missing.entries[0].reason,/等待后续刷新/)
 assert.match(missing.entries[1].reason,/暂无有效查询记录/)
 assert.equal(plan.unknown,1)
 assert.equal(plan.bytes,0)
 assert.equal(ctx.previewBudget(plan.entries,{tasks:1,parallel:1,bytes:8589934592}).tasks,0)
})

test('发现栏目翻页保留位置，候选减少时回到有效分组',()=>{
 const el=(tag,cls,text)=>({cls,text,children:[],addEventListener(){},append(...xs){this.children.push(...xs)},replaceChildren(...xs){this.children=xs},setAttribute(){},dataset:{},querySelectorAll(){return this.children.filter(x=>x.cls==='round')}})
 const ctx={el,btn:(text,click,cls)=>Object.assign(el('button',cls,text),{click}),icon:()=>'',rowObserver:{observe(){}},requestAnimationFrame:()=>{}}
 vm.runInNewContext(html.slice(html.indexOf('const shelfOffsets='),html.indexOf('let localCovers=')),ctx)
 function show(n){
  const root=el()
  ctx.shelf(root,'可直接试看',Array.from({length:n},(_,i)=>i),null,x=>x)
  const [heading,line]=root.children
  const [prev,range,next]=heading.children[1].children
  return {prev,range,next,line}
 }
 const page=show(41)
 assert.equal(page.line.children.length,20)
 page.next.click()
 assert.equal(page.line.children[0],20)
 page.next.click()
 assert.equal(page.next.disabled,true)
 assert.equal(show(41).line.children[0],40)
 const smaller=show(40)
 assert.equal(smaller.line.children[0],20)
 smaller.prev.click()
 assert.equal(smaller.prev.disabled,true)
})

test('改评和撤销同时写入原因，首次评价保留预选原因',()=>{
 const ui={},saved=[]
 const ctx={current:{},timer:0,clearTimeout(){},setTimeout(){},update(){},feedbackImpact(){},
  $:id=>ui[id]??={},labels:{like:'喜欢',dislike:'不喜欢'},reasons:{quality:'画质'},
  active:(x,a)=>x.p.rating===a,write:(action,x,v)=>saved.push([action,v.rating,v.reason])}
 vm.runInNewContext(html.slice(html.indexOf('function change(x,a,r)'),html.indexOf('function controls(')),ctx)
 const x={p:{rating:'',reason:'quality'}}
 ctx.change(x,'dislike')
 ctx.change(x,'like')
 ui.undo.onclick()
 ctx.change(x,'dislike')
 assert.deepEqual(saved,[['rating','dislike','quality'],['rating','like',''],['rating','dislike','quality'],['rating','','']])
})

test('新增预演排除历史和已有作品，历史想看不占首批额度',()=>{
 const ctx={}
 vm.runInNewContext(html.slice(html.indexOf('function previewBudget('),html.indexOf('function previewLimitsEditor(')),ctx)
 const entries=[1,2,3,4].map(id=>({x:{id,version:{estimatedBytes:10,height:1080}},owned:id===2}))
 const v=ctx.previewBudget(entries,{newOnly:true,added:[2,3,4],tasks:1,parallel:1,bytes:10})
 assert.deepEqual([...v.outcomes],['历史想看 · 不计额度','','模拟首批','延后 · 任务数已满'])
 assert.equal(v.bytes,10)
})

test('115 主动刷新只核对原回执，刷新失败时不使用旧缓存报告成功',async()=>{
 const calls=[]
 const ctx={el:()=>({setAttribute(){},append(...children){this.children=children}}),btn:(label,click)=>({click}),
 fetch:async(url,options)=>{calls.push([url,options.method,options.body]);return {ok:calls.length===1}},
 queueUpdate:async(change,id)=>calls.push([change,id])}
 vm.runInNewContext(html.slice(html.indexOf('function offlineProgress('),html.indexOf('function downloadButton(')),ctx)
 const panel=ctx.offlineProgress({id:5})
 await panel.children[1].click()
 assert.deepEqual(calls,[['/api/v1/receiver/refresh','POST','5'],[null,5]])
 await panel.children[1].click()
 assert.equal(calls.length,3)
 assert.match(panel.children[2].textContent,/未重新提交/)
 assert.equal(ctx.offlineProgress({id:5,imported:true}).children.length,2)
})
test('115 状态查询失败不能推出文件下载失败',async()=>{
 const ctx={el:()=>({setAttribute(){},append(...children){this.children=children}}),btn:(label,click)=>({click}),fetch:async()=>({ok:true,json:async()=>({state:'failed',reason:'status_unavailable',progress:3.5})})}
 vm.runInNewContext(html.slice(html.indexOf('function offlineProgress('),html.indexOf('function downloadButton(')),ctx)
 const panel=ctx.offlineProgress({id:1})
 await panel.children[0].click()
 assert.match(panel.children[2].textContent,/仍可能在下载.*勿重复提交/)
})
test('115 任务失败与暂存文件匹配可以同时成立',async()=>{
 const ctx={el:()=>({setAttribute(){},append(...children){this.children=children}}),btn:(label,click)=>({click}),fetch:async()=>({ok:true,json:async()=>({state:'failed',progress:0})})}
 vm.runInNewContext(html.slice(html.indexOf('function offlineProgress('),html.indexOf('function downloadButton(')),ctx)
 for(const mismatch of [false,true]){
  const panel=ctx.offlineProgress({id:1,staged:{mediaId:'m'},sizeMismatch:mismatch})
  await panel.children[0].click()
  assert.equal(panel.children[2].textContent.includes('已匹配暂存文件'),!mismatch)
  assert.match(panel.children[2].textContent,/勿重复提交/)
 }
})
