import { cfg, creationState, planState, questionState, reviewState, sessionState, turnState } from './state.mjs'
import { attachedSide, bound, descriptor, desktopAllowed, get, host, identify, localID, same } from './binding.mjs'
import { rpc } from './transport.mjs'

function managementIdle() {
  return !cfg.launch&&!turnState.active&&!turnState.pending&&!turnState.steering&&!questionState.question&&
    !planState.modeFlight&&!creationState.child&&!creationState.preparing&&!reviewState.review&&!reviewState.nativeReview
}
function manageableRow(row,id,project,own=false) {
  return !!row&&row.sessionId===id&&row.isRunning===false&&!row.worktreePath&&
    (!row.originCwd||row.originCwd===row.cwd)&&!attachedSide(row)&&
    (!(row.parentSessionId||row.startedBy)||row.detached===true)&&
    descriptor(row)?.project===project&&(own?(!row.cliSessionId||row.cliSessionId===sessionState.sid):row.cliSessionId!==sessionState.sid)
}
// Keep only sidebar fields, never the Desktop rows. An ambiguous ID cannot be
// used for a destructive operation even if one of its occurrences is local.
function managementIndex(rows,entries,self) {
  if(self.isRunning!==false||self.cliSessionId&&self.cliSessionId!==sessionState.sid)return
  const ids=new Map()
  for(const row of rows)if(localID.test(row?.sessionId))ids.set(row.sessionId,ids.has(row.sessionId)?null:row)
  const targets=[]
  for(const {id,project,title} of entries){
    if(id!==sessionState.me?.id&&manageableRow(ids.get(id),id,project))targets.push({id,project,title})
  }
  const current=sessionState.me
  if(current&&manageableRow(self,current.id,current.project,true))targets.push({...current,own:true})
  // Resume an unfinished scan after a new catalog instead of permanently
  // excluding the tail of a large project.
  const pos=targets.findIndex(x=>x.id===sessionState.nextManagement)
  sessionState.management={targets,pos:Math.max(0,pos),reset:true}
}
function managementTool(tools,action) {
  const name='mcp__ccd_session_mgmt__'+(action==='rename'?'set_session_title':action+'_session')
  const found=tools.filter(t=>t.mcp&&t.name===name)
  if(found.length!==1)return
  const schema=found[0].inputSchema
  // Desktop's tool.list can omit schemas. The current delete API is
  // plural even for one session. Never probe a second shape by writing.
  const plural=action==='delete'&&(!schema||!!schema.properties?.session_ids)
  const field=plural?'session_ids':'session_id'
  if(schema&&(!schema.properties?.[field]||action==='rename'&&!schema.properties?.title||
      schema.required?.some(k=>k!==field&&!(action==='rename'&&k==='title'))))return
  return {name,plural,rename:action==='rename'}
}
function managementInput(tool,id,title) {
  if(tool.rename)return {session_id:id,title}
  return tool.plural?{session_ids:[id]}:{session_id:id}
}
async function permitsManagement($,tool,id,title) {
  if(!tool)return false
  if(tool.plural&&!sessionState.deleteHooks)return false
  try{
    const result=await $.tool.check({tool:tool.name,input:managementInput(tool,id,title)})
    return desktopAllowed(result)||tool.plural&&result?.decision==='ask'&&!result.ceiling&&
      !result.isCeilingUnread&&!result.plugin&&!result.hook&&!result.setting
  }catch{return false}
}
// Keep the heartbeat responsive on large sidebars. A short-lived hint is
// based on the exact command/target, never a wildcard permission.
async function managementPoll($) {
  const index=sessionState.management
  if(!index?.targets.length||!managementIdle())return
  try{
    if(index.pos>=index.targets.length)return {}
    const tools=await $.tool.list(),archive=managementTool(tools,'archive'),remove=managementTool(tools,'delete')
    const rename=managementTool(tools,'rename')
    if(!archive&&!remove&&!rename){index.pos=index.targets.length;return}
    const offers=[]
    for(const {id,project,title,own} of index.targets.slice(index.pos,index.pos+8)){
      const offer={id,project}
      if(await permitsManagement($,rename,id,title||'Claude Code'))offer.rename=true
      if(!own&&await permitsManagement($,archive,id))offer.archive=true
      if(!own&&await permitsManagement($,remove,id)){
        offer.delete=offer.confirmedDelete=true
        offer.deleteReadback=true
      }
      offers.push(offer)
    }
    if(sessionState.management!==index||!managementIdle()||!await bound($))return
    const reset=index.reset
    index.reset=false
    index.pos+=offers.length
    sessionState.nextManagement=index.targets[index.pos]?.id
    return {offers,reset}
  }catch{return}
}

// For deletion a failed get_session is ambiguous. Require complete catalogs
// including archived entries, first with and then without this exact target.
async function managementCatalog($,source,target,project,prior) {
  let rows
  for(let limit=2000;;limit=Math.min(limit*2,32768)){
    const result=await host($,'list_sessions',{include_archived:true,limit})
    const next=Array.isArray(result)?result:result?.text==='No other sessions found.'?[]:result?.sessions
    if(!Array.isArray(next)||rows&&next.length<=rows.length)return false
    rows=next
    if(rows.length<limit&&!result.hasMore&&!result.has_more&&!result.nextCursor&&!result.next_cursor&&
       !result.truncated&&(result.total==null||result.total===rows.length))break
    if(limit>=32768)return false
  }
  const own=rows.filter(x=>x?.sessionId===source.id)
  // Desktop normally omits the caller from list_sessions. Verify the
  // caller independently, including after the write. Keep rejecting
  // ambiguous and changed listings on hosts that include the caller.
  if(own.length>1||own.length===1&&descriptor(own[0])?.project!==source.project)return false
  const current=await get($,'self')
  if(current.sessionId!==source.id||descriptor(current)?.project!==source.project||
     current.isRunning!==false||current.cliSessionId&&current.cliSessionId!==sessionState.sid||
     !await bound($))return false
  const targets=rows.filter(x=>x?.sessionId===target)
  const ids=new Set(rows.map(x=>x?.sessionId))
  if(ids.size!==rows.length||ids.has(undefined))return false
  if(prior){
    if(targets.length!==0)return false
    for(const id of prior)if(id!==target&&!ids.has(id))return false
    return true
  }
  return targets.length===1&&manageableRow(targets[0],target,project)&&ids
}
async function manageDesktop($,cmd) {
  const q=cmd.management,source=sessionState.me
  const action=q?.action,id=q?.session_id,project=q?.project
  const own=id===source?.id
  if(!managementIdle()||sessionState.deleting||q?.confirmed!==true||!['archive','delete','rename'].includes(action)||!localID.test(id)||
     own&&action!=='rename'||!project||!sessionState.management?.targets.some(x=>x.id===id&&x.project===project)||
     !cmd.key)throw Error('Unavailable')
  const tool=managementTool(await $.tool.list(),action)
  if(action==='rename'&&(typeof q.title!=='string'||!q.title.trim()||q.title!==q.title.trim()))throw Error('Missing title')
  if(!await permitsManagement($,tool,id,q.title))throw Error('Desktop policy')
  const managed={id,project,action,...(action==='rename'?{title:q.title}:{})}
  const valid=async()=>managementIdle()&&source.id===sessionState.me?.id&&cmd.sid===sessionState.sid&&
    await bound($)&&managementIdle()
  const readTarget=()=>get($,own?'self':id)
  const original=await readTarget()
  if(!manageableRow(original,id,project,own)||!await valid())throw Error('Invalid target')
  const prior=action==='delete'?await managementCatalog($,source,id,project):undefined
  if(action==='delete'&&!prior)throw Error('Incomplete index')
  const current=async()=>{
    if(!await valid())return false
    const self=await identify($)
    if(self.isRunning!==false||self.cliSessionId&&self.cliSessionId!==cmd.sid||!await valid())return false
    const target=await readTarget()
    if(!manageableRow(target,id,project,own)||target.cwd!==original.cwd||target.cliSessionId!==original.cliSessionId||
       !await valid())return false
    const receipt=await rpc($,'manage/arm',{key:cmd.key,managed})
    return receipt?.armed===true&&await permitsManagement($,tool,id,q.title)&&await valid()
  }
  // The agent API issues the native permission request for this tool.
  // No prompt, model call, permission rule or second mutation is needed.
  let answer
  if(tool.plural){
    if(!await current())throw Error('Session changed')
    const slot=sessionState.deleting={key:cmd.key,managed,source:source.id,sid:cmd.sid,workspace:sessionState.workspace}
    try{
      answer=await $.agent.call({tool:tool.name,input:managementInput(tool,id)})
    }finally{
      if(sessionState.deleting===slot)sessionState.deleting=undefined
    }
    if(!answer||answer.deny||answer.isError||answer.result?.isError)throw Error('Desktop refused')
  }else answer=await host($,tool.rename?'set_session_title':action+'_session',managementInput(tool,id,q.title),current)
  if(!await valid()||answer?.success===false||answer?.ok===false||answer?.error||
     answer?.sessionId&&answer.sessionId!==id)throw Error('Desktop refused')
  if(tool.rename){
    const row=await readTarget()
    if(!manageableRow(row,id,project,own)||row.cwd!==original.cwd||row.cliSessionId!==original.cliSessionId||
       row.title!==q.title)throw Error('Rename not confirmed')
  }else if(action==='archive'){
    const row=await get($,id)
    if(row?.isArchived!==true||!same(row.cwd,original.cwd)||!manageableRow({...row,isArchived:false},id,project))
      throw Error('Archive not confirmed')
  }else if(!await managementCatalog($,source,id,project,prior))throw Error('Deletion not confirmed')
  if(!await valid())throw Error('Source changed')
  // A rename retains membership. A subsequent action still re-reads the
  // exact target and must obtain its own independent arm.
  if(!tool.rename)sessionState.management=undefined
  return {managed}
}

const deleteTool='mcp__ccd_session_mgmt__delete_session'
function sameDeletion(slot,input) {
  if(!input||!Array.isArray(input.session_ids)||input.session_ids.length!==1||
     input.session_ids[0]!==slot.managed.id||input.force_worktree_cleanup!=null&&input.force_worktree_cleanup!==false)return false
  if(input.sessions!==undefined){
    if(!Array.isArray(input.sessions)||input.sessions.length!==1)return false
    const row=input.sessions[0]
    for(const id of [row?.sessionId,row?.session_id,row?.id])if(id!==undefined&&id!==slot.managed.id)return false
  }
  return Object.keys(input).every(k=>['session_ids','sessions','force_worktree_cleanup','reason'].includes(k)||k.startsWith('_'))
}
function deletionLive(slot,next) {
  return !!slot&&slot===sessionState.deleting&&slot.sid===sessionState.sid&&slot.source===sessionState.me?.id&&
    slot.workspace===sessionState.workspace&&!slot.ended&&!slot.signal?.aborted&&!next.signal?.aborted&&
    next.origin?.plugin==='tapit-cc'&&managementIdle()
}
// A desktop PermissionRequest lacks a call ID. Bind it to the single
// in-flight call from this registration, including its PreToolUse event.
async function deletionCall($,e,next) {
  const slot=sessionState.deleting
  if(!deletionLive(slot,next)||e.agentId)return next(e)
  const {tool,tool_use_id,...input}=e
  if(slot.call||!tool_use_id||!sameDeletion(slot,input)){
    slot.ended=true
    return next(e)
  }
  slot.call=tool_use_id
  slot.signal=next.signal
  try{return await next(e)}finally{slot.ended=true}
}
function deletionPre($,e,next) {
  const slot=sessionState.deleting
  const {tool,tool_use_id,...input}=e
  if(deletionLive(slot,next)&&!e.agentId&&slot.call&&slot.call===tool_use_id)
    slot.prechecked=sameDeletion(slot,input)
  return next(e)
}
async function deletionRequest($,e,next) {
  const slot=sessionState.deleting
  const valid=()=>deletionLive(slot,next)&&slot.prechecked&&!e.agent_id&&e.session_id===slot.sid&&
    e.hook_event_name==='PermissionRequest'&&e.cwd&&same(e.cwd,slot.workspace.path)&&
    (!e.tool_use_id||e.tool_use_id===slot.call)&&sameDeletion(slot,e.tool_input)
  const prior=await next(e)
  if(!valid()||slot.claimed||prior?.decision||prior?.block||prior?.preventContinuation)return prior
  slot.claimed=true
  try{
    const answer=await rpc($,'manage/confirm',{key:slot.key,managed:slot.managed,call:slot.call})
    if(answer?.confirmed===true&&valid())return {...prior,decision:{behavior:'allow'}}
  }catch{} // A missed or expired decision stays on Desktop.
  return prior
}

export { deleteTool, deletionCall, deletionPre, deletionRequest, manageDesktop, managementIndex, managementPoll }
