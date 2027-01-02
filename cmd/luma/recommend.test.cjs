const test = require('node:test')
const assert = require('node:assert/strict')
const fs = require('node:fs')
const vm = require('node:vm')
const { join } = require('node:path')
const recommend = vm.runInNewContext(fs.readFileSync(join(__dirname, 'recommend.js'), 'utf8') + '\nrecommend')
function rank(p) {
    const seed = {actors:[' A ', 'A'], genres:['Drama'], p}
    const cast = {actors:['A'], p:{}}
    const theme = {genres:['Drama'], p:{}}
    recommend([seed,cast,theme])
    return [cast.score,theme.score]
}
test('one vote per distinct feature, actor prioritized',()=>{
    assert.deepEqual(rank({favorite:true}),[4,2])
    assert.deepEqual(rank({rating:'like'}),[2,1])
    assert.deepEqual(rank({}),[0,0])
})
test('reason scopes the vote',()=>{
    assert.deepEqual(rank({rating:'dislike',reason:'cast'}),[-2,0])
    assert.deepEqual(rank({rating:'dislike',reason:'theme'}),[0,-1])
    for(const reason of ['story','quality','subtitles','duplicate']){
        assert.deepEqual(rank({rating:'dislike',reason}),[0,0])
    }
})

test('rare shared genres outrank ubiquitous ones',()=>{
 const seed={genres:['Common','Rare'],p:{favorite:true}}
 const a={genres:['Common'],p:{}},b={genres:['Rare'],p:{}}
 recommend([seed,a,b,{genres:['Common'],p:{}}])
 assert.ok(b.score>a.score && a.score>0)
})

test('explicit story feedback is signed, scoped and explained',()=>{
 const seed={plot:'The ORBIT orbit orbit',p:{rating:'like',reason:'story'}}
 const same={plot:'orbit',p:{}}, unrelated={plot:'the sea',p:{}}
 const items=[seed,same,unrelated,{p:{}}]
 recommend(items)
 assert.equal(same.score,1)
 assert.equal(same.why[0],'剧情相似 · orbit')
 assert.equal(unrelated.score,0)
 seed.p.rating='dislike'
 recommend(items)
 assert.equal(same.score,-1)
 assert.equal(same.why.length,0)
 for(const reason of ['quality','subtitles','duplicate','cast','theme','']){
  seed.p.reason=reason
  recommend(items)
  assert.equal(same.score,0)
 }
})

test('overlapping Chinese bigrams share one normalized vote, even for a repeated plot',()=>{
 const seed={plot:'太空救援，太空救援',p:{rating:'like',reason:'story'}}
 const same={plot:'太空救援',p:{}}, short={plot:'救援',p:{}}
 recommend([seed,same,short])
 assert.ok(Math.abs(same.score-1)<1e-12)
 assert.ok(short.score>0 && short.score<same.score)
 assert.equal(short.why[0],'剧情相似 · 救援')
 seed.p={rating:'dislike',reason:'story'}
 const positive={plot:same.plot,p:{rating:'like',reason:'story'}}
 recommend([seed,same,short,positive])
 assert.equal(same.score,0)
 assert.equal(short.score,0)
})

test('synthetic leave-one-out story retrieval',t=>{
 const pairs=[
  ['海底沉船搜救','寻找海底沉船'],
  ['沙漠寻宝','古城寻宝'],
  ['火星移民','火星探险'],
  ['A violinist learns jazz','Jazz concert in winter'],
  ['Detective hunts a thief','Thief escapes prison'],
  ['Glacier melts at dawn','Crossing the glacier']
 ]
 let hits=0
 for(const [i,pair] of pairs.entries()){
  for(const direction of [0,1]){
   const seed={plot:pair[direction],p:{rating:'like',reason:'story'}}
   const candidates=pairs.map(row=>({plot:row[1-direction],p:{}}))
   recommend([seed,...candidates])
   const held=candidates[i]
   if(held.score>0 && candidates.every(x=>x===held||x.score<held.score))hits++
  }
 }
 t.diagnostic('Synthetic story Hit@1 (strict, no ties): '+hits+'/'+(pairs.length*2))
 assert.equal(hits,pairs.length*2)
})

test('refresh failure drops stale feedback scores, including malformed responses',async()=>{
 const row={id:'a',score:1,why:['genre']}
 const replies=[[row],null,{},[row,row],[{...row,why:[1]}],[{...row,score:'1'}],[]]
 const load=vm.runInNewContext(fs.readFileSync(join(__dirname,'recommend.js'),'utf8')+'\nrankingLoader',{
  fetch:async()=>{const list=replies.shift();return {ok:list!==null,json:async()=>list}}
 })
 const results=[],refresh=load(v=>results.push(v))
 while(replies.length)await refresh()
 assert.equal(results[0].get('a').order,0)
 assert.deepEqual(results.slice(1,6),Array(5).fill(null))
 assert.equal(results[6].size,0)
})

test('only the most recent ranking request can render',async()=>{
 const pending=[],results=[]
 const load=vm.runInNewContext(fs.readFileSync(join(__dirname,'recommend.js'),'utf8')+'\nrankingLoader',{
  fetch:()=>new Promise(resolve=>pending.push(resolve))
 })
 const refresh=load(v=>results.push(v))
 for(const success of [true,false]){
  const old=refresh(),latest=refresh()
  pending.pop()({ok:success,json:async()=>[]})
  await latest
  pending.pop()({ok:!success,json:async()=>[]})
  await old
 }
 assert.equal(results.length,2)
 assert.equal(results[0].size,0)
 assert.equal(results[1],null)
})

test('私有作品不按格式或泛用标签推断兴趣，保留明确题材反馈',()=>{
 const rows=Array.from({length:20},(_,i)=>({privateCode:String(i),genres:['HD','常见题材'],p:{}}))
 rows[0].p.rating='like'
 recommend(rows)
 assert.equal(rows[1].score,0)
 rows[0].p.reason='theme'
 recommend(rows)
 assert.ok(rows[1].score>0)
 assert.equal(rows[1].why.length,1)
})
