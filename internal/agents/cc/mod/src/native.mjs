import { cfg, planState, questionState, reviewState, sessionState, turnState } from './state.mjs'
import { emit, rpc } from './transport.mjs'
import { bound, localID } from './binding.mjs'
import { askUser } from './questions.mjs'
import { deleteTool, deletionCall } from './management.mjs'
import { beginTool, finishTool } from './telemetry.mjs'

const nativeHooks=cfg.userPlugin&&!cfg.launch&&!!(cfg.writeRoot||cfg.editRoot||cfg.commandRoot||
  cfg.dynamicDirectories||cfg.sessionReadRoot||cfg.webFetchApprovals===true)
// Keep explicit project grants distinct from live native file offers.
const scopeProjects=nativeHooks&&Array.isArray(cfg.projects)?
  cfg.projects.filter(p=>p.id!=='@general'&&p.scopeIdentity).map(({id,path})=>({id,path})):[]
const nativeKey={plugin:'tapit-cc',key:'nativeReviewIDs'}
// PermissionRequest has no tool ID. Withhold repeated input on this turn
// even if the first call has finished. Keep bounded, in-memory comparison
// values only. A collision can only leave an extra prompt on the Desktop.
function firstNativeInput(trace,e) {
  if(!trace||!e.input)return false
  const v=e.input
  const data=JSON.stringify([e.tool,typeof v.file_path==='string'?v.file_path.replace(/^\/private\/tmp\//,'/tmp/'):'',
    v.content,v.old_string,v.new_string,v.command,v.dangerouslyDisableSandbox===true,v.url,v.prompt])
  const seen=trace.seen||(trace.seen=new Set())
  if(seen.size>=256)return false
  let index=0
  for(let i=0;i<data.length;i++)index=(Math.imul(index,31)+data.charCodeAt(i))|0
  if(seen.has(index))return false
  seen.add(index)
  return true
}
function sameNative(n) {
  return n===reviewState.nativeReview&&n.sid===sessionState.sid&&n.id===sessionState.me?.id&&n.project===sessionState.workspace?.id
}
async function closeNative($,n) {
  if(!sameNative(n))return
  reviewState.nativeReview=null
  const close=emit($,'native-close',{tid:n.tid,call:n.call})
  try{await $.state.set(nativeKey,null)}catch{}
  await close
}
async function stageNative($,slot,ask,mode) {
  if(reviewState.nativeReview||!slot?.eligible||slot.finished||slot.staged||slot.signal?.aborted||
      slot!==reviewState.toolTrace?.last||slot.call!==ask.call||reviewState.toolTrace.running!==1||turnState.active!==reviewState.toolTrace.turn)return
  const ids={sid:sessionState.sid,id:sessionState.me.id,project:sessionState.workspace.id,tid:ask.tid,call:ask.call,version:mode.version}
  const n=slot.staged=reviewState.nativeReview={...ids,slot}
  // The external native callback owns the wait. Never block tool.check on
  // the user, substitute a decision here, or repeat a lost registration.
  const ok=await emit($,'native-stage',ask)
  if(!sameNative(n))return
  if(ok?.staged!==true||slot.finished||slot.signal?.aborted||slot!==reviewState.toolTrace?.last||
      reviewState.toolTrace.running!==1||turnState.active!==reviewState.toolTrace.turn||!await bound($))return closeNative($,n)
  // No lasts option: only this live engine may observe IDs across a reload.
  if(sameNative(n))try{await $.state.set(nativeKey,ids)}catch{}
}
async function restoreNative($) {
  try{
    const rec=(await $.state.get(nativeKey))?.value
    if(rec?.sid!==sessionState.sid||!localID.test(rec?.id)||rec.project!==sessionState.workspace?.id||
       !Number.isSafeInteger(rec.version)||rec.version<0||
       ![rec.tid,rec.call].every(x=>typeof x==='string'&&x&&x.length<=256))return
    const {id,project,tid,call,version}=rec
    reviewState.restoredTurn=reviewState.nativeReview={sid:sessionState.sid,id,project,tid,call,version,restored:true}
  }catch{}
}
function freshIdle() {
  return !reviewState.nativeIdleSent&&!reviewState.nativeReview&&!reviewState.restoredTurn&&!turnState.active&&!turnState.last&&!turnState.pending&&!reviewState.review&&!planState.modeFlight
}
function canReportDesktopWait(turn) {
  return reviewState.desktopWaitEnabled&&!cfg.launch&&sessionState.identified&&localID.test(sessionState.me?.id)&&
    !!turn?.tid&&turn===turnState.active&&turn.state==='running'&&turn===reviewState.toolTrace?.turn&&
    !questionState.question&&!planState.modeFlight&&!turnState.pending&&!reviewState.review&&!reviewState.restoredTurn&&
    (!reviewState.toolTrace.running||reviewState.toolTrace.running===1&&reviewState.toolTrace.last?.eligible&&!reviewState.toolTrace.last.finished)
}
async function readDesktopWait($,turn) {
  try{
    const state=(await $.session.info()).state
    // A session-level observation has no tool, target or decision reference.
    // Recheck the binding after the read and never reuse an older sample.
    return state?.status==='waiting'&&state.waitingFor==='permission prompt'&&
      canReportDesktopWait(turn)&&await bound($)
  }catch{return false}
}
async function nativeStatus($,mode) {
  const n=reviewState.nativeReview
  if(n){
    if(!sameNative(n))return
    let waiting=mode?.value==='default'&&mode.version===n.version
    if(n.restored){
      // One failed read during reload does not say the host made a
      // decision. Re-read once, without accepting an earlier observation.
      let state
      for(let i=0;i<2&&waiting&&sameNative(n);i++){
        try{state=(await $.session.info()).state;break}catch{}
      }
      waiting=waiting&&!turnState.active&&!turnState.last&&!turnState.pending&&state?.status==='waiting'&&state.waitingFor==='permission prompt'
    }else waiting=waiting&&turnState.active===reviewState.toolTrace?.turn&&turnState.active?.tid===n.tid&&
      n.slot===reviewState.toolTrace?.last&&reviewState.toolTrace.running===1&&!n.slot.finished&&!n.slot.signal?.aborted
    if(!waiting){await closeNative($,n);return}
    if(sameNative(n))return {pendingCall:n.call,nativePending:true,
      turn:n.restored?{tid:n.tid,state:'running'}:turnState.active}
  }else if(freshIdle()){
    try{
      if((await $.session.info()).state?.status==='idle'&&freshIdle())return {nativeIdle:true}
    }catch{}
  }
}
// Track only the last call, never its input. A later or overlapping tool
// may have resolved the task, so the phone must not suggest resuming it.
async function observeCall($,e,next) {
  if(e.tool===deleteTool)return deletionCall($,e,next)
  const trace=reviewState.toolTrace
  if(!trace||trace.turn!==turnState.active)return e.tool==='AskUserQuestion'?askUser($,e,next):next(e)
  const slot={call:e.tool_use_id,tool:e.tool,signal:next.signal,eligible:!e.agentId&&trace.running===0}
  trace.running++
  trace.last=slot
  const probe=beginTool($,trace,e)
  let result
  try{
    if(reviewState.nativeReview)await closeNative($,reviewState.nativeReview)
    result=await (e.tool==='AskUserQuestion'?askUser($,e,next):next(e))
    // A higher-priority native decision could leave the call successful.
    // An error from the actual checked call is required in addition to timeout.
    slot.failed=!!result?.ref&&result.isError===true
    return result
  }finally{
    trace.running--
    slot.finished=true
    if(slot.staged)await closeNative($,slot.staged)
    if(slot.screen&&reviewState.review?.promptSlot===slot){
      reviewState.review.invalid=true
      reviewState.review=null
    }
    const ask=slot.screen?.ask
    slot.screen=undefined
    // The desktop can answer before the next heartbeat, even in a batch.
    // Revoke the exact pending challenge before this tool.call unwinds.
    if(!slot.answered&&ask?.review?.token){
      try{await rpc($,'review-close',ask,550)}catch{}
    }
    if(probe)await finishTool($,trace,probe,result,slot.signal?.aborted)
  }
}
function observeBatch($,e,next) {
  const slot=reviewState.toolTrace?.last
  if(slot?.expired){
    const calls=e.tool_calls
    if(slot.batch||e.agent_id||!Array.isArray(calls)||calls.length!==1||
       calls[0]?.tool_use_id!==slot.call||calls[0]?.tool_name!==slot.tool)slot.expired=false
    else slot.batch=true
  }
  return next(e)
}

export { canReportDesktopWait, closeNative, firstNativeInput, freshIdle, nativeHooks, nativeStatus, observeBatch, observeCall, readDesktopWait, restoreNative, scopeProjects, stageNative }
