import { bridgeState, sessionState } from './state.mjs'
import { bound } from './binding.mjs'
import { rpc } from './transport.mjs'

// The normal transcript has stable row UUIDs but only joined text. The
// Messages API form has the original image blocks and no UUIDs. Compare the
// ordered main-user rows, excluding tool results in *both* representations.
// A merged, shifted or ambiguous prompt never inherits a neighbour's image.
function inputPrompt(row) {
  return row?.role==='user'&&!row.toolResults?.length&&!row.toolUses?.length&&!row.isMeta&&!row.isSynthetic&&
    !row.agentId&&!row.agent_id&&!row.name&&typeof row.text==='string'&&
    !/^\s*(?:<side-sessions-event|<local-command-|<command-name>|<system-reminder>|<task-notification>|Background \(from the session that started this one\):|The [^\n]+ plugin sent a message:)/.test(row.text)
}
function apiPrompt(row) {
  if(row?.role!=='user'||!Array.isArray(row.content)||row.content.some(b=>b?.type==='tool_result'))return
  const blocks=row.content.filter(b=>b?.type!=='text'||typeof b.text!=='string'||
    !b.text.trim().startsWith('<system-reminder>')||!b.text.trim().endsWith('</system-reminder>'))
  if(!blocks.length)return
  const text=blocks.filter(b=>b?.type==='text').map(b=>b.text)
  if(text.some(x=>typeof x!=='string'))return
  const joined=text.join('\n')
  if(!inputPrompt({...row,text:joined}))return
  const images=blocks.every(b=>b?.type==='text'||b?.type==='image')?blocks.filter(b=>b.type==='image'):[]
  return {text:joined,images}
}
function imageRows(rows,api,start,end) {
  const messages=api.map(apiPrompt).filter(Boolean)
  const empty=new Map(),out=new Map(),ids=new Set()
  let j=messages.length
  for(let i=rows.length-1;i>=start;i--){
    const row=rows[i]
    if(!inputPrompt(row))continue
    const message=messages[--j]
    if(!message||row.text!==message.text||typeof row.uuid!=='string'||!row.uuid||ids.has(row.uuid))return empty
    ids.add(row.uuid)
    if(i<end&&message.images.length)out.set(i,message.images)
  }
  // The API may move the cut back to a preceding clean prompt. It must
  // not add a prompt if the requested range already began on that row.
  return j>0&&(start===0||inputPrompt(rows[start]))?empty:out
}
async function pageImages($,rows,end,limit) {
  const id=sessionState.me?.id,sid=sessionState.sid,tail=rows[rows.length-1]?.uuid
  if(!id||!sid||!tail||end<1||rows.length>4096)return
  let start=end,n=0,user=false
  while(start>0&&n<=limit){
    const row=rows[--start]
    if(inputPrompt(row)&&row.uuid)user=true
    if(row?.text?.trim()&&(row.role==='user'||row.role==='assistant'))n++
  }
  if(!user)return
  // Cache only a short-lived negative result. No media, messages or
  // model-request contents are retained after a history read.
  const first=rows[start]?.uuid,last=rows.length-start,prior=sessionState.noImages
  if(first&&prior&&prior.tail===tail&&prior.first===first&&prior.last===last&&prior.until>bridgeState.ticks)return
  try{
    if(!await bound($))return
    const api=await $.session.messages({as:'api',last})
    if(!Array.isArray(api)||api.length>4096||sessionState.sid!==sid||sessionState.me?.id!==id)return
    if(!api.some(r=>r?.role==='user'&&Array.isArray(r.content)&&r.content.some(b=>b?.type==='image'))){
      sessionState.noImages={first,tail,last,until:bridgeState.ticks+40}
      return
    }
    const matched=imageRows(rows,api,start,end)
    if(!matched.size)return
    const check=await $.session.messages({last:1})
    if(!Array.isArray(check)||check.length!==1||check[0]?.uuid!==tail||sessionState.sid!==sid||
       sessionState.me?.id!==id||!await bound($))return
    return matched
  }catch{} // A legacy/denied API view must not take ordinary history down.
}

const chunkChars=1536*1024
function inlineInput(block) {
  const source=block?.source
  if(source?.type!=='base64'||Object.keys(source).some(k=>!['type','data','media_type'].includes(k)))return
  const media=source.media_type,data=source.data
  if(typeof data!=='string'||!data.length||data.length%4||data.length>4*Math.ceil(16*1024*1024/3))return
  const padding=data.endsWith('==')?2:data.endsWith('=')?1:0
  const size=data.length/4*3-padding
  if(size>16*1024*1024||/[^A-Za-z0-9+/=]/.test(data)||data.indexOf('=')!==(padding?data.length-padding:-1))return
  if(!(media==='image/png'&&data.startsWith('iVBORw0KGgo')||media==='image/jpeg'&&data.startsWith('/9j/')||
       media==='image/webp'&&data.startsWith('UklGR')||media==='image/gif'&&data.startsWith('R0lGOD')))return
  return {media,data,size}
}
// Transfer only for entries that actually fit this page, newest first.
// The page acknowledgement stays small and carries no encoded images.
async function sendPageImages($,key,entries,images) {
  if(!images?.size)return
  const id=sessionState.me?.id,sid=sessionState.sid
  let budget=32*1024*1024,sequence=0
  try{
    const deadline=await $.clock.now()+3100
    for(let i=entries.length-1;i>=0;i--){
      const entry=entries[i],step=entry.step
      for(const image of images.get(step)||[]){
        const source=inlineInput(image)
        if(!source||source.size>budget)continue
        const {media,data,size}=source
        for(let pos=0;pos<data.length;pos+=chunkChars){
          if(sessionState.sid!==sid||sessionState.me?.id!==id||!await bound($)||await $.clock.now()>=deadline)return
          const inputImage={step,sequence,size,offset:pos/4*3,media,data:data.slice(pos,pos+chunkChars)}
          const receipt=await rpc($,'history/image',{key,inputImage},700)
          if(!receipt?.accepted||receipt.complete!==(pos+chunkChars>=data.length))return
        }
        budget-=size
        sequence++
        if(entry.imageOnly)entry.text=''
      }
    }
  }catch{} // Leave a placeholder on partial transfer, never retry a chunk.
}

export { pageImages, sendPageImages }
