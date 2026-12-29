import { cfg, reviewState, sessionState, turnState } from './state.mjs'
import { currentSteer } from './commands.mjs'
import { bound, same } from './binding.mjs'
import { permissionMode } from './permissions.mjs'
import { reviewPrompt } from './review.mjs'
import { matches } from './inputs.mjs'
import { deleteTool, deletionPre, deletionRequest } from './management.mjs'

async function onSubmit($,e,next){
  const token=turnState.pending,p=token?.skill
  const steer=turnState.steering
  const guiding=!!steer&&!e.agent_id&&e.session_id===steer.cmd.sid&&e.prompt===steer.cmd.text
  const intended=p?.submitted&&!e.agent_id&&e.session_id===sessionState.sid&&e.prompt==='/'+p.name+' '+p.args
  const prior=await next(e)
  // wait:false may otherwise start an unrelated new turn if the original
  // model step finished without a tool. This is the host event that also
  // fires on our own submission. Never change a separate hook's refusal.
  if(guiding&&!prior?.block&&!prior?.preventContinuation&&
     (turnState.steering!==steer||!currentSteer(steer.cmd,steer.t))){
    return {...prior,block:'The original Tapit turn is no longer available.'}
  }
  // Another prompt hook can delay the original command past its
  // delivery deadline. Stop it here, before it creates a history row.
  if(intended&&!prior?.block&&!prior?.preventContinuation&&(turnState.pending!==token||p.expired)){
    reviewState.submittedPrompt=undefined
    return {...prior,block:'This Tapit message expired before delivery.'}
  }
  if(!e.agent_id&&(cfg.writeRoot||cfg.editRoot)){
    // Only the prompt ID goes into the file-approval correlation.
    reviewState.submittedPrompt=sessionState.workspace&&sessionState.sid&&e.session_id===sessionState.sid&&typeof e.prompt_id==='string'&&
      e.prompt_id.length>0&&e.prompt_id.length<=128&&e.cwd&&same(e.cwd,sessionState.workspace.path)&&
      !prior?.block&&!prior?.preventContinuation&&!next.signal?.aborted?e.prompt_id:undefined
  }
  return prior
}
async function onPreTool($,e,next){
  if(e.tool===deleteTool)return deletionPre($,e,next)
  const slot=reviewState.toolTrace?.last
  // 2.1.348 passes a ToolCallEnvelope here. If a newer host also
  // supplies session/prompt identity, both must agree.
  if(slot?.eligible&&!slot.finished&&slot.call===e.tool_use_id&&slot.tool===e.tool&&
     ((!('session_id' in e)&&!('prompt_id' in e))||(e.session_id===sessionState.sid&&e.prompt_id===reviewState.toolTrace.prompt))&&
     !e.agentId&&next.origin?.plugin==='engine')slot.prechecked=true
  return next(e)
}
async function onRequest($,e,next){
  if(e.tool_name===deleteTool)return deletionRequest($,e,next)
  // Capture the slot before yielding. The classic event has no tool_use_id.
  const slot=reviewState.toolTrace?.last,checked=slot?.screen
  const prior=await next(e)
  const live=()=>checked&&slot.screen===checked&&!slot.finished&&!slot.signal?.aborted&&slot===reviewState.toolTrace?.last&&
    reviewState.toolTrace.running===1&&turnState.active===checked.t&&!next.signal?.aborted&&sessionState.sid===checked.sid&&
    sessionState.me?.id===checked.id&&sessionState.workspace===checked.workspace&&
    e.tool_name===slot.tool&&matches(slot.tool,checked.input,checked.e.input)&&
    matches(slot.tool,checked.input,e.tool_input)
  if(!live()||slot.claimed||reviewState.review||prior?.decision||prior?.block||prior?.preventContinuation||
     next.origin?.plugin!=='engine'||e.agent_id||e.session_id!==sessionState.sid||!e.prompt_id||e.prompt_id!==reviewState.toolTrace.prompt||
     e.permission_mode!=='default'||!e.cwd||!same(e.cwd,sessionState.workspace.path))return prior
  slot.claimed=true
  const mode=await permissionMode($)
  if(!live()||reviewState.review||mode?.value!=='default'||mode.version!==checked.policy.version||!await bound($)||!live()||reviewState.review)return prior
  try{await reviewPrompt($,checked.e,next,checked.t,slot.call,checked.ask,checked.policy,slot)}catch{return prior}
  if(!live()||!slot.answered)return prior
  if(slot.answered==='once')return {...prior,decision:{behavior:'allow'}}
  if(slot.answered==='deny')return {...prior,decision:{behavior:'deny',message:'Denied from Tapit.'}}
  return prior
}

// Only an actual unanswered PermissionRequest can time out. Losing a
// check, a session sample or a transport receipt is not an expiry.
function onRequestFailure($,e,next){
  const trace=reviewState.toolTrace,slot=trace?.last,review=slot?.review
  if(next.error?.kind==='timeout'&&trace?.running===1&&review?.negotiated&&
     !review.invalid&&!review.terminal&&review.turn===turnState.active&&review.promptSlot===slot&&
     slot.eligible&&slot.claimed&&!slot.finished&&slot.call===review.call&&slot.tool===e.tool_name&&
     trace.prompt===e.prompt_id&&sessionState.sid===e.session_id&&
     matches(slot.tool,slot.screen?.input,e.tool_input)){
    slot.expired=true
    review.invalid=true
    if(reviewState.review===review)reviewState.review=null
  }
  return next(e)
}

export { onPreTool, onRequest, onRequestFailure, onSubmit }
