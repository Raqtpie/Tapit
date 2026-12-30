import { cfg, planState, questionState, reviewState, sessionState, turnState } from './state.mjs'
import { emit } from './transport.mjs'
import { bound, desktopAllowed, identify } from './binding.mjs'
import { enterPlan } from './plans.mjs'
import { sendEffort } from './effort.mjs'
import { canSelect } from './models.mjs'
import { currentSuggestion } from './progress.mjs'
import { dispatchProposal } from './suggested.mjs'
import { history, transcript } from './history.mjs'
import { manageDesktop } from './management.mjs'
import { spawn } from './creation.mjs'
import { answerQuestion } from './questions.mjs'
import { stopTree } from './tasks.mjs'
import { readPanel } from './panel.mjs'
import { composerCommand } from './composer.mjs'

function currentSteer(cmd,t) {
  return !cfg.launch&&!!t&&t===turnState.active&&t.state==='running'&&t.tid===cmd.tid&&
    cmd.id===sessionState.me?.id&&cmd.sid===sessionState.sid&&!turnState.pending&&
    !planState.modeFlight&&!questionState.question&&!reviewState.review&&!reviewState.nativeReview
}
// wait:false can resolve only after a tool finishes. Keep the poll free for
// Stop, native approvals and stream updates. Never resubmit a late message.
function scheduleSteer($,cmd) {
  const t=turnState.active
  if(!reviewState.canGuardSteer||!currentSteer(cmd,t)||turnState.steering||!cmd.text?.trim()||cmd.text.trim().startsWith('/'))return false
  const active={cmd,t}
  turnState.steering=active
  try{
    $.clock.after(1,async()=>{
      let result={ok:false,notSubmitted:true}
      try{
        if(turnState.steering===active&&await bound($)&&currentSteer(cmd,t)){
          result={ok:false}
          const response=await $.prompt.submit({text:cmd.text,asUser:true,wait:false})
          if(typeof response?.drop==='string'&&response.text===undefined)result={ok:false,notSubmitted:true}
          else if(response?.text===cmd.text&&turnState.active===t)result={ok:true}
        }
      }catch{}finally{
        if(turnState.steering===active)turnState.steering=null
        if(cmd.id===sessionState.me?.id&&cmd.sid===sessionState.sid)await emit($,'ack',{key:cmd.key,...result})
      }
    })
    return true
  }catch{turnState.steering=null;return false}
}
function validateSteer(e){
  const active=turnState.steering
  if(!active||e.origin?.kind!=='plugin'||e.origin.name!=='tapit-cc'||e.text!==active.cmd.text)return true
  return currentSteer(active.cmd,active.t)&&!e.command&&(!e.turnId||e.turnId===active.cmd.tid)
}
async function execute($,cmd) {
  if(cmd.id!==sessionState.me.id||cmd.sid!==sessionState.sid)throw Error('Wrong engine')
  if(planState.modeFlight&&!['history','stopAll','stop','answer'].includes(cmd.op))throw Error('Desktop confirmation pending')
  if(cmd.op==='steer')return scheduleSteer($,cmd)?{deferred:true}:{notSubmitted:true}
  if(cmd.op==='stopAll')return stopTree($,cmd)
  if(cmd.op==='enterPlan')return enterPlan($,cmd)
  if(cmd.op==='answer')return answerQuestion($,cmd)
  if(cmd.op==='stop') {
    if(!turnState.active||turnState.active.tid!==cmd.tid)throw Error('Stale turn')
    await $.turn.abort({turnId:cmd.tid})
    return {}
  }
  const row=await identify($)
  if(cmd.op==='panel')return {panel:await readPanel($,row)}
  if(cmd.op==='fileAccess'){
    if(typeof cmd.text!=='string'||!cmd.text)throw Error('Missing file')
    const check=await $.tool.check({tool:'Read',input:{file_path:cmd.text}})
    if(!desktopAllowed(check)||check.hook||check.plugin||!await bound($))throw Error('Desktop must review')
    return {path:cmd.text}
  }
  if(cmd.op==='history'){
    const taskReports=[],delivered={},widgets={}
    const page=await history($,cmd.before,cmd.limit,cmd.inputImages?cmd.key:undefined,taskReports,row,delivered,widgets,cmd.process,cmd.steerPosition)
    return {page,...(taskReports.length?{taskReports}:{}),...(Object.keys(delivered).length?{delivered}:{}),
      ...(Object.keys(widgets).length?{widgets}:{})}
  }
  if(turnState.active||turnState.pending||row.isRunning)throw Error('Busy')
  if(cmd.op==='commands'||cmd.op==='runCommand')return composerCommand($,cmd,row)
  if(cmd.op==='task'&&!cfg.launch)return dispatchProposal($,cmd,row,await transcript($))
  if(cmd.op==='manage'&&!cfg.launch)return manageDesktop($,cmd)
  if(cmd.op==='create'&&!cfg.launch)return spawn($,cmd)
  if(cmd.op==='continue'){
    if(!turnState.last||turnState.last.tid!==cmd.tid)throw Error('Stale turn')
    if(turnState.last.state==='completed'&&turnState.last.approvalExpired&&turnState.last.expiredCall){
      // A fresh user prompt, not a replay of the tool input or its decision.
      delete turnState.last.approvalExpired
      delete turnState.last.expiredCall
      cmd={...cmd,text:'Please continue the task whose approval expired. Check the current state first and do not repeat completed work. If the operation is still necessary, request fresh approval and wait for the user. No approval has been granted.'}
    }else if(turnState.last.state!=='cancelled')throw Error('Stale turn')
  }
  if(!['send','continue'].includes(cmd.op)||!cmd.text?.trim())throw Error('No message')
  const probe={rows:[],model:cmd.model,effort:cmd.effort}
  if(!await canSelect($,cmd,probe)||turnState.active||turnState.pending||cmd.model&&!await bound($))throw Error('Unavailable selection')
  if(cmd.suggestion){
    if(cmd.op!=='send'||!currentSuggestion(await transcript($),cmd)||turnState.active||turnState.pending)
      return {notSubmitted:true}
  }
  if(probe.command)return sendEffort($,cmd,probe.command)
  turnState.pending=cmd
  try {
    // A resolved promise can still be an explicit refusal (e.g. Desktop
    // Stop is in effect). Do not relay the host's arbitrary reason text.
    const reply=await $.prompt.submit({text:cmd.text,asUser:true})
    if(typeof reply?.drop==='string'&&reply.text===undefined&&turnState.pending===cmd){
      turnState.pending=null
      return {notSubmitted:true}
    }
    if(reply?.drop!==undefined||reply?.text!==cmd.text)throw Error('Unconfirmed prompt')
  }catch(err){
    if(turnState.pending===cmd)turnState.pending=null
    throw err
  }
  return {}
}

export { currentSteer, execute, validateSteer }
