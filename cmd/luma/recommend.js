function recommend(items){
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
}
