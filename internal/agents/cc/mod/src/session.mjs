import { bridgeState, cfg, creationState, modelStore, planState, questionState, reviewState, sessionState, taskState, turnState } from './state.mjs'
import { emit } from './transport.mjs'
import { attachSpare, findProject, same, spareRoot, syncProjects } from './binding.mjs'
import { modelChoices } from './models.mjs'
import { beginObservation } from './history.mjs'
import { closeNative, nativeHooks, restoreNative } from './native.mjs'
import { poll, startHeartbeat, stopHeartbeat } from './heartbeat.mjs'
import { commandTurn } from './composer.mjs'

async function onSessionStart($,e,next){
  turnState.prediction?.abort()
  turnState.prediction=turnState.hostCommand=sessionState.commandRegistration=undefined
  modelStore.gatewayCache=modelStore.desktopMenu=creationState.preparing=undefined
  modelStore.gatewayLevels=modelStore.usedGateway=modelStore.gatewayRoute=undefined
  taskState.tree=null;taskState.taskSupport=undefined;taskState.stoppedTasks.clear()
  sessionState.noImages=undefined
  sessionState.management=sessionState.nextManagement=undefined
  sessionState.identified=false;sessionState.identityCheck=undefined
  modelStore.models=null;modelStore.baseline=null;modelStore.startModels=null;modelStore.modelState=null;creationState.creation=null;creationState.createTargets=[]
  planState.planCheck=planState.exitDisplay=null
  modelStore.skillGate=null;modelStore.skillRow=null
  planState.planReminder=null
  planState.desktopCheck=null;planState.modeFlight=null
  questionState.question=null
  reviewState.review=null
  reviewState.toolTrace=null
  reviewState.submittedPrompt=undefined
  reviewState.reviewPrompts=false
  reviewState.nativeReviews=reviewState.nativeScopes=reviewState.nativeIdleSent=false
  reviewState.desktopWaitEnabled=false
  reviewState.nativeReview=reviewState.restoredTurn=null
  creationState.child=null
  stopHeartbeat()
  sessionState.workspace=null;sessionState.sid=null;sessionState.discovery=null;sessionState.spare=null;bridgeState.ticks=0
  sessionState.me=null;turnState.last=null;turnState.lastAnswer=null;turnState.active=null;turnState.pending=null;turnState.observation=null;turnState.metadata.clear()
  const p=findProject(e.cwd)
  if(!p&&cfg.userPlugin&&!cfg.launch&&spareRoot(e.cwd)){
    sessionState.spare={}
    return next(e)
  }
  const discover=cfg.userPlugin&&cfg.discoverProjects&&!cfg.launch
  if(!p&&!discover||!cfg.userPlugin&&p.id!==cfg.local)return next(e)
  sessionState.workspace=p
  sessionState.sid=await $.session.id()
  if(discover){
    sessionState.discovery={cwd:e.cwd,sid:sessionState.sid,attempts:0}
    if(!sessionState.workspace)await syncProjects($,sessionState.discovery)
  }
  if(cfg.launch){
    // The launcher supplies the expected engine UUID. CLI sessions never
    // call Desktop tools, submit prompts on their own, or claim local_ IDs.
    if(!cfg.launch.instance||sessionState.sid!==cfg.launch.session||!same(await $.session.root(),p.path)){
      sessionState.workspace=null
      return next(e)
    }
    sessionState.me={id:'cli_'+sessionState.sid,project:p.id}
    if(cfg.launch.interrupted)turnState.last={tid:cfg.launch.interrupted,state:'cancelled',step:-1}
    sessionState.identified=true
    if(cfg.launch.probe){
      await emit($,'catalog',{models:await modelChoices($)})
      sessionState.workspace=null
      return next(e)
    }
  }
  if(sessionState.workspace&&nativeHooks)await restoreNative($)
  startHeartbeat($)
  return next(e)
}
async function onTurnStart($,e,next){
  const warming=sessionState.spare&&!e.agentId
  if(warming&&!await attachSpare($,sessionState.spare))return next(e)
  if(sessionState.workspace&&!e.agentId){
    turnState.prediction?.abort()
    // A delayed idle sample must never retire this or any later turn.
    reviewState.nativeIdleSent=true
    if(reviewState.nativeReview)await closeNative($,reviewState.nativeReview)
    reviewState.restoredTurn=null
    planState.planCheck=planState.exitDisplay=null
    questionState.question=null
    const row=modelStore.skillRow
    modelStore.skillRow=null
    const own=row||(turnState.pending&&!turnState.pending.skill&&e.text===turnState.pending.text?turnState.pending:null)
    const t={tid:e.turnId,state:'running',remote:!!own,model:own?.model||'',effort:own?.effort||''}
    modelStore.skillGate=row?{turn:t,key:row.key,answered:row.skill.expired===true,
      valid:row===turnState.pending&&!row.skill.expired&&!!row.skill.uuid&&row.skill.rendered===true&&e.text===row.text}:null
    if(own?.firstGate){
      t.firstKey=own.key
      if(own.firstBase)t.firstBase=own.firstBase
      if(own.firstMode)t.firstMode=own.firstMode
    }
    turnState.active=t
    reviewState.toolTrace={turn:t,running:0,prompt:reviewState.submittedPrompt}
    reviewState.submittedPrompt=undefined
    if(cfg.stopAll)taskState.tree={turn:t,jobs:new Map(),running:new Set()}
    if(own===turnState.pending)turnState.pending=null
    turnState.last=null
    turnState.lastAnswer=null
    turnState.sequence=0
    turnState.observation=null
    const start=await beginObservation($,e.text)
    if(turnState.active!==t)return next(e)
    turnState.observation=start
    if(warming){
      // Negotiate native review before the first tool call. Leave model
      // discovery to the regular timer, off the user's first request.
      startHeartbeat($)
      await poll($,true)
    }else if(sessionState.me){
      await emit($,'turn',{turn:t})
      commandTurn(e)
      // A marked first prompt may have attached a spare before turn.start.
      if(t.firstKey)await poll($,true)
    }
  }
  return next(e)
}

export { onSessionStart, onTurnStart }
