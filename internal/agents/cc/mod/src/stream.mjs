import { modelStore, reviewState, sessionState, taskState, turnState } from './state.mjs'
import { boundedAnswer, emit, rpc } from './transport.mjs'
import { bound, identify } from './binding.mjs'
import { verifyFirstMode } from './permissions.mjs'
import { safeModel } from './catalog.mjs'
import { observedMS, recordAnswer, recordSteerPositions, transcript } from './history.mjs'
import { closeNative } from './native.mjs'
import { open } from './deltas.mjs'
import { beginToolStep, finishToolStep, maxToolSteps, reconcileTools, sampleTelemetry } from './telemetry.mjs'

async function* onStep($,e,next){
  const t=turnState.active
  if(taskState.tree?.stopping&&taskState.tree.turn===t&&(e.turnId===t.tid||taskState.tree.jobs.has(e.agentId)))await $.clock.sleep(400)
  if(e.agentId||!t||t.tid!==e.turnId)return yield* next(e)
  if(modelStore.skillGate?.turn===t){
    const gate=modelStore.skillGate
    if(!gate.answered&&gate.valid&&e.index===0&&e.effort===t.effort&&await bound($)){
      gate.answered=true
      try{
        const reply=await rpc($,'ack',{key:gate.key,ok:true})
        gate.accepted=!!reply&&!reply.retire&&modelStore.skillGate===gate&&turnState.active===t
      }catch{}
    }
    if(!gate.accepted){
      if(!gate.answered){gate.answered=true;await emit($,'ack',{key:gate.key,ok:false})}
      return {turnId:e.turnId,index:e.index,answer:'',toolUses:[],stopReason:null,usage:null}
    }
  }
  const step=t.model?{...e,model:t.model,...(t.effort?{effort:t.effort}:{})}:e
  if(t.firstKey){
    const key=t.firstKey
    let accepted=false
    try{
      if(e.index===0&&e.model===t.model&&(!t.effort||(t.firstBase||t.effort)===e.effort)&&await bound($)){
        const mode=await verifyFirstMode($,t.firstMode)
        if(t!==turnState.active)throw Error('Turn changed')
        const checkout=sessionState.discovery?.binding?.worktree
        if(checkout&&((await identify($)).detached!==true||!await bound($)))throw Error('Checkout changed')
        const ok=await rpc($,'first/step',{key,path:checkout?sessionState.workspace?.path:undefined,tid:t.tid,mode,
          turnEffort:t.firstBase?step.effort:undefined,modelState:{model:e.model,effort:e.effort}},checkout?5100:undefined)
        accepted=!!ok&&!ok.retire&&(!checkout||await bound($))&&(!mode||!!await verifyFirstMode($,mode))&&turnState.active===t
      }
    }catch{}
    if(!accepted){
      await emit($,'first/cancel',{key})
      return {turnId:e.turnId,index:e.index,answer:'',toolUses:[],stopReason:null,usage:null}
    }
    delete t.firstKey
    delete t.firstMode
    delete t.firstBase
  }
  if(modelStore.skillGate?.turn!==t)modelStore.baseline={model:e.model,effort:e.effort}
  t.requested=safeModel(step.model)?step.model:''
  // A rewritten effort can be lowered by the engine. turn.complete.usage
  // reports its actual model, but not its resulting effort.
  t.level=!t.model&&typeof step.effort==='string'?step.effort:''
  await beginToolStep($,t)
  const stream=next(step),deltas=open($,t),tools=[]
  try{
    for(;;){
      const piece=await stream.next()
      if(piece.done){
        finishToolStep(t,step,tools,piece.value)
        return piece.value
      }
      const v=piece.value
      if(v.kind==='text')deltas.push(v.text)
      if(v.kind==='tool'){
        tools.push({id:v.id,name:v.name})
        if(tools.length>maxToolSteps)tools.shift()
      }
      yield v
    }
  }finally{await deltas.finish()}
}
async function onComplete($,e,next){
  if(!e.agentId&&!turnState.active&&!turnState.last&&!turnState.pending&&reviewState.restoredTurn&&reviewState.restoredTurn.tid===e.turnId){
    const n=reviewState.restoredTurn
    try{
      if(!sessionState.me||!sessionState.identified)await identify($)
      if(n.id===sessionState.me?.id&&n.sid===sessionState.sid&&n.project===sessionState.workspace?.id&&await bound($)&&
         reviewState.restoredTurn===n&&!turnState.active&&!turnState.last&&!turnState.pending){
        turnState.active={tid:n.tid,state:'running'}
        reviewState.restoredTurn=null
      }
    }catch{}
  }
  if(sessionState.workspace&&!e.agentId&&turnState.active?.tid===e.turnId){
    const t=turnState.active,start=turnState.observation
    if(reviewState.nativeReview)await closeNative($,reviewState.nativeReview)
    const end=await observedMS($)
    if(turnState.active!==t)return next(e)
    const state=e.isAborted?'cancelled':e.answer?'completed':'failed'
    const model=safeModel(e.usage?.model)?e.usage.model:''
    let step=-1
    try {
      const rows=await transcript($)
      reconcileTools(t,rows)
      if(Array.isArray(rows))recordSteerPositions(rows,t)
      if(turnState.active===t&&Array.isArray(rows))for(let i=rows.length-1;i>=0;i--){
        if(rows[i].role==='user'&&rows[i].text)break
        if(rows[i].role==='assistant'&&rows[i].text){
          step=i
          recordAnswer(rows,i,{model,effort:t.level},e,start,end)
          break
        }
      }
    }catch{}
    if(turnState.active!==t)return next(e)
    const telemetry=await sampleTelemetry($,t,state)
    if(turnState.active!==t)return next(e)
    turnState.lastAnswer={...boundedAnswer(e.answer||''),...telemetry}
    turnState.last={tid:t.tid,state,step,requested:t.requested,level:t.level,reported:model,snapshot:!!e.answer}
    if(state==='completed'&&reviewState.toolTrace?.turn===t&&reviewState.toolTrace.running===0&&reviewState.toolTrace.last?.expired&&
       reviewState.toolTrace.last.failed&&reviewState.toolTrace.last.batch){
      turnState.last.approvalExpired=true
      turnState.last.expiredCall=reviewState.toolTrace.last.call
    }
    reviewState.toolTrace=null
    modelStore.skillGate=null
    turnState.active=null
    turnState.observation=null
    if(sessionState.me)await emit($,'end',{turn:turnState.last,...turnState.lastAnswer})
  }
  return next(e)
}

export { onComplete, onStep }
