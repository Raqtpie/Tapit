import { reviewState, sessionState, turnState } from './state.mjs'
import { emit, rpc } from './transport.mjs'
import { bound } from './binding.mjs'
import { permissionMode } from './permissions.mjs'
import { localEdit, matches, project } from './inputs.mjs'

// Same shape as pendingToken on the private bridge. The initial wait and
// the final receipt must both belong to this live invocation.
const reviewToken=/^[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}\.[0-9a-f]{64}$/

// Only the actual classic.PermissionRequest callback can enter this wait.
// A missing or invalid response must leave that callback unanswered.
async function reviewPrompt($,e,next,t,call,ask,policy,promptSlot){
  const input=project(e.tool,e.input)
  if(!input)return
  const current={turn:t,call,promptSlot,signal:next.signal,version:policy.version,mode:policy.value,id:sessionState.me.id,sid:sessionState.sid,pulses:0}
  const slot=reviewState.toolTrace?.last
  if(slot?.eligible&&slot.call===call&&slot.tool===e.tool)slot.review=current
  reviewState.review=current
  ask.hostManaged=true
  ask.review={}
  try{
    for(let i=0;turnState.active===t&&reviewState.review===current&&!current.invalid&&!next.signal?.aborted;i++){
      let reply
      try{reply=await rpc($,'ask',ask,6500)}catch{
        if(ask.review.token&&await resumeReview($,current,next.budget?.remainingMs))continue
        return
      }
      if(reply.retire||reply.refused)return
      if(reply.tid!==t.tid||reply.call!==call||reply.sid!==sessionState.sid)return
      if(!i){
        if(reply.choice!=='wait'||typeof reply.token!=='string'||!reviewToken.test(reply.token))return
        ask.review.token=reply.token
        current.negotiated=true
        continue
      }
      if(reply.token!==ask.review.token)return
      if(reply.choice==='retry'){
        if(await resumeReview($,current,next.budget?.remainingMs))continue
        return
      }
      if(reply.choice==='wait')continue
      current.terminal=true
      if(!['once','deny'].includes(reply.choice)||turnState.active!==t||reviewState.review!==current||current.invalid||next.signal?.aborted)return
      const fresh=await permissionMode($)
      if(fresh?.version!==current.version||fresh?.value!==current.mode)return
      if(ask.edit&&(!localEdit(e.input)||e.input.file_path!==ask.path||e.input.old_string!==ask.old||
         e.input.new_string!==ask.content))return
      if(!ask.edit&&(e.input.file_path!==ask.path||e.input.content!==ask.content))return
      if(!await bound($)||next.signal?.aborted||current.invalid||turnState.active!==t||reviewState.review!==current||
         !matches(e.tool,input,e.input))return
      // Never retry a terminal decision. The bridge has already consumed
      // its pending marker, even if this receipt is lost in transport.
      const received=await emit($,'ask',{...ask,review:{token:ask.review.token,received:reply.choice}})
      if(received.choice!=='received'||received.token!==ask.review.token||received.call!==call||
         received.sid!==sessionState.sid||received.tid!==t.tid)return
      if(!matches(e.tool,input,e.input))return
      if(!promptSlot.screen||promptSlot.finished||current.invalid||next.signal?.aborted||
         reviewState.review!==current||promptSlot!==reviewState.toolTrace?.last||turnState.active!==t)return
      promptSlot.answered=reply.choice
      return reply.choice
    }
  }finally{if(reviewState.review===current)reviewState.review=null}
}
async function resumeReview($,current,remaining) {
  const pulse=current.pulses
  // This grace is only for a broken local socket. A disconnected phone
  // costs no retries and a healthy long poll has no Tapit duration limit.
  // clock.sleep counts against the host's own 10 s or 40 s hook budget.
  // Reserve time for a receipt and fail closed on hosts with less time left.
  const grace=Number.isFinite(remaining)?Math.min(60000,remaining-500):60000
  for(let waited=0;waited<grace;waited+=200){
    if(reviewState.review!==current||current.invalid||current.signal?.aborted||turnState.active!==current.turn||
       current.sid!==sessionState.sid||current.id!==sessionState.me?.id)return false
    if(current.pulses>pulse&&await bound($))return true
    await $.clock.sleep(200)
  }
  return false
}

export { reviewPrompt }
