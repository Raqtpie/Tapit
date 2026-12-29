import { observePanelEvent } from './panel.mjs'
import { bridgeState, cfg, reviewState, sessionState, turnState } from './state.mjs'
import { deleteTool } from './management.mjs'
import { validateSteer } from './commands.mjs'
import { clearPromptSuggestion, commandPrompt, observeCompact, observePromptSuggestion } from './composer.mjs'
import { rememberPlan } from './plans.mjs'
import { appendEffort, renderEffort, submitEffort } from './effort.mjs'
import { receiveFirst } from './creation.mjs'
import { nativeHooks, observeBatch, observeCall } from './native.mjs'
import { observeTask, stoppedNotice } from './tasks.mjs'
import { onCheck, onCheckFailure } from './checks.mjs'
import { onPreTool, onRequest, onRequestFailure, onSubmit } from './classic.mjs'
import { onSessionStart, onTurnStart } from './session.mjs'
import { onComplete, onStep } from './stream.mjs'

export function register(on) {
  // The host indexes all branches statically. Keep a literal function with
  // the three hook parameters here, even for a direct method delegation.
  const first=cfg.create&&cfg.userPlugin&&!cfg.launch
  if(!cfg.launch){
    try{
      on('prompt.edit',clearPromptSuggestion)
      on('prompt.change',clearPromptSuggestion)
      on('prompt.suggest',observePromptSuggestion)
      bridgeState.canPromptSuggestion=true
    }catch{} // Older hosts may not expose native prompt suggestions.
    try{on('session.receive',observePanelEvent)}catch{} // Optional native relay metadata.
    if(cfg.userPlugin&&cfg.desktopModes)on('prompt.attachment',{type:['plan_mode','plan_mode_reentry','plan_mode_exit']},rememberPlan)
    on('skill.prompt',renderEffort)
    on('session.compact',{trigger:'manual'},observeCompact)
    on('session.append',{door:['command','prompt']},appendEffort)
  }
  if(!cfg.launch||cfg.stopAll)on('prompt.submit',($,e,next)=>{
    turnState.promptHint=undefined
    if(!validateSteer(e))return {drop:'The original turn is no longer available.'}
    if(first&&e.origin?.kind==='sdk')return receiveFirst($,e,next)
    if(e.origin?.kind==='plugin'&&e.origin.name==='tapit-cc'&&e.command){
      if(!commandPrompt(e))return {drop:'This Tapit command is no longer pending.'}
      return submitEffort($,e,next)
    }
    return cfg.stopAll?stoppedNotice($,e,next):next(e)
  })
  if(cfg.stopAll)on('tool.run',{tool:['Bash','Agent']},observeTask)
  on('session.start',onSessionStart)
  on('turn.start',onTurnStart)
  on('turn.step',onStep)
  // A wildcard tool.call hook would disable background web tools and some
  // native streaming. Only wrap the calls delegated to this plugin. Observe
  // unrelated/parallel calls through the completed batch instead.
  const reviewed=['AskUserQuestion']
  const nativeDelete=cfg.userPlugin&&!cfg.launch
  if(nativeDelete)reviewed.push(deleteTool)
  if(cfg.writeRoot||cfg.dynamicDirectories)reviewed.push('Write')
  if(cfg.editRoot||cfg.dynamicDirectories)reviewed.push('Edit')
  if(cfg.commandRoot)reviewed.push('Bash')
  const checkedTools=['Write','Edit','Bash','AskUserQuestion']
  if(nativeHooks&&(cfg.sessionReadRoot||cfg.dynamicDirectories)){reviewed.push('Read');checkedTools.push('Read')}
  if(nativeHooks&&cfg.webFetchApprovals===true){reviewed.push('WebFetch');checkedTools.push('WebFetch')}
  on('tool.call',{tool:reviewed},observeCall)
  if(reviewed.length>1){
    try{on('classic.PostToolBatch',observeBatch)}catch{} // No batch proof on older hosts.
  }
  // Only plain, user-facing file prompts may race the native host. PreToolUse
  // and tool.check must agree on the unique, currently executing tool.call.
  if(!cfg.launch){
    try{
      on('classic.UserPromptSubmit',onSubmit)
      reviewState.canGuardSteer=true
      reviewState.promptHooks=true
    }catch{} // The command envelope and initial-step checks still apply.
  }
  if(reviewState.promptHooks&&(cfg.writeRoot||cfg.editRoot||nativeDelete)){
    reviewState.promptHooks=false
    const tools=[]
    if(nativeDelete)tools.push(deleteTool)
    if(cfg.writeRoot)tools.push('Write')
    if(cfg.editRoot)tools.push('Edit')
    try{
      on('classic.PreToolUse',{tool:tools},onPreTool)
      on('classic.PermissionRequest',{tool_name:tools},onRequest).catch(onRequestFailure)
      sessionState.deleteHooks=nativeDelete
      reviewState.promptHooks=true
    }catch{} // Without a native prompt callback, leave the decision to Desktop.
  }
  on('tool.check',{tool:checkedTools},onCheck).catch(onCheckFailure)
  on('turn.complete',onComplete)
}
