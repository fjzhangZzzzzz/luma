// Classic script. Cue text is for textContent, never innerHTML. No DOM, file or network access.
function parseSubtitles(text) {
 const maxBytes=2*1024*1024
 const invalid=()=>{throw new Error('字幕格式无效')}
 const tooLarge=()=>{throw new RangeError('字幕超过大小或数量限制')}
 if(typeof text!=='string')invalid()
 if(text.length>maxBytes)tooLarge()
 // Check byte and line bounds before allocating the line array, including for CR-only files.
 let bytes=0,lineSize=0,lineCount=1,previousCR=false
 for(const ch of text){
  const cp=ch.codePointAt(0)
  bytes+=cp<128?1:cp<2048?2:cp<65536?3:4
  if(bytes>maxBytes)tooLarge()
  if(ch==='\n'||ch==='\r'){
   if(!(previousCR&&ch==='\n')&&++lineCount>100000)tooLarge()
   lineSize=0
  }else if(++lineSize>4096)tooLarge()
  previousCR=ch==='\r'
 }
 if(/[\u0000-\u0008\u000b\u000c\u000e-\u001f\u007f-\u009f\ud800-\udfff\ufffd]/u.test(text))invalid()
 const lines=text.replace(/^\uFEFF/,'').split(/\r\n?|\n/)
 const cues=[]
 let at=0
 function blanks(){while(at<lines.length&&!lines[at].trim())at++}
 function skipBlock(){
  while(at<lines.length&&lines[at].trim()){
   if(lines[at++].includes('-->'))invalid()
  }
 }
 blanks()
 const vtt=/^WEBVTT(?:[ \t]|$)/.test(lines[at]||'')
 if(vtt)skipBlock()
 function seconds(stamp){
  const parts=(vtt?/^(?:(\d{2,3}):)?([0-5]\d):([0-5]\d)\.(\d{3})$/
                  :/^(\d{1,3}):([0-5]\d):([0-5]\d)[,.](\d{3})$/).exec(stamp)
  if(!parts)invalid()
  const ms=((Number(parts[1]||0)*60+Number(parts[2]))*60+Number(parts[3]))*1000+Number(parts[4])
  if(ms>604800000)invalid()
  return ms/1000
 }
 function plain(line){
  // Drop WebVTT cue tags, SubRip formatting and common positioning overrides.
  const entities={amp:'&',lt:'<',gt:'>',nbsp:' ',quot:'"',apos:"'"}
  return line.replace(/&(?:amp|lt|gt|nbsp|quot|apos);/g,v=>entities[v.slice(1,-1)])
   .replace(/<(?:\/?[a-zA-Z!]|[0-9]{2}:)[^<>]*>/g,'').replace(/\{\\[^{}]*\}/g,'')
 }
 while(at<lines.length){
  blanks()
  if(at===lines.length)break
  if(vtt&&/^(?:NOTE(?:[ \t]|$)|STYLE[ \t]*$|REGION[ \t]*$)/.test(lines[at])){
   skipBlock();continue
  }
  if(!lines[at].includes('-->')){
   if(!vtt&&!/^\d+$/.test(lines[at].trim()))invalid()
   at++
  }
  const timing=lines[at++]?.trim().split(/[ \t]+/)
  if(!timing||timing.length<3||timing[1]!=='-->')invalid()
  const start=seconds(timing[0]),end=seconds(timing[2])
  if(end<=start)invalid()
  for(const setting of timing.slice(3)){
   if(!(vtt?/^(?:vertical|line|position|size|align|region):[^<>]+$/:/^[XY][12]:\d+$/).test(setting))invalid()
  }
  const body=[]
  let size=0
  while(at<lines.length&&lines[at].trim()){
   const line=lines[at++]
   if(line.includes('-->'))invalid()
   size+=line.length+(body.length?1:0)
   if(size>8192)tooLarge()
   body.push(plain(line))
  }
  const value=body.join('\n').trim()
  if(!value)invalid()
  if(cues.length>=20000)tooLarge()
  cues.push({start,end,text:value})
 }
 if(!cues.length)invalid()
 return cues.sort((a,b)=>a.start-b.start)
}
