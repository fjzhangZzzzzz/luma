const test = require('node:test')
const assert = require('node:assert/strict')
const {readFileSync} = require('node:fs')
const {join} = require('node:path')
const vm = require('node:vm')
const html = readFileSync(join(__dirname, 'home.html'), 'utf8')
const code = html.slice(html.indexOf('let checkingRatings=false'),html.indexOf("$('indexOnly').onchange"))

function page() {
    const rows = ['want','skip','unmarked','want','want',undefined].map((interest,i)=>({
        dataset:{interest,recheck:i>=4?'':String(i+1)}, querySelector:selector=>selector==='.indexEvidence'&&i===0?{}:null
    }))
    const reviewEvidence = new Map(rows.map((row,i)=>[row,[{source:'Test',score:i===3?6:8,votes:100}]]))
    const controls = {advise:{hidden:true},decisions:{children:rows},indexOnly:{checked:false},matchedOnly:{checked:false},reviewRatings:{hidden:false},
        recheckRatings:{},recheckNote:{},reviewCount:{}}
    for(const id of ['reviewInterest','reviewLane','reviewStage','reviewSearch','reviewSource','reviewScore','reviewVotes'])
        controls[id]={value:'',validity:{valid:true}}
    const {filterReviews,visibleRechecks} = vm.runInNewContext(code+';({filterReviews,visibleRechecks})',{
        $:id=>controls[id],reviewEvidence
    })
    function check(interest,visible,rechecks) {
        controls.reviewInterest.value=interest
        filterReviews()
        assert.deepEqual(rows.flatMap((row,i)=>row.hidden?[]:[i+1]),visible)
        assert.equal(controls.reviewCount.textContent,visible.length+' 部')
        assert.deepEqual([...visibleRechecks()],rechecks)
    }
    return {controls,check}
}

test('interest filters review rows and clearing restores every row',()=>{
    const {check}=page()
    check('want',[1,4,5],[1,4])
    check('skip',[2],[2])
    check('unmarked',[3],[3])
    check('',[1,2,3,4,5,6],[1,2,3,4])
})

test('rating rechecks count only eligible rows matching both interest and score',()=>{
    const {controls,check}=page()
    controls.reviewSource.value='test'
    Object.assign(controls.reviewVotes,{value:'100',valueAsNumber:100})
    Object.assign(controls.reviewScore,{value:'8',valueAsNumber:8})
    check('want',[1,5],[1])
    assert.equal(controls.recheckRatings.disabled,false)
    assert.match(controls.recheckNote.textContent,/ 1 部/)
    check('',[1,2,3,5,6],[1,2,3])
    Object.assign(controls.reviewScore,{value:'9',valueAsNumber:9})
    check('want',[],[])
    assert.equal(controls.recheckRatings.disabled,true)
})

test('仅显示有版本线索的作品，叠加偏好后不扩大复核范围',()=>{
 const {controls,check}=page()
 controls.indexOnly.checked=true
 check('',[1],[1])
 check('skip',[],[])
})
