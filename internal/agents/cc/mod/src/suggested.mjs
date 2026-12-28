import { cfg, creationState, planState, questionState, reviewState, sessionState, turnState } from './state.mjs'
import { bound, creationGrant, creationTool, desktopAllowed, get, host, identify, localID, same, startAllowed } from './binding.mjs'
import { permissionMode } from './permissions.mjs'
import { rpc } from './transport.mjs'

const withdrawTool='mcp__ccd_session__dismiss_task'
const taskCallID=/^[a-zA-Z0-9_.:-]{1,256}$/
const nativeSuggestionID=/^task_[0-9a-f]{8}$/

// The native MCP receipt starts with its own task_id. It can also mention
// older queued or evicted IDs. Never search ordinary chat or use a title
// alone, and never forward the unpublished background / prompt envelope.
function proposedCall(use,text) {
  const v=use.input
  if(use.tool!==creationTool||use.isError||use.agentId||use.agent_id||typeof use.tool_use_id!=='string'||!taskCallID.test(use.tool_use_id)||
     !v||v.initiation!=='own_initiative'||v.context!=='fresh'||v.proposal_id!=null||
     v.target!=null&&v.target!=='local'||v.cwd!=null||v.repository!=null||v.environment!=null||
     typeof v.title!=='string'||!v.title.trim()||v.title.length>512||/[\r\n"]/.test(v.title)||
     typeof v.prompt!=='string'||!v.prompt.trim()||v.prompt.length>16384||typeof text!=='string')return
  const title=v.title.trim(),prompt=v.prompt.trim()
  const head='Proposed "'+title+'" (task_id: '
  if(!text.startsWith(head))return
  const id=text.slice(head.length,head.length+13)
  if(!nativeSuggestionID.test(id)||!text.startsWith(head+id+'). ')||
     !text.includes('call start_session with proposal_id '+id+' and nothing else'))return
  return {id,call:use.tool_use_id,title,prompt}
}

function proposalRows(rows) {
  const results=new Map(),duplicates=new Set(),calls=new Map(),reports=[]
  let turn=0
  for(const row of rows){
    if(!row||row.agentId||row.agent_id||row.isSidechain)continue
    if(row.role==='user'&&!row.toolResults?.length)turn++
    if(row.role==='assistant'&&Array.isArray(row.toolUses))for(const use of row.toolUses){
      const id=use?.tool_use_id
      if(calls.has(id))duplicates.add(id)
      calls.set(id,turn)
    }
    if(row.role==='user'&&Array.isArray(row.toolResults))for(const result of row.toolResults){
      const id=result?.tool_use_id
      if(calls.get(id)!==turn||results.has(id)||result?.isError)duplicates.add(id)
      results.set(id,result?.text)
    }
  }
  let last=-1,batch=[]
  const finish=()=>{
    if(last>=0)for(const item of batch)reports.push({...item,step:last})
    last=-1;batch=[]
  }
  for(let i=0;i<rows.length;i++){
    const row=rows[i]
    if(!row||row.agentId||row.agent_id||row.isSidechain)continue
    // An image-only prompt also starts a new turn.
    if(row.role==='user'&&!row.toolResults?.length){finish();continue}
    if(row.role!=='assistant')continue
    if(row.text?.trim())last=i
    if(!Array.isArray(row.toolUses))continue
    for(const use of row.toolUses){
      const id=use?.tool_use_id
      if(!id||duplicates.has(id)||use.tool!==creationTool)continue
      const result=results.get(id)
      if(result&&use.text&&result!==use.text)continue
      const item=proposedCall(use,result||use.text)
      if(item)batch.push(item)
    }
  }
  finish()
  const count=new Map()
  for(const item of reports)count.set(item.id,(count.get(item.id)||0)+1)
  return reports.filter(x=>count.get(x.id)===1)
}

function proposalIdle(row) {
  return !cfg.launch&&sessionState.identified&&localID.test(row?.sessionId)&&row.sessionId===sessionState.me?.id&&
    !row.isRemote&&!row.isArchived&&(!row.cliSessionId||row.cliSessionId===sessionState.sid)&&row.isRunning===false&&
    !turnState.active&&!turnState.pending&&!turnState.steering&&!questionState.question&&!planState.modeFlight&&
    !creationState.child&&!creationState.preparing&&!reviewState.review&&!reviewState.nativeReview
}
async function proposalPolicy($,id,tools,action) {
  try{
    const start=action==='start',tool=start?creationTool:withdrawTool
    if(start&&!cfg.create||tools.filter(t=>t.mcp&&t.name===tool).length!==1)return false
    const mode=await permissionMode($)
    if(!['default','auto','acceptEdits','bypassPermissions'].includes(mode?.value))return false
    const input=start?{proposal_id:id}:{task_id:id}
    const check=await $.tool.check({tool,input})
    if(check?.hook||check?.plugin)return false
    if(desktopAllowed(check))return true
    return start&&startAllowed(check,await creationGrant($,mode))
  }catch{return false}
}

async function proposalReports($,proposals,entries,owner) {
  if(cfg.launch||!localID.test(sessionState.me?.id))return []
  const visible=new Set(entries.filter(e=>e.role==='assistant').map(e=>e.step))
  const reports=proposals.filter(x=>visible.has(x.step)).slice(-20)
  if(!reports.length||!proposalIdle(owner))return reports
  try{
    const tools=await $.tool.list()
    for(const p of reports){
      p.start=await proposalPolicy($,p.id,tools,'start')
      p.dismiss=await proposalPolicy($,p.id,tools,'dismiss')
    }
    if(!proposalIdle(owner)||!await bound($))return []
  }catch{return []}
  return reports
}

async function dispatchProposal($,cmd,owner,rows) {
  const q=cmd.task,workspace=sessionState.workspace,last=turnState.last
  if(!proposalIdle(owner)||!q||!nativeSuggestionID.test(q.id)||!taskCallID.test(q.call)||
     !['start','dismiss','here'].includes(q.action)||!Array.isArray(rows))throw Error('Task unavailable')
  const p=proposalRows(rows).find(x=>x.id===q.id&&x.call===q.call)
  if(!p||q.action==='here'&&/^[!/<]/.test(p.prompt))throw Error('Task changed')
  const current=()=>proposalIdle(owner)&&sessionState.me?.id===cmd.id&&sessionState.sid===cmd.sid&&
    workspace===sessionState.workspace&&turnState.last===last
  const fresh=async()=>{
    if(!current())return false
    const self=await identify($)
    return proposalIdle(self)&&current()&&await bound($)&&current()
  }
  const receipt={id:p.id,call:p.call,action:q.action}
  const arm=async()=>{
    if(!await fresh()||!await proposalPolicy($,p.id,await $.tool.list(),q.action)||!current())return false
    const r=await rpc($,'task/arm',{key:cmd.key,taskReceipt:receipt,taskReports:[p]})
    return r?.armed===true&&current()
  }
  if(q.action==='start'){
    if(!cfg.create||!current())throw Error('Creation unavailable')
    // Keep the card's native settings. No prompt, cwd or model override,
    // automatic detach, or fallback to unscoped session creation.
    const answer=await host($,'start_session',{proposal_id:p.id},arm)
    // Desktop may return ordinary text for a proposal someone else has
    // already handled. An ID in such a notice is not a creation receipt.
    const matches=answer?.text?.match(/^Started session "[^"\r\n]+" \(session_id: (local_[0-9a-f-]{36})\b/)
    const child=answer?.text?matches?.[1]:answer?.sessionId
    if(!localID.test(child)||child===cmd.id||!current())throw Error('Unconfirmed child')
    for(let i=0;i<6;i++){
      if(i)await $.clock.sleep(100)
      const row=await get($,child,true)
      if(!row)continue
      if(row.sessionId!==child||row.isRemote||row.isArchived||row.cliSessionId===cmd.sid||
         row.parentSessionId&&row.parentSessionId!==cmd.id)throw Error('Unexpected child')
      if(!row.parentSessionId||!row.cwd)continue
      if(!same(row.cwd,workspace.path)&&!(row.worktreePath===row.cwd&&same(row.originCwd,workspace.path))||
         !await bound($)||!current())throw Error('Unexpected project')
      return {taskReceipt:{...receipt,child}}
    }
    throw Error('Unconfirmed child')
  }
  if(!await arm())throw Error('Task unavailable')
  // Only an explicit withdrawal of this exact pending task is a claim.
  // A non-error MCP reply can also mean expired, already started, or busy.
  const r=await $.mcp.call('ccd_session','dismiss_task',{task_id:p.id})
  const text=r?.content?.length===1&&r.content[0]?.type==='text'?r.content[0].text:undefined
  if(r?.isError||typeof text!=='string'||!text.startsWith('Task '+p.id+' withdrawn — the chip is no longer shown to the user.'))
    throw Error('Withdrawal unconfirmed')
  if(q.action==='here'){
    if(!await fresh())return {notSubmitted:true}
    const submitted={...cmd,text:p.prompt}
    turnState.pending=submitted
    try{
      const response=await $.prompt.submit({text:p.prompt,asUser:true})
      if(response?.text!==p.prompt||response?.drop!==undefined)throw Error('Submission unconfirmed')
    }catch(err){
      if(turnState.pending===submitted)turnState.pending=null
      throw err
    }
  }
  return {taskReceipt:receipt}
}

export { dispatchProposal, proposalReports, proposalRows }
