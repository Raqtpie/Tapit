import { bridgeState, cfg, creationState, modelStore, planState, questionState, reviewState, sessionState, taskState, turnState } from './state.mjs'
import { emit, rpc } from './transport.mjs'
import { bound, catalog, descriptor, get, same, syncProjects } from './binding.mjs'
import { schedulePlanExit } from './plans.mjs'
import { firstModes, permissionMode, scheduleSetting } from './permissions.mjs'
import { safeModel } from './catalog.mjs'
import { firstChoices, modelChoices, readModel } from './models.mjs'
import { allowedTargets, detach } from './creation.mjs'
import { canReportDesktopWait, freshIdle, nativeHooks, nativeStatus, readDesktopWait } from './native.mjs'
import { supportsStop } from './tasks.mjs'
import { managementPoll } from './management.mjs'
import { execute } from './commands.mjs'
import { promptSuggestionReport } from './composer.mjs'
import { sampleTelemetry } from './telemetry.mjs'

async function poll($,initialTurn=false) {
  if(bridgeState.busy||creationState.preparing)return
  bridgeState.busy=true
  // Invalidate the previous step's CLI check even if this poll fails.
  if(cfg.launch)bridgeState.deltaPulse={}
  try {
    if(sessionState.discovery&&(!sessionState.workspace||bridgeState.ticks%16===0)){
      const d=sessionState.discovery
      if(d.retired){stopHeartbeat();sessionState.workspace=null;return}
      if(!sessionState.workspace&&d.attempts++%4!==0)return
      const synced=await syncProjects($,d)
      if(d!==sessionState.discovery||!sessionState.workspace||creationState.preparing)return
      // A resumed checkout needs fresh proof when its Desktop row differs.
      // Retry discovery before offering another command to this engine.
      if(!synced&&d.binding&&!same(d.binding.listed,sessionState.workspace.path))return
    }
    const self=sessionState.me,engine=sessionState.sid,verified=await bound($)
    if(!verified)planState.exitDisplay=null
    let mode=verified?await permissionMode($):undefined
    if(verified&&reviewState.nativeReview&&!mode)mode=await permissionMode($)
    if(!initialTurn&&verified&&(!modelStore.models||bridgeState.ticks%8===0)){
      const full={rows:[]}
      const choices=await modelChoices($,false,full)
      let selected,first=[],targets=[]
      try{
        if(cfg.launch){
          const model=await $.session.model()
          if(safeModel(model))selected={model}
        }else{
          const row=await get($,'self')
          selected=await readModel($,row,choices)
          if(cfg.create&&!row.isRunning&&row.sessionId===self.id&&descriptor(row)?.project===self.project&&
             (!row.cliSessionId||row.cliSessionId===engine)){
            targets=await allowedTargets($,mode)
            if(targets.length)first=await firstChoices($,row,choices,full)
            // Scoped to the authorized Desktop registration. The bridge
            // intersects these opaque IDs with its own current project set.
            if(selected&&first.length&&cfg.projects.length>1)selected.startProjects=targets
            if(selected&&full.gated&&first.length){
              selected.firstGate=true
              if(cfg.discoverProjects)selected.worktree=true
              const modes=await firstModes($,mode)
              if(modes.length)selected.startPermissions=modes
              if(full.omitted&&!selected.effort){
                selected.startExtra=full.omitted
                const offered=new Set(first.map(m=>m.id))
                first=full.rows.filter(m=>offered.has(m.id))
              }
            }
          }
        }
      }catch{}
      if(self!==sessionState.me||engine!==sessionState.sid||!await bound($))return
      modelStore.models=choices;modelStore.modelState=selected;modelStore.startModels=first;creationState.createTargets=targets
      modelStore.usedGateway=full.gateway
    }
    if(!initialTurn&&cfg.stopAll&&verified&&(taskState.taskSupport===undefined||bridgeState.ticks%40===0))taskState.taskSupport=await supportsStop($)
    if(self!==sessionState.me||engine!==sessionState.sid)return
    const management=verified&&!initialTurn?await managementPoll($):undefined
    if(self!==sessionState.me||engine!==sessionState.sid)return
    // nativePending may outlive an answered dialog while its command is
    // running. The bridge gives a live actionable card precedence.
    const observed=turnState.active
    const waiting=verified&&!initialTurn&&canReportDesktopWait(observed)&&await readDesktopWait($,observed)
    if(self!==sessionState.me||engine!==sessionState.sid)return
    const report=verified&&questionState.question?.turn===turnState.active&&!questionState.question?.signal?.aborted&&!questionState.question?.confirm?questionState.question?.report:undefined
    const checked=reviewState.review
    const pendingCall=verified&&reviewState.review&&reviewState.review.turn===turnState.active&&!reviewState.review.signal?.aborted&&
      mode?.version===reviewState.review.version&&mode?.value===reviewState.review.mode?reviewState.review.call:undefined
    // The first unbound poll returns no capabilities. During a reload the
    // first *bound* heartbeat must already report a verified, surviving wait.
    const witness=reviewState.nativeReview
    const pulse=(reviewState.nativeReviews||witness?.restored)&&verified?await nativeStatus($,mode):undefined
    const telemetry=verified&&observed===turnState.active?await sampleTelemetry($,observed):undefined
    if(self!==sessionState.me||engine!==sessionState.sid||pulse?.nativeIdle&&!freshIdle()||
       pulse?.nativePending&&(witness!==reviewState.nativeReview||witness.restored&&turnState.active))return
    const heartbeat=await rpc($,'poll',{self,management,path:sessionState.discovery&&self?sessionState.workspace?.path:undefined,canSteer:!!(verified&&!cfg.launch&&reviewState.canGuardSteer),turn:turnState.active||turnState.last,mode,models:verified?modelStore.models:[],
      canPanel:verified,sideCatalog:verified&&!cfg.launch,childCatalog:verified&&!cfg.launch,canCommands:verified&&!cfg.launch,
      canPromptSuggestion:verified&&bridgeState.canPromptSuggestion,promptSuggestion:promptSuggestionReport(verified),
      promptSignals:verified?bridgeState.promptSignals:undefined,
      modelState:verified&&modelStore.modelState?{...modelStore.modelState,writable:!!modelStore.modelState.writable&&!planState.modeFlight&&!turnState.pending&&!turnState.active}:undefined,
      gatewayLevels:verified?modelStore.usedGateway:undefined,
      creationNotes:cfg.create&&!cfg.launch&&verified&&mode&&creationState.creation?.version===mode.version&&!planState.modeFlight&&!turnState.pending&&!turnState.active&&!creationState.child&&!questionState.question?creationState.creation.notes:undefined,
      createTargets:cfg.create&&!cfg.launch?(verified&&mode&&creationState.creation?.version===mode.version&&!planState.modeFlight&&!turnState.pending&&!turnState.active&&!creationState.child&&!questionState.question?creationState.createTargets||[]:[]):undefined,
      startModels:verified&&!planState.modeFlight&&!turnState.active&&!turnState.pending&&!creationState.child?modelStore.startModels:[],question:report,pendingCall,stopAll:verified&&taskState.taskSupport||undefined,
      desktopWait:waiting&&canReportDesktopWait(observed)||undefined,...pulse,...(observed===turnState.active?telemetry:undefined)})
    if(report&&report===questionState.question?.report&&!report.draftID&&questionState.question.turn===turnState.active&&!questionState.question.signal?.aborted&&
       !questionState.question.confirm&&self===sessionState.me&&engine===sessionState.sid&&typeof heartbeat.questionDraft==='string'&&
       /^[a-f0-9]{8}-[a-f0-9]{4}-4[a-f0-9]{3}-[89ab][a-f0-9]{3}-[a-f0-9]{12}$/.test(heartbeat.questionDraft)){
      report.draftID=heartbeat.questionDraft
    }
    if(!heartbeat.op){
      const epoch=verified&&typeof heartbeat.promptEpoch==='string'?heartbeat.promptEpoch:undefined
      if(epoch!==bridgeState.promptEpoch){
        turnState.promptHint=undefined
        bridgeState.promptSignals=epoch&&bridgeState.canPromptSuggestion?{epoch,received:false,shown:false}:undefined
      }
      bridgeState.promptEpoch=epoch
      // This is an intersection with the current engine's own choices.
      // Never use a returned map to add routes to the picker.
      if(!cfg.launch&&cfg.userPlugin&&verified&&self===sessionState.me&&engine===sessionState.sid){
        const levels=heartbeat.gatewayLevels
        const next=levels&&typeof levels==='object'&&!Array.isArray(levels)
          ? {sid:engine,active:modelStore.modelState?.model,levels}:undefined
        if(JSON.stringify(next)!==JSON.stringify(modelStore.gatewayLevels)){
          modelStore.gatewayLevels=next
          modelStore.models=null
        }
      }
      reviewState.desktopWaitEnabled=!cfg.launch&&verified&&self===sessionState.me&&engine===sessionState.sid&&heartbeat.desktopWait===true
      reviewState.reviewPrompts=heartbeat.reviewPrompts===true
      reviewState.nativeReviews=nativeHooks&&heartbeat.nativeReviews===true
      reviewState.nativeScopes=reviewState.nativeReviews&&heartbeat.nativeScopes===true
      if(pulse?.nativeIdle&&reviewState.nativeReviews)reviewState.nativeIdleSent=true
    }
    if(heartbeat.retire){stopHeartbeat();sessionState.workspace=null;sessionState.me=null;turnState.pending=null;turnState.active=null;turnState.lastAnswer=null;turnState.observation=null;turnState.metadata.clear();return}
    bridgeState.ticks++
    if(creationState.preparing)return
    if(!cfg.launch&&(!sessionState.me||heartbeat.refresh||bridgeState.ticks%40===0)){
      try{await rpc($,'index',await catalog($))}catch{}
    }
    if(!sessionState.me)return
    // Do not wake a reconnect during identify(): that lookup deliberately
    // drops the old binding while it verifies the Desktop session again.
    if(checked&&checked===reviewState.review){
      if(pendingCall!==checked.call||checked.sid!==sessionState.sid||checked.id!==sessionState.me.id)checked.invalid=true
      else if(sessionState.identified)checked.pulses++
    }
    if(verified&&turnState.lastAnswer&&heartbeat.replay===turnState.last?.tid)await emit($,'end',{turn:turnState.last,...turnState.lastAnswer})
    if(heartbeat.op){
      if(heartbeat.op==='exitPlan'){
        if(!schedulePlanExit($,heartbeat))await emit($,'plan/done',{key:heartbeat.key,ok:false})
        return
      }
      if(['desktopMode','desktopModel'].includes(heartbeat.op)&&scheduleSetting($,heartbeat))return
      let result
      try {
        const outcome=await execute($,heartbeat)
        result={...outcome,ok:outcome?.notSubmitted!==true}
      }
      catch { result={ok:false} }
      if(result.deferred)return
      await emit($,'ack',{key:heartbeat.key,...result})
      // A nested result can wake the parent. Don't wait for the first
      // reply, and don't delay acknowledgment on the optional detach.
      if(heartbeat.op==='create'&&result.ok&&creationState.child)await detach($)
    }else if(creationState.child&&bridgeState.ticks%4===0)await detach($)
  }catch{
    turnState.promptHint=bridgeState.promptEpoch=bridgeState.promptSignals=undefined
    planState.exitDisplay=null;reviewState.desktopWaitEnabled=false
  }finally{bridgeState.busy=false}
}

// Current engines return a cancellation handle. Older engines return
// the disposer itself. Neither should keep polling a retired binding.
function stopHeartbeat() {
  turnState.promptHint=bridgeState.promptEpoch=bridgeState.promptSignals=undefined
  const timer=bridgeState.timer
  bridgeState.timer=null
  if(typeof timer==='function')timer()
  else timer?.cancel()
}

function startHeartbeat($) {
  if(!bridgeState.timer)bridgeState.timer=$.clock.every(250,()=>poll($))
}

export { poll, startHeartbeat, stopHeartbeat }
