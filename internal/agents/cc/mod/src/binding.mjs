import { cfg, creationState, modelStore, planState, questionState, sessionState, turnState } from './state.mjs'
import { rpc } from './transport.mjs'
import { managementIndex } from './management.mjs'
import { permissionMode } from './permissions.mjs'

const localID = /^local_[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$/i
const same = (a,b) => a===b || (b.startsWith('/private/tmp/') && a===b.slice(8))
const findProject = cwd => cfg.projects.find(p => same(cwd,p.path))
const spareRoot = path => typeof path==='string'&&/\/\.claude\/spares\/[^/]+\/?$/.test(path)
// Plugin MCP calls have no generic permission dialog. The Desktop tool
// can still present its own confirmation *after* this separate check.
function desktopAllowed(check) {
  return check?.decision==='allow'&&!check.ceiling&&!check.isCeilingUnread
}
const creationTool='mcp__ccd_session__start_session'
// Desktop's model has a built-in ask for this specific tool. A paired
// user's session.start is a separate, opt-in Mod action. Require a second,
// exact local/user grant and fail closed if its provenance is unavailable.
async function creationGrant($,mode) {
  if(!cfg.create||cfg.launch||!['default','acceptEdits','auto','bypassPermissions'].includes(mode?.value))return false
  try{
    const rules=(await $.state.get({plugin:'engine',key:'rules'}))?.value?.rules
    if(!Array.isArray(rules))return false
    let builtIn=false,explicit=false
    for(const r of rules){
      if(typeof r?.rule!=='string'||!r.source||!['ask','allow','deny'].includes(r.behavior))return false
      if(r.behavior==='allow'){
        if(r.rule===creationTool&&['user','local'].includes(r.source))explicit=true
        continue
      }
      if(r.source==='engine'&&r.rule===creationTool&&r.behavior==='ask'){
        builtIn=true
        continue
      }
      // A separate restriction on this tool or its server still wins.
      const name=r.rule.split('(',1)[0].trim()
      if(name===creationTool||name==='mcp__ccd_session'||
         name.includes('*')&&creationTool.startsWith(name.split('*',1)[0]))return false
    }
    return builtIn&&explicit
  }catch{return false}
}
function startAllowed(check,grant) {
  return desktopAllowed(check)||grant===true&&check?.decision==='ask'&&check.rule===creationTool&&
    !check.ceiling&&!check.isCeilingUnread&&!check.plugin&&!check.hook&&!check.setting
}
async function host($, op, input, current, allowMissing=false) {
  const group=op==='start_session'?'ccd_session':'ccd_session_mgmt'
  const tool='mcp__'+group+'__'+op
  if(!(await $.tool.list()).some(x=>x.mcp && x.name===tool)) throw Error('Desktop not ready')
  const check=await $.tool.check({tool,input})
  if(!desktopAllowed(check)){
    if(op!=='start_session'||!startAllowed(check,await creationGrant($,await permissionMode($)))||
       turnState.active||turnState.pending||creationState.child||questionState.question||planState.modeFlight||!await bound($))throw Error('Desktop policy')
  }
  if(current&&!await current())throw Error('Session changed')
  let r
  try{r=await $.mcp.call(group,op,input)}
  catch(err){
    if(op==='get_session'&&allowMissing)return
    throw err
  }
  // Only an empty lookup may still be waiting for a newly published row.
  // A tool check or an explicit error must never be answered on its behalf.
  if(op==='get_session'&&allowMissing&&!r?.structuredContent&&!r?.content?.length)return
  if(r.isError)throw Error('Desktop refused')
  if(r.structuredContent)return r.structuredContent
  const text=r.content.filter(x=>x.type==='text').map(x=>x.text).join('\n')
  try{return JSON.parse(text)}catch{return {text}}
}
function localRecord(row) {
  if(!localID.test(row?.sessionId)||row.isArchived||row.isRemote||typeof row.cwd!=='string'||!row.cwd.startsWith('/')||
     spareRoot(row.cwd)||row.worktreePath!=null&&row.worktreePath!==''&&row.worktreePath!==row.cwd||
     row.originCwd!=null&&typeof row.originCwd!=='string')return
  // Never send the native session object to the bridge. In particular this
  // projection has no CLI identity, title, model, messages or account fields.
  return {id:row.sessionId,cwd:row.cwd,originCwd:row.originCwd||undefined,worktreePath:row.worktreePath||undefined}
}
function sidebarEntry(row,project) {
  return {id:row.sessionId,project,title:cfg.redact?'':String(row.title||'Claude Code').slice(0,90)}
}
// list_sessions uses startedBy, get_session uses parentSessionId.
// nestedUnder is only a visual grouping and can point to another ancestor.
function desktopParent(row) {
  let parent
  for(const id of [row?.startedBy,row?.parentSessionId,row?.sideChat?.parentSessionId]){
    if(id==null)continue
    if(typeof id!=='string'||!localID.test(id)||id===row.sessionId||parent&&parent!==id)return
    parent=id
  }
  return parent
}
function attachedSide(row) {
  return row?.detached!==true&&(row?.sideChat===true||
    !!row?.sideChat&&typeof row.sideChat==='object'&&!Array.isArray(row.sideChat))
}
function sidebarRelations(current,rows,entries) {
  const listed=new Map(),projects=new Map(entries.map(x=>[x.id,x.project]))
  for(const row of rows){
    const id=row?.sessionId
    if(id!==current.sessionId&&localID.test(id))listed.set(id,listed.has(id)?null:row)
  }
  listed.set(current.sessionId,current)
  const sideChats=[],childChats=[]
  for(const [id,row] of listed){
    if(!localRecord(row)||!projects.has(id)||row.detached!=null&&row.detached!==false)continue
    const parent=desktopParent(row)
    if(!parent||!localRecord(listed.get(parent))||projects.get(parent)!==projects.get(id))continue
    if(attachedSide(row))sideChats.push({id,parent})
    else if(row.sideChat==null||row.sideChat===false)childChats.push({id,parent})
  }
  return {sideChats,childChats}
}
function descriptor(row) {
  const record=localRecord(row)
  if(!record)return
  const own=sessionState.discovery?.binding
  if(own&&own.id===record.id){
    if(!same(record.cwd,own.listed)||own.origin!==record.originCwd||own.worktree!==record.worktreePath||
       row.cliSessionId&&row.cliSessionId!==sessionState.sid)return
    return sidebarEntry(row,own.project)
  }
  // Creation and non-discovery flows still require the named folder itself.
  const p=findProject(record.cwd)
  if(p&&!record.worktreePath)return sidebarEntry(row,p.id)
}
const get=($,id,allowMissing=false)=>host($,'get_session',{session_id:id},undefined,allowMissing)
// Only a user-level, opt-in Mod may submit the native sidebar. The first
// record is always get_session(self), checked against the actual engine.
// A list entry alone cannot create a live binding or borrow a tool root.
async function syncProjects($,d,listed) {
  if(!d||d!==sessionState.discovery||d.sid!==sessionState.sid||!cfg.userPlugin||!cfg.discoverProjects||cfg.launch)return false
  if(d.reading){
    if(!listed)return d.reading
    await d.reading
    if(d!==sessionState.discovery||d.sid!==sessionState.sid||d.reading)return false
  }
  d.reading=(async()=>{
    try{
      const root=await $.session.root()
      if(typeof root!=='string'||!root.startsWith('/')||spareRoot(root)||await $.session.id()!==d.sid)return false
      const row=await get($,'self'),self=localRecord(row)
      const current=async()=>await $.session.id()===d.sid&&await $.session.root()===root&&
        d===sessionState.discovery&&d.sid===sessionState.sid&&(!sessionState.me||sessionState.me.id===self.id)
      if(!self||!same(d.cwd,root)&&!same(d.cwd,self.cwd)||row.cliSessionId&&row.cliSessionId!==d.sid||!await current())return false
      // Desktop can retain the original checkout after a resume. Send both
      // paths unchanged. Only a verified self binding can reconcile them.
      if(d.binding&&d.binding.id!==self.id)return false
      const desktopRows=[self],siblings=new Map()
      if(listed){
        for(const item of listed){
          const candidate=localRecord(item)
          if(!candidate||candidate.id===self.id)continue
          // A repeated native ID cannot safely identify a unique folder.
          siblings.set(candidate.id,siblings.has(candidate.id)?null:{item,candidate})
        }
        for(const value of siblings.values())if(value)desktopRows.push(value.candidate)
      }
      const response=await rpc($,'desktop/projects',{id:self.id,path:root,desktopRows})
      if(response?.retire){d.retired=true;return false}
      const rows=response?.projects,bindings=response?.bindings
      if(!Array.isArray(rows)||!rows.length||
         rows.some(p=>!p||typeof p.id!=='string'||!p.id||typeof p.path!=='string'||!p.path.startsWith('/'))||
         new Set(rows.map(p=>p.id)).size!==rows.length||new Set(rows.map(p=>p.path)).size!==rows.length||
         !await current())return false
      const projects=rows.map(p=>cfg.projects.find(x=>x.id===p.id&&x.path===p.path)||{id:p.id,path:p.path})
      const owner=bindings?projects.find(p=>p.id===bindings[self.id]):projects.find(p=>!self.worktreePath&&same(self.cwd,root)&&same(root,p.path))
      const path=root.startsWith('/tmp/')?'/private'+root:root
      const prior=sessionState.workspace
      if(!owner||prior&&(prior.id!==owner.id||!same(root,prior.path))||
         d.binding&&(d.binding.project!==owner.id||d.binding.origin!==self.originCwd||
                     d.binding.worktree!==self.worktreePath&&!same(self.cwd,root)))return false
      if(projects.length!==cfg.projects.length||projects.some((p,i)=>cfg.projects[i]!==p)){
        cfg.projects=projects
        modelStore.models=null;modelStore.startModels=null;creationState.creation=null;creationState.createTargets=[]
      }
      // A checkout uses its own path in every working-directory and tool
      // check. Only its opaque sidebar project ID is shared with the repo.
      sessionState.workspace=prior||(same(root,owner.path)?owner:{id:owner.id,path})
      d.binding={id:self.id,project:owner.id,listed:self.cwd,origin:self.originCwd,worktree:self.worktreePath}
      if(!listed)return true
      const result=[]
      for(const [id,value] of siblings){
        if(!value)continue
        if(!bindings){
          const entry=descriptor(value.item)
          if(entry)result.push(entry)
        }else if(projects.some(p=>p.id===bindings[id]))result.push(sidebarEntry(value.item,bindings[id]))
      }
      return result
    }catch{return false}
  })()
  try{return await d.reading}finally{d.reading=null}
}
async function identify($,allowMissing=false) {
  if(cfg.launch){
    if(!await bound($))throw Error('CLI session changed')
    return {sessionId:sessionState.me.id,isRunning:!!turnState.active}
  }
  if(sessionState.identityCheck)return sessionState.identityCheck
  sessionState.identified=false
  const owner=sessionState.workspace,engine=sessionState.sid
  const check=sessionState.identityCheck=(async()=>{
    const row=await get($,'self',allowMissing), d=descriptor(row)
    if(allowMissing&&(!row||!Object.keys(row).length))return
    if(allowMissing&&row.cliSessionId&&row.cliSessionId!==engine)throw Error('Desktop engine changed')
    if(sessionState.discovery&&(row.cliSessionId&&row.cliSessionId!==engine||await $.session.id()!==engine||
       !same(await $.session.root(),owner.path)))throw Error('Desktop engine changed')
    if(sessionState.identityCheck!==check||owner!==sessionState.workspace||engine!==sessionState.sid||!d||
       d.project!==sessionState.workspace?.id||(sessionState.me&&d.id!==sessionState.me.id))throw Error('Wrong session')
    sessionState.me=d
    sessionState.identified=true
    return row
  })()
  try{return await check}finally{if(sessionState.identityCheck===check)sessionState.identityCheck=undefined}
}
async function bound($) {
  if(!sessionState.me||sessionState.me.project!==sessionState.workspace?.id)return false
  const id=sessionState.me.id,owner=sessionState.workspace,engine=sessionState.sid
  try {
    // History and a new prompt can overlap. The in-flight lookup hasn't
    // proven the binding yet, but it hasn't disproved it either.
    if(sessionState.identityCheck)await sessionState.identityCheck
    if(!sessionState.identified)return false
    const root=await $.session.root(),current=await $.session.id()
    if(sessionState.identityCheck)await sessionState.identityCheck
    return sessionState.identified&&engine===sessionState.sid&&current===sessionState.sid&&sessionState.me?.id===id&&
      sessionState.workspace===owner&&same(root,owner.path)
  }catch{return false}
}
async function catalog($) {
  sessionState.management=undefined
  const current=await identify($)
  const self=sessionState.me,discovery=sessionState.discovery
  // list_sessions returns the newest N rows. Grow a full window instead
  // of permanently hiding the tail. Never splice two reordered snapshots.
  let rows
  const maximum=(2*1024*1024)/64 // same minimum local row size as the bridge cache
  for(let limit=2000;;limit=Math.min(maximum,limit*2)){
    let response
    try{response=await host($,'list_sessions',{include_archived:false,limit})}
    catch(err){if(rows)break;throw err}
    const next=Array.isArray(response)?response:response?.sessions
    if(!Array.isArray(next))throw Error('No index')
    const previous=rows?.length||0
    rows=next
    if(rows.length<=previous||rows.length<limit||limit>=maximum||self!==sessionState.me||discovery!==sessionState.discovery)break
  }
  if(!Array.isArray(rows)||self!==sessionState.me||discovery!==sessionState.discovery)throw Error('No index')
  const entries=discovery?await syncProjects($,discovery,rows):rows.map(descriptor).filter(x=>x&&x.id!==self.id)
  if(!Array.isArray(entries)||discovery&&!await bound($)||self!==sessionState.me)throw Error('Stale index')
  managementIndex(rows,entries,current)
  const index=[self,...entries]
  return {rows:index,...sidebarRelations(current,rows,index)}
}
// Desktop can prewarm an engine in .claude/spares before it assigns a
// project. Never register the spare directory. At the first main turn,
// establish a fresh binding using the actual Desktop row and engine root.
async function attachSpare($,ticket,wait=false) {
  try {
    const root=await $.session.root(),engine=await $.session.id()
    if(!engine||!root?.startsWith('/')||spareRoot(root)||ticket!==sessionState.spare)return false
    const project=findProject(root)
    if(!project&&!cfg.discoverProjects)return false
    let row
    for(let i=0;i<(wait?5:1);i++){
      if(i){
        await $.clock.sleep(80)
        if(ticket!==sessionState.spare||await $.session.root()!==root||await $.session.id()!==engine)return false
      }
      row=await get($,'self',wait)
      if(row&&Object.keys(row).length)break
    }
    if(!localRecord(row)||row.worktreePath&&!cfg.discoverProjects||row.cliSessionId&&row.cliSessionId!==engine||
       !cfg.discoverProjects&&!same(row.cwd,root)||await $.session.root()!==root||await $.session.id()!==engine||
       ticket!==sessionState.spare)return false
    sessionState.sid=engine
    if(cfg.discoverProjects)sessionState.discovery={cwd:root,sid:sessionState.sid,attempts:0}
    if(cfg.discoverProjects&&(!await syncProjects($,sessionState.discovery)||ticket!==sessionState.spare))return false
    const self=descriptor(row)
    if(!self||self.project!==(project||sessionState.workspace)?.id)return false
    sessionState.workspace=project||sessionState.workspace
    sessionState.me=self
    sessionState.identified=true
    sessionState.spare=null
    return true
  }catch{return false}
}

export { attachedSide, attachSpare, bound, catalog, creationGrant, creationTool, descriptor, desktopAllowed, desktopParent, findProject, get, host, identify, localID, localRecord, same, sidebarEntry, spareRoot, startAllowed, syncProjects }
