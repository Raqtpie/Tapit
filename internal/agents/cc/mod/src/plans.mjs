import { bridgeState, cfg, modelStore, planState, questionState, sessionState, turnState } from './state.mjs'
import { emit, rpc } from './transport.mjs'
import { bound, descriptor, get, identify } from './binding.mjs'
import { observedMS } from './history.mjs'

// The empty ExitPlanMode input is also sent for unreadable plans. Require
// independent absence evidence. No plan text, paths or filenames leave the
// Mod. A reminder is only a locator, never a current existence check.
function rememberPlan($,e,next) {
  if(sessionState.workspace&&!e.agentId&&e.origin?.kind==='engine'){
    planState.exitDisplay=null
    planState.planReminder=e.type==='plan_mode_exit'?null:
      {sid:sessionState.sid,path:e.detail?.planFilePath,absent:e.type==='plan_mode'&&e.detail?.hasPlan===false}
  }
  return next(e)
}
async function planStat($,path) {
  try{
    const st=await $.fs.stat(path,{resolve:true})
    if(!st)throw Error('No metadata')
    return st
  }
  catch(error){if(String(error).endsWith(' failed: ENOENT'))return null;throw error}
}
function planFolder(stat,path) {
  return stat?.kind==='dir'&&stat.isLink===false&&stat.realPath===path
}
async function planAbsent($,flight) {
  try{
    if(flight!==planState.modeFlight||turnState.active||turnState.pending||questionState.question||!await bound($))return false
    const note=planState.planReminder
    if(note){
      const file=note.path
      if(note.sid!==sessionState.sid||!note.absent||typeof file!=='string'||!file.startsWith('/')||!file.endsWith('.md'))return false
      const parent=file.slice(0,file.lastIndexOf('/'))
      if(planFolder(await planStat($,parent),parent)){
        return await planStat($,file)===null&&await bound($)&&note===planState.planReminder&&flight===planState.modeFlight&&!turnState.active&&!turnState.pending&&!questionState.question
      }
    }
    if(await $.settings.read({key:'plansDirectory'})!==undefined)return false
    const home=await $.env.get('HOME'),root=await $.env.get('CLAUDE_CONFIG_DIR')||home+'/.claude'
    if(!root.startsWith('/')||root.endsWith('/')||!planFolder(await planStat($,root),root))return false
    const path=root+'/plans'
    if(note&&note.path.slice(0,note.path.lastIndexOf('/'))!==path)return false
    const dir=await planStat($,path)
    if(dir!==null){
      if(!planFolder(dir,path))return false
      const rows=await $.fs.list(path)
      if(!Array.isArray(rows)||rows.length!==0||!planFolder(await planStat($,path),path))return false
    }
    return planFolder(await planStat($,root),root)&&await $.settings.read({key:'plansDirectory'})===undefined&&
       await bound($)&&flight===planState.modeFlight&&note===planState.planReminder&&!turnState.active&&!turnState.pending&&!questionState.question
  }catch{return false}
}
async function canExitPlan($) {
  try{
    if(!cfg.userPlugin||!cfg.desktopModes||cfg.launch||!await bound($))return false
    const row=await get($,'self')
    if(row.sessionId!==sessionState.me.id||descriptor(row)?.project!==sessionState.workspace.id||row.isRunning||row.permissionMode!=='plan')return false
    const t=(await $.tool.list()).find(t=>t.name==='ExitPlanMode')
    if(!t||t.mcp||t.plugin||t.inputSchema?.required?.length)return false
    const p=await $.tool.check({tool:'ExitPlanMode',input:{}})
    return p.decision==='ask'&&p.reason==='Exit plan mode?'&&!p.rule&&!p.setting&&!p.plugin&&!p.hook&&!p.ceiling&&!p.isCeilingUnread
  }catch{return false}
}
// Only the menu hint may be reused. Entering an actual dialog requires
// fresh host checks on both sides of the bridge arm, regardless of this hint.
async function offerPlanExit($,version) {
  const {sid,me,workspace}=sessionState
  const now=await observedMS($)
  const ready=()=>sid===sessionState.sid&&me===sessionState.me&&workspace===sessionState.workspace&&
    sessionState.identified&&!turnState.active&&!turnState.pending&&!questionState.question&&!planState.modeFlight
  if(!ready())return false
  const previous=planState.exitDisplay
  if(previous&&previous.me===me&&previous.sid===sid&&previous.workspace===workspace&&previous.version===version&&
     now>=previous.time&&now-previous.time<1000&&bridgeState.ticks-previous.tick<4)return previous.canExit
  const sample={time:now,tick:bridgeState.ticks,sid,me,workspace,version}
  planState.exitDisplay=sample
  const canExit=await canExitPlan($)
  if(!ready()||planState.exitDisplay!==sample)return false
  sample.canExit=canExit
  if(now===undefined)planState.exitDisplay=null
  return canExit
}
function schedulePlanExit($,cmd) {
  if(planState.modeFlight||!cfg.userPlugin||!cfg.desktopModes||cfg.launch||!sessionState.identified||
     !sessionState.me||cmd.id!==sessionState.me.id||cmd.sid!==sessionState.sid||!Number.isSafeInteger(cmd.version)||cmd.version<0||
     !/^[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$/.test(cmd.key))return false
  const current={cmd}
  planState.exitDisplay=null
  planState.modeFlight=current
  try{
    $.clock.after(1,async()=>{
      let ok=false
      try{
        if(turnState.active||turnState.pending||questionState.question||cmd.id!==sessionState.me?.id||cmd.sid!==sessionState.sid||!await canExitPlan($))return
        const mode=await $.state.get({plugin:'engine',key:'mode'})
        if(mode.value!=='plan'||cmd.version!==mode.version||planState.modeFlight!==current||!await bound($))return
        const arm=await rpc($,'plan/arm',{key:cmd.key})
        if(arm?.armed!==true||turnState.active||turnState.pending||questionState.question||planState.modeFlight!==current||!await bound($))return
        const fresh=await $.state.get({plugin:'engine',key:'mode'})
        if(fresh.value!=='plan'||fresh.version!==cmd.version||!await canExitPlan($)||!await bound($)||
           current!==planState.modeFlight||cmd.id!==sessionState.me?.id||cmd.sid!==sessionState.sid||turnState.active||turnState.pending||questionState.question)return
        const answer=await $.tool.call({tool:'ExitPlanMode'})
        ok=!!answer&&!answer.deny&&!answer.isError
      }catch{}finally{
        if(planState.modeFlight===current){
          planState.modeFlight=null;planState.desktopCheck=null;modelStore.models=null
          if(cmd.id===sessionState.me?.id&&cmd.sid===sessionState.sid)await emit($,'plan/done',{key:cmd.key,ok})
        }
      }
    })
    return true
  }catch{planState.modeFlight=null;return false}
}
async function canPlan($) {
  try {
    if(!(await $.tool.list()).some(t=>t.name==='EnterPlanMode'&&!t.mcp&&!t.plugin))return false
    const policy=await $.tool.check({tool:'EnterPlanMode',input:{}})
    return policy.decision==='allow'&&!policy.ceiling&&!policy.isCeilingUnread
  }catch{return false}
}
async function enterPlan($,cmd) {
  if(!cfg.permissionSwitch||turnState.active||turnState.pending||questionState.question||!await bound($))throw Error('Unavailable')
  const row=await identify($)
  if(row.isRunning||!await canPlan($)||!await bound($))throw Error('Not permitted')
  const mode=await $.state.get({plugin:'engine',key:'mode'})
  if(mode.value!=='default'||mode.version!==(cmd.version??0)||cmd.id!==sessionState.me.id||cmd.sid!==sessionState.sid||
     turnState.active||turnState.pending||questionState.question)throw Error('Stale mode')
  planState.planCheck=null
  const result=await $.tool.call({tool:'EnterPlanMode'})
  if(!result?.result||result.deny||result.isError)throw Error('Entry unconfirmed')
  // The bridge requires a new polling dispatch to observe plan mode.
  return {}
}

export { canPlan, enterPlan, offerPlanExit, planAbsent, rememberPlan, schedulePlanExit }
