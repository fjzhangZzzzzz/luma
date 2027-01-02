const test=require('node:test')
const assert=require('node:assert/strict')
const vm=require('node:vm')
const html=require('node:fs').readFileSync(require('node:path').join(__dirname,'home.html'),'utf8')
const code=html.slice(html.indexOf('let cloudBusy='),html.indexOf('function openReview('))
function el(tag,cls,textContent){
 return {tag,textContent,children:[],append(...nodes){this.children.push(...nodes)},
  replaceChildren(...nodes){this.children=nodes},setAttribute(){}}
}
async function setup({privateLibrary=true,status=200,count=3}={}){
 const root=el('details'),posts=[],requests=[]
 const items=Array.from({length:count},(_,i)=>({id:i+1,revision:'v'+i,target:'<img>'+i,trash:['sample'],subtitles:['字幕'],held:['附件'],blocked:i===count-1?'身份冲突':''}))
 const ctx={privateLibrary,$:()=>root,el,btn:(label,onclick)=>({...el('button','',label),onclick}),
  confirm:()=>true,fetch:async(path,options)=>{
   requests.push(path)
   if(options.body)posts.push(JSON.parse(options.body))
   return {status,ok:status===200,json:async()=>({items,cleanup:true,results:[{id:1,message:'完成',imported:true}]})}
  }}
 await vm.runInNewContext(code+'\nloadCloudOrganize()',ctx)
 const boxes=root.children.filter(x=>x.tag==='section').map(x=>x.children[0].children[0])
 return {ctx,root,boxes,posts,requests,submit:root.children.at(-1),clean:root.children.at(-3)?.children[0]}
}
test('家庭库不查询，功能关闭隐藏入口',async()=>{
 assert.deepEqual((await setup({privateLibrary:false})).requests,[])
 assert.equal((await setup({status:404})).root.hidden,true)
})
test('逐项选择，取消不提交，清理需明确勾选，批量防重复并显示缺失回执',async()=>{
 const {ctx,root,boxes,posts,submit,clean}=await setup()
 assert.equal(submit.disabled,true)
 assert.equal(boxes[2].disabled,true)
 boxes[0].checked=true
 boxes[0].onchange()
 clean.checked=true
 boxes[1].checked=true
 boxes[1].onchange()
 assert.equal(clean.checked,false)
 ctx.confirm=()=>false
 await submit.onclick()
 assert.equal(posts.length,0)
 clean.checked=true
 ctx.confirm=text=>text.includes('sample')&&text.includes('字幕')
 await Promise.all([submit.onclick(),submit.onclick()])
 assert.deepEqual(posts,[{items:[{id:1,revision:'v0'},{id:2,revision:'v1'}],cleanup:true,confirm:true}])
 assert.match(root.children.at(-3).textContent,/已入库/)
 assert.match(root.children.at(-2).textContent,/结果未知/)
 assert.equal(root.children.at(-1).textContent,'刷新片库')
})
test('限制 20 项，单项默认不清理',async()=>{
 const {boxes,posts,submit}=await setup({count:22})
 boxes.forEach(x=>x.checked=true)
 boxes[0].onchange()
 assert.equal(submit.disabled,true)
 await submit.onclick()
 assert.equal(posts.length,0)
 boxes.slice(1).forEach(x=>x.checked=false)
 boxes[0].onchange()
 await submit.onclick()
 assert.deepEqual(posts,[{items:[{id:1,revision:'v0'}],cleanup:false,confirm:true}])
})
