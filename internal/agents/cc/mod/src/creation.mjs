import { bridgeState, cfg, creationState, modelStore, planState, questionState, sessionState, turnState } from './state.mjs'
import { emit, rpc } from './transport.mjs'
import { attachSpare, bound, creationGrant, creationTool, descriptor, get, host, identify, localID, localRecord, same, sidebarEntry, spareRoot, startAllowed, syncProjects } from './binding.mjs'
import { applyFirstMode, firstModeState, firstModes, permissionMode, verifyFirstMode } from './permissions.mjs'
import { startHeartbeat } from './heartbeat.mjs'
import { levels, magpieAlias, safeModel } from './catalog.mjs'
import { firstChoices, matchesFirstModel, modelChoices } from './models.mjs'

function freshInput(p,title,prompt,options) {
  return {
    initiation:'user_asked',context:'fresh',target:'local',cwd:p.path,use_worktree:false,wake_when_done:false,
    title,prompt,...options,
    background:'The user explicitly requested this independent Claude Code chat in the selected local project via Tapit.'
  }
}
// A listed model or an idle engine is not sufficient. Check the native
// creation tool without calling it. The actual input is checked again by
// host() at dispatch. Polls never submit a sample prompt or a user message.
function checkNote(check) {
  if(check?.ceiling||check?.isCeilingUnread)return 'restricted'
  if(check?.decision==='deny')return 'denied'
  if(check?.decision==='ask')return check.rule?'rule_ask':'ask'
  return 'unknown'
}
async function allowedTargets($,mode) {
  if(!mode||turnState.active||turnState.pending||creationState.child||questionState.question||planState.modeFlight)return []
  const grant=await creationGrant($,mode)
  if(creationState.creation&&creationState.creation.grant===grant&&creationState.creation.version===mode.version&&creationState.creation.until>bridgeState.ticks)return creationState.creation.ids
  const ids=[],notes=Object.create(null)
  if((await $.tool.list()).some(t=>t.mcp&&t.name===creationTool)){
    for(const p of cfg.projects){
      if(turnState.active||turnState.pending||planState.modeFlight||creationState.child||questionState.question)return []
      const check=await $.tool.check({tool:creationTool,input:freshInput(p,'Tapit','Tapit',{})})
      if(startAllowed(check,grant))ids.push(p.id)
      else notes[p.id]=checkNote(check)
    }
  }else for(const p of cfg.projects)notes[p.id]='no_tool'
  creationState.creation={ids,notes,grant,version:mode.version,until:bridgeState.ticks+(ids.length===cfg.projects.length?120:8)}
  return ids
}
// Desktop can return an ID before its index has the child, or acknowledge
// detach before the detached flag is visible. Only poll that ID, checking
// every field that is present. A different owner is never a pending read.
async function readCreated($,target,detached=false) {
  const {id,cmd,p,source,until}=target
  // Native worktree setup can publish the new session before its path.
  const attempts=cmd.worktree?25:10
  for(let i=0;i<attempts;i++){
    if(i){
      if(await $.clock.now()+100>=until)break
      await $.clock.sleep(100)
    }
    if(!await source())throw Error('Source changed')
    const row=await get($,id,true)
    if(!row)continue
    if(row.sessionId&&row.sessionId!==id||row.isRemote||row.isArchived||
       row.parentSessionId&&row.parentSessionId!==cmd.id||
       row.cliSessionId&&(row.cliSessionId===cmd.sid||target.sid&&row.cliSessionId!==target.sid))throw Error('Target changed')
    if(row.cliSessionId)target.sid=row.cliSessionId
    if(!cmd.worktree&&(row.worktreePath||row.cwd&&!same(row.cwd,p.path)))throw Error('Unexpected checkout')
    if(!row.sessionId||!row.cwd||(!detached&&!row.parentSessionId)||detached&&row.detached!==true)continue
    if(cmd.worktree){
      if(!row.worktreePath)continue
      const record=localRecord(row)
      if(!record||same(row.cwd,p.path)||same(row.cwd,sessionState.workspace.path)||
         target.checkout&&(target.checkout.cwd!==record.cwd||target.checkout.originCwd!==record.originCwd)||
         !await source())throw Error('Wrong checkout')
      target.checkout=record
      return row
    }
    if(!cmd.firstGate&&cmd.model&&(!row.model||cmd.effort&&!row.effort))continue
    if(descriptor(row)?.project!==p.id||!await source())throw Error('Unconfirmed target')
    return row
  }
  throw Error('Unconfirmed target')
}
async function spawn($, cmd) {
  const p=cfg.projects.find(x=>x.id===cmd.project)
  if(!cfg.create||cfg.launch||!p||creationState.child||turnState.active||turnState.pending||questionState.question||planState.modeFlight||
     (!cmd.firstGate&&!cmd.text?.trim())||!cmd.model&&cmd.effort)throw Error('Unavailable')
  if(cmd.mode&&(!cmd.firstGate||!(await firstModes($,await permissionMode($))).includes(cmd.mode)))throw Error('Unsupported first permission')
  if(cmd.firstGate&&(!cmd.model&&!cmd.mode&&!cmd.worktree||!cfg.userPlugin||!gateID.test(cmd.key)))throw Error('Unsupported first message')
  if(cmd.worktree&&(!cmd.firstGate||!cfg.discoverProjects||cmd.text||cmd.firstTitle||
     typeof cmd.worktree.base!=='string'||!cmd.worktree.base||!/^([0-9a-f]{40}|[0-9a-f]{64})$/.test(cmd.worktree.revision)))throw Error('Invalid worktree start')
  const workspace=sessionState.workspace
  const unchanged=()=>sessionState.workspace===workspace&&cmd.id===sessionState.me?.id&&cmd.sid===sessionState.sid&&
    cfg.projects.includes(p)&&!turnState.active&&!turnState.pending&&!creationState.child&&!creationState.preparing&&!questionState.question&&!planState.modeFlight
  const started=await $.clock.now()
  const source=async()=>unchanged()&&await bound($)&&
    await $.clock.now()<started+(cmd.firstGate?14000:4400)&&unchanged()
  const options={}
  if(cmd.model||cmd.mode||cmd.worktree){
    const choices=await modelChoices($,!!cmd.firstGate)
    const parent=await identify($)
    const report={}
    const offer=(await firstChoices($,parent,choices,report)).find(x=>x.id===cmd.model)
    if(cmd.firstGate&&!report.gated)throw Error('Menu changed')
    // The named parent supplies the model ceiling. Only the registered
    // destination supplies cwd. No context, tools or state are copied.
    if(cmd.model&&!offer||cmd.effort&&!offer.efforts.includes(cmd.effort)||
       p!==sessionState.workspace&&(cmd.previous!==parent.model||(cmd.previousLevel||'')!==(parent.effort||''))||
       cmd.previous&&cmd.previous!==parent.model||cmd.previousLevel&&cmd.previousLevel!==parent.effort||
       !await bound($)||cmd.sid!==sessionState.sid||cmd.id!==sessionState.me.id||turnState.active||turnState.pending||creationState.child||questionState.question||planState.modeFlight)throw Error('Unsupported start options')
    if(cmd.worktree){
      options.use_worktree=true
      options.source_branch=cmd.worktree.base
    }
    if(cmd.model)options.model=cmd.model
    if(cmd.effort)options.effort=cmd.effort
  }
  // Count Unicode code points after folding whitespace. Never copy prompt text
  // to the native session title when title redaction is enabled.
  const chars=Array.from((cmd.firstGate?cmd.firstTitle||'Tapit':cmd.text).replace(/[\s\u0085]+/g,' ').trim())
  const title=cfg.redact?'Tapit '+cmd.key.slice(-6):chars.slice(0,22).join('')+(chars.length>22?'…':'')
  creationState.creation=null
  const input=freshInput(p,title,cmd.firstGate?firstMarker(cmd.key):cmd.text,options)
  if(cmd.firstGate)input.background='The user requested an independent Tapit conversation. If the setup marker remains, do not use tools. Return only "Tapit setup incomplete".'
  const beforeStart=async()=>{
    if(!unchanged())return false
    const fresh=await identify($)
    return !fresh.isRunning&&(!fresh.cliSessionId||fresh.cliSessionId===cmd.sid)&&
      (!cmd.previous||cmd.previous===fresh.model)&&(!cmd.previousLevel||cmd.previousLevel===fresh.effort)&&
      (!cmd.model||fresh.model===await $.session.model())&&await source()
  }
  const answer=await host($,'start_session',input,beforeStart)
  const ids=answer.text?.match(/\blocal_[0-9a-f-]{36}\b/ig)
  const id=answer.sessionId||(ids?.length===1?ids[0]:undefined)
  if(typeof id!=='string'||!localID.test(id)||id===cmd.id)throw Error('No new session ID')
  // Only the readbacks may wait. Never re-submit either mutation.
  const target={id,cmd,p,source,until:started+(cmd.worktree?12000:3200)}
  let row=await readCreated($,target)
  if(cmd.worktree){
    // This is only a candidate. The bridge verifies the actual Git checkout
    // against the reserved project and commit before allowing a detach.
    const check=await rpc($,'first/worktree',{key:cmd.key,createdCheckout:target.checkout,checkoutSID:target.sid},5100)
    if(check?.confirmed!==true||!await source())throw Error('Unverified checkout')
    // Re-read the exact child after the potentially slow Git verification.
    row=await readCreated($,target,row.detached===true)
  }
  const created=cmd.worktree?sidebarEntry(row,p.id):descriptor(row)
  if(cmd.firstGate){
    // Release no user text until the newly created, separate Desktop
    // session has selected the model itself and confirmed its engine.
    if(row.detached!==true){
      await host($,'detach_session',{session_id:id},source)
      await readCreated($,target,true)
    }
    return {created}
  }
  creationState.child={id:created.id,project:created.project,sid:target.sid,readFailures:0}
  modelStore.startModels=null
  if(cmd.model){
    // Never retry a dispatched start. Confirm the actual child, not just the
    // request accepted by the parent or the parent's default preference.
    if(!matchesFirstModel(cmd.model,row.model)||cmd.effort&&row.effort!==cmd.effort)throw Error('Unconfirmed selection')
    created.model=row.model
    if(levels.includes(row.effort))created.effort=row.effort
  }
  return {created}
}
const gateID=/^[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$/
const firstMarker=key=>'[Tapit start '+key+']'
async function receiveFirst($,e,next) {
  if((!sessionState.workspace&&!sessionState.discovery&&!sessionState.spare)||cfg.launch||e.origin?.kind!=='sdk'||e.command||e.isMeta||e.turnId||e.agentId||
     typeof e.text!=='string'||!e.text.includes('[Tapit start '))return next(e)
  const key=e.text.match(/\[Tapit start ([0-9a-f-]{36})\]/)?.[1]
  if(!key||!gateID.test(key))return next(e)
  const drop={drop:'Tapit could not confirm this new session. No message was sent to the model.'}
  if(turnState.active||creationState.preparing||turnState.pending||creationState.child||planState.modeFlight||questionState.question)return drop
  const spare=sessionState.spare,guard=creationState.preparing={key}
  let cmd,stage='identity'
  try{
    // A spare gets its actual project just before the first prompt. Waiting
    // until turn.start would already have delivered the setup marker.
    const preparing=()=>creationState.preparing===guard&&!next.signal?.aborted&&!turnState.active&&!turnState.pending&&
      !creationState.child&&!planState.modeFlight&&!questionState.question
    if(spare){
      for(let i=0;i<5&&spareRoot(await $.session.root());i++){
        if(!preparing()||spare!==sessionState.spare)throw Error('Spare changed')
        await $.clock.sleep(80)
      }
      if(!preparing()||!await attachSpare($,spare,true)||!preparing())throw Error('No assigned target')
      startHeartbeat($)
    }
    if(!sessionState.workspace&&!await syncProjects($,sessionState.discovery))throw Error('No project')
    const sid=sessionState.sid,workspace=sessionState.workspace
    const unchanged=()=>preparing()&&sessionState.sid===sid&&sessionState.workspace===workspace
    let row
    for(let i=0;i<6;i++){
      if(i)await $.clock.sleep(80)
      if(!unchanged())throw Error('Target changed')
      row=await identify($,true)
      if(row)break
    }
    if(!row)throw Error('No target')
    let deadline=await $.clock.now()+10000
    const sameTarget=async()=>unchanged()&&sessionState.me?.id===row.sessionId&&await bound($)&&
      await $.clock.now()<deadline&&unchanged()
    if(!await sameTarget())throw Error('Target changed')
    // Only a positive wait reply permits another read. A lost claim may
    // already have consumed the one-shot handoff. Reserve time for settings.
    const attempts=row.worktreePath?70:40
    const until=await $.clock.now()+attempts*100
    stage='claim'
    let pick
    for(let i=0;i<attempts;i++){
      if(i&&await $.clock.now()>=until)break
      const requested=await $.clock.now()
      pick=await rpc($,'first/claim',{key,path:sessionState.discovery?workspace.path:undefined})
      if(pick.wait!==true)break
      if(pick.remainingMs!==undefined){
        if(!Number.isSafeInteger(pick.remainingMs)||pick.remainingMs<=600)break
        deadline=Math.min(deadline,requested+pick.remainingMs-300)
      }
      if(i===attempts-1||await $.clock.now()+100>=Math.min(until,deadline))break
      await $.clock.sleep(100)
      if(!await sameTarget())throw Error('Target changed')
    }
    if(pick.wait||!pick.model&&(!pick.permission&&!pick.worktree||pick.effort)||pick.model&&!safeModel(pick.model)||
       pick.effort&&!levels.includes(pick.effort)||!await sameTarget())throw Error('No selection')
    const current=async()=>{
      const status=await get($,'self',true)
      if(!await sameTarget()||status&&(status.sessionId!==row.sessionId||status.cliSessionId&&status.cliSessionId!==sid||
         descriptor(status)?.project!==workspace.id||pick.worktree&&(!status.worktreePath||
           !same(status.worktreePath,workspace.path))))throw Error('Target changed')
      return status
    }
    // Desktop metadata and the running engine publish separately. Only
    // repeat reads of an unchanged target. Never replay either setter, and
    // never overwrite a third value selected concurrently on Desktop.
    const settled=async(previous,expected,effort)=>{
      for(let i=0;i<13;i++){
        if(i)await $.clock.sleep(80)
        if(!unchanged())throw Error('Target changed')
        const status=await current()
        if(!status||!status.model||pick.worktree&&status.detached!==true)continue
        const engineModel=await $.session.model()
        if(!await sameTarget()||expected&&status.model!==previous.model&&status.model!==expected||
           expected!==previous.model&&engineModel&&engineModel!==previous.model&&engineModel!==expected||
           effort&&status.effort!==previous.effort&&status.effort!==effort)throw Error('Conflicting selection')
        if((!expected||status.model===expected)&&engineModel===status.model&&(!effort||status.effort===effort))return status
      }
      throw Error('Could not verify selection')
    }
    stage='settings'
    let actual=await settled(row,row.model)
    const before=pick.permission?await firstModeState($,actual):undefined
    if((before||pick.worktree)&&actual.detached!==true)throw Error('Session not detached')
    if(!pick.model)pick.model=actual.model
    // A just-created target has not yet sent a full heartbeat. The only
    // gateway metadata it can inherit is the exact claim's verified ID
    // and level. It must also offer that ID itself, honor local ceilings
    // and confirm its actual settings before the original prompt is released.
    const verified=pick.gateway===pick.model
    stage='picker'
    let choices
    // A cold Desktop can expose the engine before its model picker. Wait
    // only on readbacks for the claimed target, never repeat a mutation.
    for(let n=0;n<8;n++){
      if(n)await $.clock.sleep(120)
      if(!await sameTarget())throw Error('Target changed')
      choices=await modelChoices($,true,verified?{rows:[],verifiedID:pick.model,levels:[pick.effort]}:undefined)
      const offer=choices.find(m=>m.id===pick.model)
      const native=modelStore.desktopMenu?.sid===sessionState.sid&&modelStore.desktopMenu.ids.includes(pick.model)
      if(offer&&(native||verified)&&(!pick.effort||offer.efforts.includes(pick.effort)))break
      if(n===7||!await sameTarget())throw Error('Outside target picker')
    }
    const stillSelected=async()=>{
      if(!unchanged())return false
      const fresh=await current()
      return !!fresh&&(!before&&!pick.worktree||fresh.detached===true)&&fresh.model===actual.model&&fresh.effort===actual.effort&&
        await $.session.model()===actual.model&&await sameTarget()
    }
    if(actual.model!==pick.model){
      stage='model'
      await host($,'set_session_model',{session_id:'self',model:pick.model},stillSelected)
      actual=await settled(actual,pick.model)
    }
    // A busy Desktop may refuse a session-wide level change while it
    // holds this very prompt. For a verified gateway alias, use the same
    // per-turn effort API as a normal phone message. Keep the real Desktop
    // value separate and abort if it changes before the first model step.
    const turnEffort=verified&&magpieAlias.test(actual.model)&&levels.includes(actual.effort)&&
      pick.effort&&actual.effort!==pick.effort?pick.effort:undefined
    if(!turnEffort&&pick.effort&&actual.effort!==pick.effort){
      stage='effort'
      await host($,'set_session_effort',{session_id:'self',effort:pick.effort},stillSelected)
      actual=await settled(actual,pick.model,pick.effort)
    }
    if(actual.model!==pick.model||pick.effort&&!turnEffort&&actual.effort!==pick.effort||
       !await stillSelected())throw Error('Settings changed')
    stage='permission'
    const mode=before?await applyFirstMode($,before,pick.permission,current,stillSelected):undefined
    if(mode&&(!await stillSelected()||!await verifyFirstMode($,mode)))throw Error('Permission changed')
    stage='release'
    const result=await rpc($,'first/release',{key,path:pick.worktree?workspace.path:undefined,mode,turnEffort,
      modelState:{model:actual.model,effort:actual.effort}},pick.worktree?5100:undefined)
    if(!result?.text?.trim()||!await sameTarget())throw Error('Missing first message')
    if((mode||pick.worktree)&&(!await stillSelected()||mode&&!await verifyFirstMode($,mode)))throw Error('Settings changed')
    cmd={...pick,key,text:result.text,firstGate:true,firstMode:mode,firstBase:turnEffort?actual.effort:undefined}
    turnState.pending=cmd
    // The engine can receive a follow-up before the next discovery cycle.
    // The target has just validated this menu and its own effective settings.
    modelStore.models=choices
    modelStore.modelState={model:actual.model,effort:actual.effort}
    if(verified){
      modelStore.gatewayRoute=actual.model
      modelStore.modelState.gatewayRoute=true
    }
    modelStore.startModels=[]
    creationState.createTargets=[]
  }catch{
    if(creationState.preparing===guard){
      await emit($,'first/cancel',{key,firstStage:stage})
      if(creationState.preparing===guard)creationState.preparing=null
    }
    return drop
  }
  creationState.preparing=null
  let failed=true
  try{
    const answer=await next({...e,text:cmd.text})
    failed=answer?.drop!==undefined
    return answer
  }finally{
    if(failed&&turnState.pending===cmd){
      turnState.pending=null
      await emit($,'first/cancel',{key})
    }
  }
}
async function detach($) {
  const target=creationState.child
  if(!target||turnState.active||turnState.pending||questionState.question||planState.modeFlight||!await bound($)||creationState.child!==target)return
  let row
  try{row=await get($,target.id)}catch{
    if(creationState.child!==target)return
    if(++target.readFailures<3)return
  }
  if(creationState.child!==target)return
  if(row?.sessionId===target.id&&descriptor(row)?.project===target.project&&
     row.parentSessionId===sessionState.me?.id&&!row.detached&&
     (!row.cliSessionId||row.cliSessionId!==sessionState.sid&&(!target.sid||row.cliSessionId===target.sid))){
    target.readFailures=0
    if(turnState.active||turnState.pending||questionState.question||planState.modeFlight)return
    if(!await bound($)||creationState.child!==target||turnState.active||turnState.pending||questionState.question||planState.modeFlight)return
    // One best-effort request. A refusal or lost response must not trigger
    // an automatic retry or strand the parent in a permanently busy state.
    const current=async()=>await bound($)&&creationState.child===target&&!turnState.active&&!turnState.pending&&
      !questionState.question&&!planState.modeFlight&&row.parentSessionId===sessionState.me?.id
    try{await host($,'detach_session',{session_id:target.id},current)}catch{}
  }
  if(creationState.child===target){
    creationState.child=null
    creationState.creation=null
    modelStore.models=null
  }
}

export { allowedTargets, detach, receiveFirst, spawn }
