const test = require('node:test')
const assert = require('node:assert/strict')
const {readFileSync} = require('node:fs')
const {join} = require('node:path')
const vm = require('node:vm')
const html = readFileSync(join(__dirname, 'home.html'), 'utf8')
const code = html.slice(html.indexOf('function guardWebSession()'),html.indexOf('async function load()'))

function page() {
    const listeners = {}, requests = [], timers = new Map(), routes = []
    const classes = new Set()
    let stopped = false
    const target = {addEventListener(name,fn){listeners[name]=fn}}
    const document = {...target, hidden:false,
        documentElement:{classList:{add:v=>classes.add(v),remove:v=>classes.delete(v)}},
        querySelectorAll:()=>[]}
    vm.runInNewContext(code+';guardWebSession()', {
        privateLibrary:true, document, window:target, AbortSignal,
        location:{replace:path=>routes.push(path),reload:()=>routes.push('reload')},
        performance:{now:()=>100}, stopStream:()=>{stopped=true},
        setTimeout(fn,delay){timers.set(fn,delay);return fn},
        clearTimeout(fn){timers.delete(fn)},
        fetch(url,options) {
            assert.equal(url,'/api/v1/session')
            assert.equal(options.cache,'no-store')
            return new Promise((resolve,reject)=>requests.push({resolve,reject}))
        }
    })
    return {requests,routes,timers,hidden:()=>classes.has('sessionLocked'), stopped:()=>stopped,
        visibility(hidden){document.hidden=hidden;listeners.visibilitychange()},
        restore(){listeners.pageshow({persisted:true})},
        async reply(index,status=204,ttl='5000'){
            requests[index].resolve({status,headers:{get:()=>ttl}})
            await new Promise(resolve=>setImmediate(resolve))
        }}
}

test('private page waits for a live session and stops playback on expiry',async()=>{
    const p=page()
    assert.ok(p.hidden())
    await p.reply(0)
    assert.ok(!p.hidden())
    const expire=[...p.timers].find(([,delay])=>delay===5000)[0]
    expire()
    assert.ok(p.hidden()&&p.stopped())
    assert.deepEqual(p.routes,['/login'])
    assert.equal(p.timers.size,0)
})

test('a stale response cannot reveal a background tab or overwrite a denial',async()=>{
    const p=page()
    p.visibility(true)
    await p.reply(0)
    assert.ok(p.hidden())
    p.visibility(false)
    p.visibility(true)
    p.visibility(false)
    await p.reply(2,401)
    await p.reply(1)
    assert.ok(p.hidden())
    assert.deepEqual(p.routes,['/login'])
})

test('private checks fail closed on network errors and missing lifetime',async()=>{
    const p=page()
    await p.reply(0)
    const heartbeat=[...p.timers].find(([,delay])=>delay===60000)[0]
    heartbeat()
    p.requests[1].reject(new Error('offline'))
    await new Promise(resolve=>setImmediate(resolve))
    assert.deepEqual(p.routes,['/login'])
    const q=page()
    await q.reply(0,204,null)
    assert.deepEqual(q.routes,['/login'])
})

test('browser history restoration reloads instead of revealing cached content',async()=>{
    const p=page()
    await p.reply(0)
    p.visibility(true)
    p.restore()
    assert.ok(p.hidden())
    assert.deepEqual(p.routes,['reload'])
})

test('compatible resume points render without a known duration', () => {
    const cardCode = html.slice(html.indexOf('function card('),html.indexOf('function select(k)'))
    const bars = []
    const element = tag => {
        const node = {dataset:{}, append() {}}
        if (tag === 'progress') bars.push(node)
        return node
    }
    const context = {el:element, btn:element, art:element, controls:element, active:()=>false,
        privateLibrary:false, title:()=>'', source:()=>'', seconds:String}
    const card = vm.runInNewContext(cardCode+';card',context)
    const item = {id:'a',p:{t:95,d:0}}
    card(item)
    assert.equal(bars.length,0)
    assert.equal(item.p.t,95)
    item.p.d=190
    card(item)
    assert.equal(bars[0].value,0.5)
})
