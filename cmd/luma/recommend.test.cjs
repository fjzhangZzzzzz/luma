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
