const test = require('node:test')
const assert = require('node:assert/strict')
const {readFileSync} = require('node:fs')
const {join} = require('node:path')
const vm = require('node:vm')
const html = readFileSync(join(__dirname, 'home.html'), 'utf8')
const code = html.slice(html.indexOf('async function fillHomePlots'), html.indexOf('function discoveryCard'))

async function exercise(results, limit=3, hidden=false) {
  const calls = []
  const panels = results.map((result,i)=>({
    loadPlot: async()=>result===null ? undefined : async()=>{calls.push(i);return result}
  }))
  const fill = vm.runInNewContext(code+';fillHomePlots',{homeTranslations:limit,document:{hidden}})
  await fill({isConnected:true,querySelectorAll:()=>panels})
  return calls
}

test('跳过缓存和无简介卡片，按顺序补足本轮额度', async()=>{
  assert.deepEqual(await exercise([null,null,null,true,true,null,true,true]),[3,4,6])
})
test('首次请求失败后停止，隐藏页面或禁用时不请求', async()=>{
  assert.deepEqual(await exercise([true,false,true]),[0,1])
  assert.deepEqual(await exercise([true],0),[])
  assert.deepEqual(await exercise([true],3,true),[])
})
test('等待期间已由用户处理的卡片不消耗自动额度', async()=>{
  assert.deepEqual(await exercise([undefined,true,true],1),[0,1])
})
