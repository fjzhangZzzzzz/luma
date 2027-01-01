function recommend(items){
 // Build one sparse profile from explicit story ratings. Other feedback stays
 // scoped to its existing fields. Skip tokenization until a story vote exists.
 const storyVote=x=>x.p.reason!=='story'?0:x.p.rating==='like'?1:x.p.rating==='dislike'?-1:0
 const story=items.some(storyVote)?storyProfile(items,storyVote):null
 const weights=new Map(),frequency=new Map()
 const clean=xs=>new Set((xs||[]).map(x=>x.trim()).filter(Boolean))
 const fields=x=>[['cast',clean(x.actors)],['theme',clean(x.genres)]]
 for(const x of items){
  const p=x.p
  for(const [kind,names] of fields(x)){
   const vote=p.rating==='like'?1:p.rating==='dislike'?-1:0
   const signal=(p.favorite?2:0)+(p.reason===kind||!p.reason?vote:0)
   for(const name of names){
    const k=kind+'|'+name
    frequency.set(k,(frequency.get(k)||0)+1)
    weights.set(k,(weights.get(k)||0)+signal)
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

// Binary TF-IDF cosine. Each distinct term contributes once per synopsis.
// Summing normalized rated vectors before scoring costs two sparse passes,
// without comparing each candidate against every rated title.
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

// A failed refresh must invalidate stale scores after a feedback correction.
// An older response (including failure) cannot replace the newest result.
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
  }catch{ /* null selects local ranking */ }
  if(ticket===epoch)apply(next)
 }
}
