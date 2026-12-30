import { pageImages, sendPageImages } from './historyImages.mjs'
import { turnCards } from './progress.mjs'
import { proposalReports, proposalRows } from './suggested.mjs'
import { cfg, reviewState, sessionState, turnState } from './state.mjs'

// Naming the normal 4096-row window asks the host for stable row UUIDs.
// SessionMessage has no timestamp. Never sample a clock while reading history.
async function transcript($) {
  try { return await $.session.messages({last:4096}) }
  catch { return $.session.messages() } // Older hosts may only accept a bare read.
}
async function observedMS($) {
  try {
    const ms=await $.clock.now()
    if(Number.isSafeInteger(ms)&&ms>=946684800000&&ms<4102444800000)return ms
  }catch{}
}
async function beginObservation($,text) {
  const sent=await observedMS($)
  try {
    // A repeated prompt and answer alone cannot identify a new turn.
    const rows=await $.session.messages({last:1})
    if(!Array.isArray(rows))return
    if(!rows.length)return {sent,text}
    const tail=rows[rows.length-1].uuid
    if(typeof tail==='string'&&tail)return {sent,text,tail}
  }catch{}
}
function remember(row,i,info) {
  turnState.metadata.set(row.uuid||i,{role:row.role,end:row.text.slice(-96),info})
  if(turnState.metadata.size>300)turnState.metadata.delete(turnState.metadata.keys().next().value)
}
function recordAnswer(rows,i,info,e,start,end) {
  const row=rows[i]
  if(row.uuid&&turnState.metadata.has(row.uuid))return
  const anchor=start?.tail?rows.findIndex(r=>r.uuid===start.tail):-1
  if(start?.tail&&(anchor<0||anchor>=i))return
  if(start&&typeof row.uuid==='string'&&row.uuid&&!e.isAborted&&
     (!e.reason||e.reason==='answer')&&e.answer&&row.text===e.answer){
    if(end)info.sent_at_ms=end
    if(Number.isSafeInteger(e.durationMs)&&e.durationMs>0&&e.durationMs<=604800000)info.duration_ms=e.durationMs
    // The prompt may already be the tail at turn.start. Ignore tool-only rows.
    for(let j=i-1;start.sent&&j>=Math.max(0,anchor);j--){
      const prompt=rows[j]
      if(prompt.role!=='user'||!prompt.text)continue
      if(typeof prompt.uuid==='string'&&prompt.uuid&&prompt.text===start.text&&!turnState.metadata.has(prompt.uuid)){
        remember(prompt,j,{sent_at_ms:start.sent})
      }
      break
    }
  }
  remember(row,i,info)
}
// Tool IDs in this turn's trace establish order even when the transcript
// contains older turns. Keep the boundary on the user row's stable UUID so
// it survives the final snapshot, which releases the live trace.
function recordSteerPositions(rows, turn) {
  const trace=reviewState.toolTrace
  if(!turn?.tid||turnState.active!==turn||trace?.turn!==turn||!trace.telemetry?.calls?.size)return
  let through=0
  for(let i=0;i<rows.length;i++){
    const row=rows[i]
    if(row.isMeta||row.isSynthetic||row.agentId||row.agent_id)continue
    if(row.role==='assistant'){
      for(const tool of row.toolUses||[]){
        const seq=trace.telemetry.calls.get(tool?.tool_use_id)?.seq
        if(Number.isSafeInteger(seq)&&seq>through)through=seq
      }
    }else if(through&&row.role==='user'&&row.uuid&&row.text?.trim()&&!row.toolResults?.length&&
             !turnState.metadata.has(row.uuid)){
      remember(row,i,{steer:{turn:turn.tid,through}})
    }
  }
}
// An assistant update followed by a tool belongs to the process. Never
// infer this from wording, or fold an unconfirmed last answer on the phone.
function processRows(rows,views) {
  const out=new Map(),calls=reviewState.toolTrace?.telemetry?.calls
  let turn,after,last=-1
  for(let i=0;i<rows.length;i++){
    const r=rows[i],view=views.get(i)
    if(r.role==='user'&&!r.toolResults?.length){
      turn='cc-'+i;after=undefined;last=-1
      continue
    }
    if(r.isMeta||r.isSynthetic||r.agentId||r.agent_id)continue
    if(r.role==='assistant'&&r.text?.trim()){
      last=i
      out.set(i,{kind:'answer',turn,after})
    }
    for(const call of r.role==='assistant'?r.toolUses||[]:[]){
      const seq=calls?.get(call?.tool_use_id)?.seq
      if(seq)after='cc-'+seq
      if(last>=0&&!['AskUserQuestion','SendUserFile','mcp__ccd_turn__wrap_up','mcp__ccd_turn__update_plan'].includes(call?.tool))
        out.get(last).kind='note'
    }
    if(view){
      const seq=calls?.get(view.id)?.seq
      out.set(i,{kind:'view',turn,after:seq?'cc-'+seq:after,viewed:view.images.length})
    }
  }
  return out
}
async function history($, before, limit, imageKey, taskReports, owner, delivered, widgets, process, steerPosition) {
  const turn=turnState.active
  const rows=await transcript($)
  if(!Array.isArray(rows))throw Error('No transcript')
  if(steerPosition)recordSteerPositions(rows,turn)
  let i=before?Math.min(before,rows.length):rows.length
  const views=process?new Map():undefined
  const images=imageKey?await pageImages($,rows,i,limit,views):undefined
  const activity=views?processRows(rows,views):undefined
  let proposals=[]
  if(!cfg.launch&&taskReports)try{proposals=proposalRows(rows)}catch{}
  const deliveries=!cfg.launch&&delivered?new Map():undefined
  const visuals=!cfg.launch&&widgets?new Map():undefined
  const cards=turnCards(rows,new Set(proposals.map(p=>p.step)),deliveries,visuals)
  // Leave space for the page and other metadata in the 2 MiB local RPC.
  // Count escaped JSON units, including up to three UTF-8 bytes per unit.
  let remaining=384*1024
  const entries=[]
  let bytes=0,more=false
  while(i>0) {
    const row=rows[--i]
    const marker=activity?.get(i)
    const view=marker?.kind==='view'
    const imageOnly=!view&&images?.has(i)&&!row.text?.trim()
    const delivery=deliveries?.get(i)
    const visual=visuals?.get(i)
    if(!['user','assistant'].includes(row.role)||!row.text?.trim()&&!view&&!imageOnly&&!delivery&&!visual)continue
    if(entries.length>=limit||bytes>=20000){more=true;break}
    if(visual){
      const cost=JSON.stringify(visual).length+16
      if(cost>remaining&&entries.length){more=true;break}
      if(cost<=remaining){widgets[i]=visual;remaining-=cost}
    }
    const text=view?'':imageOnly?'[Image]':row.text?.trim()?row.text.slice(0,12000).replace(/[\ud800-\udbff]$/,''):
      delivery?delivery.caption||'[File]':widgets?.[i]?'':'[Visualization]'
    if(delivery){
      const paths=[]
      for(const path of delivery.files){
        if(bytes+path.length>48000)break
        paths.push(path)
        bytes+=path.length
      }
      if(paths.length)delivered[i]=paths
    }
    bytes+=text.length
    const tag=turnState.metadata.get(row.uuid||i)
    const info=tag&&row.role===tag.role&&tag.end===row.text.slice(-96)&&(!tag.info.steer||steerPosition)?tag.info:{}
    const progress=cards.get(i)
    if(progress)bytes+=JSON.stringify(progress).length
    const tagProcess=marker&&(marker.kind==='answer'||!delivery&&!visual&&!progress)?{process:marker}:{}
    entries.unshift({...tagProcess,...(view?{intermediate:true}:{}),...(imageOnly?{imageOnly}:{}),...(progress?{progress}:{}),step:i,role:view?'assistant':row.role,text,truncated:!imageOnly&&text.length<(row.text?.length||0),...info})
  }
  if(images){
    await sendPageImages($,imageKey,entries,images)
    for(const e of entries)delete e.imageOnly
  }
  if(taskReports)try{
    taskReports.push(...await proposalReports($,proposals,entries,owner))
  }catch{} // A missing or malformed optional card cannot hide ordinary history.
  return {session_id:sessionState.me.id,entries,more}
}

export { beginObservation, history, observedMS, processRows, recordAnswer, recordSteerPositions, transcript }
