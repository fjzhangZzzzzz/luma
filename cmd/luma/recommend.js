function recommend(items){
 // 仅用明确的剧情评价构建稀疏偏好向量。其他反馈只影响原有字段。
 // 没有剧情评价时跳过分词。
 const storyVote=x=>x.p.reason!=='story'?0:x.p.rating==='like'?1:x.p.rating==='dislike'?-1:0
 const story=items.some(storyVote)?storyProfile(items,storyVote):null
 const weights=new Map(),frequency=new Map()
 const clean=xs=>new Set((xs||[]).map(x=>x.trim()).filter(Boolean))
 // 与服务端一致，仅用于推荐，不修改展示和搜索资料。
 const formatLabels=new Set('hd|full hd|4k|8k|720p|1080p|2160p|高清|ハイビジョン|dvd|blu-ray|中文字幕|独占配信|配信専用|先行配信|独家发行|独家配信|単体作品|单体作品|單體作品'.split('|'))
 const fields=x=>[['cast',clean(x.actors)],['theme',[...clean(x.genres)].filter(s=>!formatLabels.has(s.toLowerCase()))]]
 for(const x of items){
  for(const [kind,names] of fields(x))for(const name of names){
   const k=kind+'|'+name
   frequency.set(k,(frequency.get(k)||0)+1)
  }
 }
 for(const x of items){
  const p=x.p
  for(const [kind,names] of fields(x)){
   const vote=p.rating==='like'?1:p.rating==='dislike'?-1:0
   const signal=(p.favorite?2:0)+(p.reason===kind||!p.reason?vote:0)
   for(const name of names){
    const k=kind+'|'+name
    const common=x.privateCode&&kind==='theme'&&items.length>=20&&frequency.get(k)*10>items.length
    weights.set(k,(weights.get(k)||0)+(common?(p.reason==='theme'?vote:0):signal))
   }
  }
 }
 for(const x of items){
  x.why=[];x.score=0
  for(const [kind,names] of fields(x)){
   for(const name of names){
    const k=kind+'|'+name
    const w=(weights.get(k)||0)/Math.sqrt(Math.max(1,frequency.get(k)-1))
    x.score+=w*(kind==='cast'?2:1)
    if(w>0)x.why.push((kind==='cast'?'演员 · ':'题材 · ')+name)
   }
  }
 }
 if(story)for(const x of items)story(x)
}

// 使用二值 TF-IDF 余弦相似度，每篇简介中的同一词只计一次。
// 评分前先将归一化的已评价向量相加，只需两次稀疏遍历，
// 无需将每个候选与所有已评价作品逐一比较。
function storyProfile(items,vote){
 const stop=new Set('the and for from that this with into are was were has her his their they who when after while about through but one two she him its 的是 一个 一名 他的 她的 他们 自己 发现 为了 故事'.split(' '))
 const docs=new Map(),frequency=new Map(),profile=new Map()
 for(const x of items){
  const terms=new Set()
  const text=(x.plot||'').normalize('NFKC').toLowerCase()
  for(const [word] of text.matchAll(/\p{Script=Han}+|[a-z]{3,}/gu)){
   if(/^[a-z]/.test(word)){
    if(!stop.has(word))terms.add(word)
   }else{
    const chars=Array.from(word)
    for(let i=1;i<chars.length;i++){
     const pair=chars[i-1]+chars[i]
     if(!stop.has(pair))terms.add(pair)
    }
   }
  }
  if(!terms.size)continue
  docs.set(x,terms)
  for(const term of terms)frequency.set(term,(frequency.get(term)||0)+1)
 }
 const idf=term=>1+Math.log((docs.size+1)/(frequency.get(term)+1))
 const norms=new Map()
 for(const [x,terms] of docs){
  let sum=0
  for(const t of terms)sum+=idf(t)**2
  const norm=Math.sqrt(sum)
  norms.set(x,norm)
  const sign=vote(x)
  if(sign)for(const t of terms)profile.set(t,(profile.get(t)||0)+sign*idf(t)/norm)
 }
 return x=>{
  if(!docs.has(x)||vote(x))return
  let score=0,best=0,keyword=''
  for(const t of docs.get(x)){
   const contribution=(profile.get(t)||0)*idf(t)/norms.get(x)
   score+=contribution
   if(contribution>best){best=contribution;keyword=t}
  }
  x.score+=score
  if(score>0)x.why.push('剧情相似 · '+keyword)
 }
}

// 反馈修正后若刷新失败，必须使旧分数失效。
// 较早的响应即使失败也不能覆盖最新结果。
function rankingLoader(apply){
 let epoch=0
 return async function(){
  const ticket=++epoch
  let next=null
  try{
   const response=await fetch('/api/v1/recommendations')
   if(!response.ok)throw Error()
   const list=await response.json()
   if(!Array.isArray(list))throw Error()
   const rows=new Map()
   for(const row of list){
    if(typeof row?.id!=='string'||!row.id||rows.has(row.id)||!Number.isFinite(row.score)||
       !Array.isArray(row.why)||!row.why.every(v=>typeof v==='string'))throw Error()
    rows.set(row.id,{...row,order:rows.size})
   }
   next=rows
  }catch{ /* 返回 null 时采用本地排序 */ }
  if(ticket===epoch)apply(next)
 }
}
