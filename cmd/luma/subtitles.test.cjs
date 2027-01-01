const test=require('node:test')
const assert=require('node:assert/strict')
const fs=require('node:fs')
const vm=require('node:vm')
const {join}=require('node:path')

const scope=vm.createContext({})
vm.runInContext(fs.readFileSync(join(__dirname,'subtitles.js'),'utf8'),scope)
const parse=text=>JSON.parse(JSON.stringify(scope.parseSubtitles(text)))
const clock='00:00:00,000 --> 00:00:01,000'
const cue=clock+'\nA'

test('SubRip BOM, line endings, stable ordering, overlap and multiline Unicode',()=>{
 const input='\ufeff1\r\n00:00:01,900 --> 00:00:03,125\r\nC\r\n\r\n2\r\n'+
  '00:00:01,050 --> 00:00:02,700\r\n<i>早</i>\r\n🌓\r\n\r\n3\r\n00:00:01,050 --> 00:00:02,000\r\nB'
 assert.deepEqual(parse(input),[
  {start:1.05,end:2.7,text:'早\n🌓'},{start:1.05,end:2,text:'B'},{start:1.9,end:3.125,text:'C'}
 ])
 assert.deepEqual(parse(cue.replace('\n','\r')),[{start:0,end:1,text:'A'}])
})

test('WebVTT identifiers, comments, styles, settings and hour fields',()=>{
 const input='\ufeffWEBVTT Test\nKind: captions\n\nNOTE no cue\nignored\n\nSTYLE\n::cue { color: lime }\n\n'+
  'REGION\nid:abc\n\nscene-a\n00:59.999 --> 01:00.010 align:start line:90% position:50%\n<v Speaker><b>Test</b>\n\n'+
  '01:02:03.004 --> 01:02:04.500 region:abc\n<c.red>红</c><01:02:03.100>光'
 assert.deepEqual(parse(input),[{start:59.999,end:60.01,text:'Test'},{start:3723.004,end:3724.5,text:'红光'}])
})

test('markup and overrides do not become active content; only cue fields are returned',()=>{
 const text='{\\an8}<font color="green">A &amp; B</font><img src=x onerror=bad()>&lt;script&gt;hello&lt;/script&gt;'
 assert.deepEqual(parse(clock+'\n'+text),[{start:0,end:1,text:'A & Bhello'}])
 assert.deepEqual(parse(clock+'\n2 < 3 > 1'),[{start:0,end:1,text:'2 < 3 > 1'}])
})

test('reject malformed files and partial results',()=>{
 for(const input of [null,42,{},'', 'WEBVTT\n\nNOTE empty','\0'+cue,cue+'\ud800',cue+'\ufffd',
  'WEBVTT\n00:00.000 --> 00:01.000\nA','00:00:61,000 --> 00:01:02,000\nA',
  '00:00:00,000 --> 00:00:00,000\nA','00:00:03,000 --> 00:00:01,000\nA',
  '00:00:00,000 --> 169:00:00,001\nA',clock+' extra\nA',clock+'\n<i></i>',clock,
  cue+'\n\nbroken',cue+'\n'+cue, 'WEBVTT\n\n00:00,000 --> 00:01,000\nA']){
  assert.throws(()=>parse(input),/格式无效/)
 }
})

test('enforce byte, line, cue text and cue count bounds',()=>{
 assert.throws(()=>parse('a'.repeat(2*1024*1024+1)),/限制/)
 assert.throws(()=>parse(('演'.repeat(3500)+'\n').repeat(200)),/限制/)
 assert.throws(()=>parse('\n'.repeat(100000)+cue),/限制/)
 assert.throws(()=>parse(clock+'\n'+'a'.repeat(4097)),/限制/)
 assert.throws(()=>parse(clock+'\n'+('a'.repeat(4096)+'\n').repeat(2)),/限制/)
 assert.equal(parse((cue+'\n\n').repeat(20000)).length,20000)
 assert.throws(()=>parse((cue+'\n\n').repeat(20001)),/限制/)
})
