import { bridgeState, cfg, modelStore, planState, questionState, sessionState, turnState } from './state.mjs'
import { emit } from './transport.mjs'
import { bound, descriptor, desktopAllowed, get, host } from './binding.mjs'
import { canPlan, offerPlanExit, planAbsent } from './plans.mjs'
import { modelChange, settingAllowed } from './models.mjs'

async function permissionMode($) {
  try {
    const {value,version}=await $.state.get({plugin:'engine',key:'mode'})
    if(value!=='plan'||version!==planState.exitDisplay?.version||!sessionState.identified||
       turnState.active||turnState.pending||questionState.question||planState.modeFlight)planState.exitDisplay=null
    if(!sessionState.identified||!Number.isSafeInteger(version)||version<0||
       !['default','acceptEdits','plan','auto','dontAsk','bypassPermissions'].includes(value))return
    const report={value,version}
    if(value==='plan'&&planState.modeFlight?.cmd?.op==='exitPlan'){
      const flight=planState.modeFlight
      if(flight.cmd.version===version&&!turnState.active&&!turnState.pending&&!questionState.question){
        report.exitKey=flight.cmd.key
        report.noPlan=await planAbsent($,flight)
      }
      return report
    }
    if(turnState.active||turnState.pending||questionState.question||planState.modeFlight)return report
    if(value==='plan'&&cfg.userPlugin&&cfg.desktopModes&&!cfg.launch){
      if(await offerPlanExit($,version))report.canExit=true
      return report
    }
    if(cfg.permissionSwitch&&value==='default'){
      if(!planState.planCheck||bridgeState.ticks>=planState.planCheck.until||version!==planState.planCheck.version){
        planState.planCheck={version,until:bridgeState.ticks+8,allowed:await canPlan($)}
      }
      if(planState.planCheck.allowed)report.canPlan=true
    }
    if(cfg.desktopModes){
      if(!planState.desktopCheck||version!==planState.desktopCheck.version||bridgeState.ticks>=planState.desktopCheck.until)
        planState.desktopCheck={version,until:bridgeState.ticks+12,choices:await desktopChoices($,value)}
      if(planState.desktopCheck.choices.length)report.desktop=planState.desktopCheck.choices
    }
    return report
  }catch{planState.exitDisplay=null} // Unsupported or denied reads are unavailable.
}
const desktopModes=['plan','default','acceptEdits','auto','bypassPermissions']
const modeTool='mcp__ccd_session_mgmt__set_session_permission_mode'
async function desktopChoices($,value,only,first=false) {
  try{
    if(!cfg.desktopModes||!desktopModes.includes(value)||cfg.userPlugin&&value==='plan')return []
    const tool=(await $.tool.list()).find(t=>t.mcp&&t.name===modeTool)
    const names=tool?.description?.match(/permission mode:\s*([a-zA-Z, ]+)(?=[.(]|$)/)?.[1].split(',').map(v=>v.trim())
    if(!names||!names.includes(value))return []
    const row=await get($,'self')
    if(row.sessionId!==sessionState.me.id||descriptor(row)?.project!==sessionState.workspace.id||row.isRunning&&!first||row.permissionMode!==value)return []
    const choices=[]
    for(const mode of desktopModes){
      if(!first&&mode===value||!names.includes(mode)||only&&mode!==only)continue
      const check=await $.tool.check({tool:modeTool,input:{session_id:'self',mode}})
      // Plugin MCP calls do not open a generic tool approval. Never route
      // one past a check that actually requires a separate decision.
      if(desktopAllowed(check))choices.push(mode)
    }
    return choices
  }catch{return []}
}
// A native card can wait minutes. Run it in its own clock dispatch so that
// model output, interruption and mode readbacks continue on the normal poll.
function scheduleSetting($,cmd) {
  if(planState.modeFlight||cmd.op==='desktopMode'&&(!cfg.desktopModes||!desktopModes.includes(cmd.mode)))return false
  const current={cmd}
  planState.modeFlight=current
  planState.desktopCheck=null
  try{
    $.clock.after(1,async()=>{
      let ok=false,called=false,answered=false
      try{
        if(planState.modeFlight!==current||cmd.id!==sessionState.me?.id||cmd.sid!==sessionState.sid||turnState.active||turnState.pending||questionState.question||!await bound($))return
        let op='set_session_permission_mode',input={session_id:'self',mode:cmd.mode}
        if(cmd.op==='desktopModel'){
          const change=await modelChange($,cmd)
          if(!change)return
          op=change.op;input=change.input
        }else{
          const before=await $.state.get({plugin:'engine',key:'mode'})
          if(before.version!==(cmd.version??0)||!(await desktopChoices($,before.value,cmd.mode)).includes(cmd.mode))return
          const fresh=await $.state.get({plugin:'engine',key:'mode'})
          if(fresh.version!==before.version||fresh.value!==before.value)return
        }
        if(!await bound($)||!await settingAllowed($,op,input)||planState.modeFlight!==current||
           cmd.id!==sessionState.me?.id||cmd.sid!==sessionState.sid||turnState.active||turnState.pending||questionState.question)return
        // The desktop owns the confirmation card. Never supply an approval,
        // suggestion, or a target session provided by the remote caller.
        called=true
        const result=await $.mcp.call('ccd_session_mgmt',op,input)
        ok=!!result&&!result.isError
        answered=!!result
      }catch{
        // Delivery after a transport failure is uncertain. Leave the caller
        // to read the mode back; a negative acknowledgement would be false.
        if(called)return
      }finally{
        if(planState.modeFlight===current){
          planState.modeFlight=null
          planState.desktopCheck=null
          modelStore.models=null;modelStore.startModels=null;modelStore.modelState=null
          if(cmd.id===sessionState.me?.id&&cmd.sid===sessionState.sid&&(!called||answered))await emit($,'ack',{key:cmd.key,ok})
        }
      }
    })
    return true
  }catch{planState.modeFlight=null;return false}
}

// First-turn permissions are set on the detached child by its own Mod.
// A tool description alone does not prove Bypass is enabled on this host.
async function firstModes($,mode) {
  if(!cfg.create||!cfg.userPlugin||cfg.launch||!cfg.desktopModes||!mode)return []
  const list=await desktopChoices($,mode.value,undefined,true)
  return list.filter(v=>v!=='bypassPermissions'||mode.value==='bypassPermissions')
}
async function firstModeState($,row) {
  const {value,version}=await $.state.get({plugin:'engine',key:'mode'})
  if(!cfg.userPlugin||!cfg.desktopModes||cfg.launch||!desktopModes.includes(value)||!Number.isSafeInteger(version)||version<0||
     !row||row.sessionId!==sessionState.me?.id||descriptor(row)?.project!==sessionState.workspace?.id||
     row.cliSessionId&&row.cliSessionId!==sessionState.sid||row.permissionMode!==value||!await bound($))
    throw Error('Unconfirmed first permission')
  return {value,version}
}
async function verifyFirstMode($,mode) {
  if(!mode)return
  const actual=await firstModeState($,await get($,'self'))
  if(mode.value!==actual.value||mode.version!==actual.version)throw Error('Permission changed')
  return actual
}
async function applyFirstMode($,before,wanted,current,stillSelected) {
  if(!desktopModes.includes(wanted)||!(await desktopChoices($,before.value,wanted,true)).includes(wanted))
    throw Error('Unsupported first permission')
  const unchanged=async()=>{
    await verifyFirstMode($,before)
    return stillSelected()
  }
  if(before.value===wanted){
    if(!await unchanged())throw Error('Target changed')
    return before
  }
  await host($,'set_session_permission_mode',{session_id:'self',mode:wanted},unchanged)
  // Only reads may wait for the independent engine and catalog updates.
  for(let n=0;n<13;n++){
    if(n)await $.clock.sleep(80)
    const row=await current()
    const engine=await $.state.get({plugin:'engine',key:'mode'})
    if(!row||![before.value,wanted].includes(row.permissionMode)||![before.value,wanted].includes(engine?.value)||
       engine.version<before.version||engine.value===before.value&&engine.version!==before.version)
      throw Error('Conflicting permission')
    if(row.permissionMode===wanted&&engine.value===wanted&&engine.version>before.version&&await stillSelected())
      return verifyFirstMode($,{value:wanted,version:engine.version})
  }
  throw Error('Unconfirmed first permission')
}

export { applyFirstMode, firstModeState, firstModes, permissionMode, scheduleSetting, verifyFirstMode }
