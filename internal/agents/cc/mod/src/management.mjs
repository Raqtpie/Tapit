import { cfg, creationState, planState, questionState, reviewState, sessionState, turnState } from './state.mjs'
import { bound, descriptor, desktopAllowed, get, host, identify, localID, same } from './binding.mjs'
import { settingAllowed } from './models.mjs'
import { rpc } from './transport.mjs'

function managementIdle() {
  return !cfg.launch&&!turnState.active&&!turnState.pending&&!turnState.steering&&!questionState.question&&
    !planState.modeFlight&&!creationState.child&&!creationState.preparing&&!reviewState.review&&!reviewState.nativeReview
}
function manageableRow(row,id,project) {
  return !!row&&row.sessionId===id&&row.isRunning===false&&!row.worktreePath&&
    (!row.originCwd||row.originCwd===row.cwd)&&(!row.parentSessionId||row.detached===true)&&
    descriptor(row)?.project===project&&row.cliSessionId!==sessionState.sid
}
// Keep only identities, never the Desktop rows. An ambiguous ID cannot be
// used for a destructive operation even if one of its occurrences is local.
function managementIndex(rows,entries,self) {
  if(self.isRunning!==false||self.cliSessionId&&self.cliSessionId!==sessionState.sid)return
  const ids=new Map()
  for(const row of rows)if(localID.test(row?.sessionId))ids.set(row.sessionId,ids.has(row.sessionId)?null:row)
  const targets=[]
  for(const {id,project} of entries){
    if(id!==sessionState.me?.id&&manageableRow(ids.get(id),id,project))targets.push({id,project})
  }
  // Resume an unfinished scan after a new catalog instead of permanently
  // excluding the tail of a large project.
  const pos=targets.findIndex(x=>x.id===sessionState.nextManagement)
  sessionState.management={targets,pos:Math.max(0,pos),reset:true}
}
function managementTool(tools,action) {
  const name='mcp__ccd_session_mgmt__'+action+'_session'
  const found=tools.filter(t=>t.mcp&&t.name===name)
  if(found.length!==1)return
  const schema=found[0].inputSchema
  if(schema&&(!schema.properties?.session_id||schema.required?.some(k=>k!=='session_id')))return
  return name
}
// Keep the heartbeat responsive on large sidebars. A short-lived hint is
// based on the exact command/target, never a wildcard permission.
async function managementPoll($) {
  const index=sessionState.management
  if(!index?.targets.length||!managementIdle())return
  try{
    if(index.pos>=index.targets.length)return {}
    const tools=await $.tool.list(),archive=managementTool(tools,'archive'),remove=managementTool(tools,'delete')
    if(!archive&&!remove){index.pos=index.targets.length;return}
    const offers=[]
    for(const {id,project} of index.targets.slice(index.pos,index.pos+8)){
      const input={session_id:id}
      const offer={id,project}
      if(archive&&desktopAllowed(await $.tool.check({tool:archive,input})))offer.archive=true
      if(remove&&desktopAllowed(await $.tool.check({tool:remove,input})))offer.delete=true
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
    const next=Array.isArray(result)?result:result?.sessions
    if(!Array.isArray(next)||rows&&next.length<=rows.length)return false
    rows=next
    if(rows.length<limit&&!result.hasMore&&!result.has_more&&!result.nextCursor&&!result.next_cursor&&
       !result.truncated&&(result.total==null||result.total===rows.length))break
    if(limit>=32768)return false
  }
  const own=rows.filter(x=>x?.sessionId===source.id)
  if(own.length!==1||descriptor(own[0])?.project!==source.project)return false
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
  if(!managementIdle()||q?.confirmed!==true||!['archive','delete'].includes(action)||!localID.test(id)||
     id===source.id||!project||!sessionState.management?.targets.some(x=>x.id===id&&x.project===project)||
     !managementTool(await $.tool.list(),action))throw Error('Unavailable')
  const managed={id,project,action}
  const valid=async()=>managementIdle()&&source.id===sessionState.me?.id&&cmd.sid===sessionState.sid&&
    await bound($)&&managementIdle()
  const original=await get($,id)
  if(!manageableRow(original,id,project)||!await valid())throw Error('Invalid target')
  const prior=action==='delete'?await managementCatalog($,source,id,project):undefined
  if(action==='delete'&&!prior)throw Error('Incomplete index')
  const current=async()=>{
    if(!await valid())return false
    const self=await identify($)
    if(self.isRunning!==false||self.cliSessionId&&self.cliSessionId!==cmd.sid||!await valid())return false
    const target=await get($,id)
    if(!manageableRow(target,id,project)||target.cwd!==original.cwd||target.cliSessionId!==original.cliSessionId||
       !await valid())return false
    const receipt=await rpc($,'manage/arm',{key:cmd.key,managed})
    return receipt?.armed===true&&await settingAllowed($,action+'_session',{session_id:id})&&await valid()
  }
  // No generic allow fallback. Desktop can still refuse or show its own
  // confirmation. Neither errors nor a missing readback cause a retry.
  const answer=await host($,action+'_session',{session_id:id},current)
  if(!await valid()||answer?.success===false||answer?.ok===false||answer?.error||
     answer?.sessionId&&answer.sessionId!==id)throw Error('Desktop refused')
  if(action==='archive'){
    const row=await get($,id)
    if(row?.isArchived!==true||!same(row.cwd,original.cwd)||!manageableRow({...row,isArchived:false},id,project))
      throw Error('Archive not confirmed')
  }else if(!await managementCatalog($,source,id,project,prior))throw Error('Deletion not confirmed')
  if(!await valid())throw Error('Source changed')
  sessionState.management=undefined
  return {managed}
}

export { manageDesktop, managementIndex, managementPoll }
