import { cfg, sessionState, taskState, turnState } from './state.mjs'
import { bound, same } from './binding.mjs'

// IDs are taken only from core tool results in this turn. Neither phone
// input, task-notification text nor the session-wide list can add a target.
async function supportsStop($) {
  try {
    return (await $.tool.list()).some(t=>t.name==='TaskStop'&&!t.mcp&&!t.plugin)&&Array.isArray(await $.agent.list())
  }catch{return false}
}
async function observeTask($,e,next) {
  const group=taskState.tree
  if(!group||group.turn!==turnState.active||next.origin?.plugin!=='engine'||!e.tool_use_id||
     !['Bash','Agent'].includes(e.tool))return next(e)
  try {
    if(!same(await $.session.cwd(),sessionState.workspace.path)||await $.session.id()!==sessionState.sid||group!==taskState.tree)return next(e)
  }catch{return next(e)}
  if(group.stopping&&!e.agentId)return {deny:'The user stopped this turn.'}
  const slot={parent:e.agentId||'',call:e.tool_use_id}
  const cancel=new Promise(resolve=>{slot.cancel=()=>resolve({deny:'The user stopped this task.'})})
  group.running.add(slot)
  try {
    const r=await Promise.race([next(e),cancel])
    if(!r?.ref||r.deny||r.isError)return r
    const agent=e.tool==='Agent'
    const id=agent?(r.result?.isAsync&&r.result.agentId):r.result?.backgroundTaskId
    if(typeof id==='string'&&/^[A-Za-z0-9_-]{3,128}$/.test(id)){
      if(group.jobs.size>=128||group.jobs.has(id)||group.stopping)group.uncertain=true
      else group.jobs.set(id,{id,parent:slot.parent,call:slot.call,kind:agent?'local_agent':'local_bash'})
    }
    return r
  }finally{group.running.delete(slot)}
}
function ownsAgent(group,agents,id) {
  const seen=new Set()
  while(id){
    const a=agents.get(id),job=group.jobs.get(id)
    if(seen.has(id)||job?.kind!=='local_agent'||a?.kind!=='local_agent'||a.spawnedBy||
       a.teammateId||!same(a.cwd,sessionState.workspace.path)||(a.parentId||'')!==job.parent)return false
    seen.add(id)
    id=job.parent
  }
  return true
}
async function stopTree($,cmd) {
  const group=taskState.tree
  if(!cfg.stopAll||!group||group.stopping||!turnState.active||turnState.active!==group.turn||cmd.tid!==turnState.active.tid||
     !await supportsStop($)||!await bound($))throw Error('Unverified task owner')
  const agents=new Map((await $.agent.list()).map(a=>[a.id,a]))
  if(group!==taskState.tree||turnState.active!==group.turn||cmd.sid!==sessionState.sid||cmd.id!==sessionState.me?.id)throw Error('Stale turn')
  group.stopping=true
  const jobs=[]
  for(const job of group.jobs.values()){
    if(!ownsAgent(group,agents,job.parent))continue
    if(job.kind==='local_agent'&&!ownsAgent(group,agents,job.id)){group.uncertain=true;continue}
    jobs.push(job)
  }
  const inFlight=[...group.running].filter(entry=>ownsAgent(group,agents,entry.parent))
  for(const entry of inFlight)entry.cancel()
  if(inFlight.length){
    // Give tool.run a chance to cancel the underlying execution before
    // turn.abort can move a still-running shell command to the background.
    await $.clock.sleep(100)
    if(turnState.active!==group.turn||taskState.tree!==group)throw Error('Turn changed')
  }
  await $.turn.abort({turnId:cmd.tid})
  // Stop the observed background commands before their owning agents exit.
  jobs.sort((a,b)=>Number(a.kind==='local_agent')-Number(b.kind==='local_agent'))
  for(const job of jobs){
    try{
      if(!await bound($)||taskState.tree!==group)throw Error('Session changed')
      if(job.kind==='local_agent'){
        const current=new Map((await $.agent.list()).map(a=>[a.id,a]))
        if(!ownsAgent(group,current,job.id)||current.get(job.id).startTime!==agents.get(job.id).startTime)throw Error('Agent changed')
        if(['completed','killed','failed'].includes(current.get(job.id).taskStatus))continue
        if(current.get(job.id).taskStatus!=='running')throw Error('Agent unavailable')
      }
      const policy=await $.tool.check({tool:'TaskStop',input:{task_id:job.id}})
      if(policy.decision!=='allow'||policy.ceiling||policy.isCeilingUnread||taskState.tree!==group)throw Error('Stop unavailable')
      taskState.stoppedTasks.set(job.id,job.call)
      if(taskState.stoppedTasks.size>128)taskState.stoppedTasks.delete(taskState.stoppedTasks.keys().next().value)
      const r=await $.tool.call({tool:'TaskStop',task_id:job.id})
      if(r.deny||r.isError||r.result?.task_id!==job.id||r.result?.task_type!==job.kind)throw Error('Unconfirmed task')
    }catch{taskState.stoppedTasks.delete(job.id);group.uncertain=true}
  }
  if(group.uncertain)throw Error('Partial task stop')
  return {}
}
function stoppedNotice($,e,next) {
  if(e.origin?.kind==='task-notification'&&taskState.stoppedTasks.size){
    const match=/^<task-notification>\s*<task-id>([A-Za-z0-9_-]+)<\/task-id>\s*<tool-use-id>([^<]+)<\/tool-use-id>\s*<output-file>[^<]*<\/output-file>\s*<status>(killed|stopped)<\/status>/.exec(e.text)
    if(match&&taskState.stoppedTasks.get(match[1])===match[2]){
      taskState.stoppedTasks.delete(match[1])
      return {drop:'User stopped this task.'}
    }
  }
  return next(e)
}

export { observeTask, stopTree, stoppedNotice, supportsStop }
