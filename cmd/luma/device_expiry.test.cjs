const test = require('node:test')
const assert = require('node:assert/strict')
const fs = require('node:fs')
const vm = require('node:vm')
const html = fs.readFileSync(require('node:path').join(__dirname, 'home.html'), 'utf8')
const code = html.slice(html.indexOf('let setupRequest=0'),html.indexOf("$('deviceExpiry').onclick"))
test('device certificate notice appears for local pairing only and updates with time',()=>{
 const day=86400000, expiry=2000000000
 let now=expiry*1000-15*day, next
 const nodes={setupPanel:{hidden:false},deviceExpiry:{}}
 const ctx=vm.createContext({$:id=>nodes[id],Date:{now:()=>now},
  setTimeout(fn){next=fn;return 1},clearTimeout(){next=null}})
 vm.runInContext(code,ctx)
 ctx.watchDeviceExpiry(expiry)
 assert.equal(nodes.deviceExpiry.hidden,true)
 now+=day
 next()
 assert.equal(nodes.deviceExpiry.hidden,false)
 assert.match(nodes.deviceExpiry.textContent,/14 天/)
 now=expiry*1000
 next()
 assert.match(nodes.deviceExpiry.textContent,/已过期/)
 assert.equal(next,null)
 nodes.setupPanel.hidden=true
 ctx.watchDeviceExpiry(expiry)
 assert.equal(nodes.deviceExpiry.hidden,true)
 nodes.setupPanel.hidden=false
 ctx.watchDeviceExpiry(0)
 assert.equal(nodes.deviceExpiry.hidden,true)
})
