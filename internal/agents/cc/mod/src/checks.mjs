import { cfg, reviewState, sessionState, turnState } from './state.mjs'
import { rpc } from './transport.mjs'
import { bound } from './binding.mjs'
import { permissionMode } from './permissions.mjs'
import { checkedQuestion } from './questions.mjs'
import { firstNativeInput, scopeProjects, stageNative } from './native.mjs'
import { commandBound, directRead, eligible, liveDirectory, localEdit, matches, project, scopeLeaf, scopedFetch, simpleCommand, reviewCommand } from './inputs.mjs'

// A standalone worker can use only its explicitly enabled tools. A scope
// check never creates a card. A real ask needs its matching stdio callback.
async function cliCheck($,e,next,native) {
  const deny={decision:'deny',reason:'The requested tool is not available in this Tapit session.'}
  if(native.decision==='deny')return native
  const t=turnState.active,scope=native.decision==='allow'
  if(!sessionState.me||!t||e.agentId||!e.tool_use_id||next.origin?.plugin!=='engine'||!scope&&native.decision!=='ask'||
     native.hook||native.plugin||native.ceiling||native.isCeilingUnread||e.ceiling||e.isCeilingUnread)return deny
  const input=project(e.tool,e.input),command=e.tool==='Bash'
  if(!input)return deny
  try{
    if(command){
      if(!cfg.commandRoot||sessionState.workspace.path!==cfg.commandRoot||!simpleCommand(input)||!await commandBound($))return deny
    }else if(e.tool!=='Write'||!cfg.writeRoot||sessionState.workspace.path!==cfg.writeRoot||typeof input?.file_path!=='string'||
       !eligible(input.file_path,input.content))return deny
    const mode=await permissionMode($)
    if(!mode||!scope&&!['default','acceptEdits','plan','auto'].includes(mode.value)||turnState.active!==t||next.signal?.aborted||!matches(e.tool,input,e.input))return deny
    const result=await rpc($,'cli-check',{tid:t.tid,call:e.tool_use_id,mode,command,cliInput:input,...(scope?{key:'scope'}:{}),
      path:command?cfg.commandRoot:input.file_path,content:command?input.command:input.content})
    if(result?.call===e.tool_use_id&&(result.scope===true)===scope&&turnState.active===t&&!next.signal?.aborted&&matches(e.tool,input,e.input))return native
  }catch{}
  return deny
}
function onCheckFailure($,e,next){
  if(cfg.launch&&sessionState.workspace&&e.tool!=='AskUserQuestion')return {decision:'deny',reason:'The requested tool is not available in this Tapit session.'}
  return next(e)
}
function scopedProject() {
  return reviewState.nativeScopes&&sessionState.workspace&&(cfg.dynamicDirectories===true||
    scopeProjects.some(p=>p.id===sessionState.workspace.id&&p.path===sessionState.workspace.path))
}
async function onCheck($,e,next){
  const native=await next(e)
  if(e.tool==='AskUserQuestion'){
    checkedQuestion(e,next,native)
    return native
  }
  if(cfg.launch)return cliCheck($,e,next,native)
  // A check is not a permission request. Neither phone-originated prompts nor
  // opted-in roots may replace a Desktop decision. Only correlate a plain ask
  // with a later PermissionRequest. Losing correlation leaves Desktop in charge.
  if(native?.decision==='ask'&&!native.rule&&!native.hook&&!native.plugin&&!native.setting&&
     !native.ceiling&&!native.isCeilingUnread&&!e.ceiling&&!e.isCeilingUnread&&next.origin?.plugin==='engine'){
    try{await correlatePrompt($,e,next)}catch{}
  }
  return native
}
async function correlatePrompt($,e,next){
  const t=turnState.active,trace=reviewState.toolTrace,slot=trace?.last
  if(!sessionState.me||!t||e.agentId||!e.tool_use_id||next.signal?.aborted||
     !slot?.eligible||slot.finished||slot.signal?.aborted||slot.tool!==e.tool||
     slot.call!==e.tool_use_id||trace.turn!==t||trace.running!==1)return
  const call=e.tool_use_id,command=e.tool==='Bash'
  const useNative=reviewState.nativeReviews
  if(!useNative&&(!reviewState.promptHooks||!reviewState.reviewPrompts||!trace.prompt||!slot.prechecked||
     e.tool!=='Write'&&e.tool!=='Edit'))return
  const input=project(e.tool,e.input)
  if(!input)return
  const scoped=scopedProject()
  let ask,nativeOnly=false
  if(e.tool==='Read'||e.tool==='WebFetch'){
    if(!scoped)return
    if(e.tool==='Read'){
      if(!directRead(e.input))return
      ask={tid:t.tid,call,read:true,path:e.input.file_path,content:''}
    }else{
      if(!scopedFetch(e.input))return
      ask={tid:t.tid,call,webFetch:true,path:e.input.url,content:e.input.prompt}
    }
    if(!await bound($))return
    nativeOnly=true
  }else if(command){
    if(!cfg.commandRoot||sessionState.workspace?.path!==cfg.commandRoot)return
    nativeOnly=scoped&&cfg.outsideSandbox===true&&e.input?.dangerouslyDisableSandbox===true
    // The real native callback owns the decision. Forward its exact line.
    if(!reviewCommand(e.input,nativeOnly))return
    if(!await commandBound($))return
    ask={tid:t.tid,call,command:true,path:cfg.commandRoot,content:e.input.command}
    if(nativeOnly)ask.outsideSandbox=true
  }else if(e.tool==='Edit'){
    if(scoped&&liveDirectory(e.input)){
      if(typeof e.input.old_string!=='string'||typeof e.input.new_string!=='string'||e.input.replace_all)return
      nativeOnly=true
    }else if(!cfg.editRoot||sessionState.workspace?.path!==cfg.editRoot)return
    else if(!localEdit(e.input)){
      if(!scoped||!cfg.sessionWriteRoot||!localEdit(e.input,cfg.sessionWriteRoot,true))return
      nativeOnly=true
    }
    if(!await bound($))return
    ask={tid:t.tid,call,edit:true,path:e.input.file_path,old:e.input.old_string,content:e.input.new_string}
  }else if(e.tool==='Write'){
    if(typeof input.file_path!=='string'||!input.file_path||typeof input.content!=='string')return
    if(scoped&&liveDirectory(e.input))nativeOnly=true
    else if(!cfg.writeRoot||sessionState.workspace?.path!==cfg.writeRoot)return
    else if(!eligible(e.input.file_path,e.input.content)){
      if(!scoped||!cfg.sessionWriteRoot||!eligible(e.input.file_path,e.input.content,cfg.sessionWriteRoot)||
         !scopeLeaf(e.input.file_path.split('/').pop()))return
      nativeOnly=true
    }
    if(!await bound($))return
    ask={tid:t.tid,call,path:e.input.file_path,content:e.input.content}
  }else return
  const policy=await permissionMode($)
  if(policy?.value!=='default'||reviewState.review||turnState.active!==t||next.signal?.aborted||
     trace!==reviewState.toolTrace||trace.last!==slot||slot.finished||slot.signal?.aborted||
     trace.running!==1||!matches(e.tool,input,e.input)||useNative!==reviewState.nativeReviews)return
  if(nativeOnly&&!reviewState.nativeScopes)return
  if(useNative){
    if(firstNativeInput(trace,e))await stageNative($,slot,ask,policy)
  }else if(!slot.claimed&&!slot.screen){
    slot.screen={t,e,input,ask,policy,sid:sessionState.sid,id:sessionState.me.id,workspace:sessionState.workspace}
  }
}

export { onCheck, onCheckFailure }
