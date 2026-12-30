// Generated from src/hooks.mjs by node build.mjs. Edit the sources in src/.

// src/state.mjs
// One in-memory state per registration.
function createState(cfg) {
  return {
    cfg,
    sessionState:{
      spare:undefined,sid:undefined,me:undefined,workspace:undefined,identified:false,
      identityCheck:undefined,discovery:undefined,
    },
    bridgeState:{
      busy:false,ticks:0,timer:undefined,
    },
    turnState:{
      active:undefined,pending:undefined,steering:undefined,last:undefined,lastAnswer:undefined,sequence:0,
      observation:undefined,metadata:new Map(),
    },
    planState:{
      planCheck:undefined,exitDisplay:undefined,planReminder:undefined,desktopCheck:undefined,modeFlight:undefined,
    },
    modelStore:{
      models:undefined,baseline:undefined,startModels:undefined,modelState:undefined,
      gatewayCache:undefined,gatewayLevels:undefined,usedGateway:undefined,gatewayRoute:undefined,
      desktopMenu:undefined,skillGate:undefined,skillRow:undefined,
    },
    creationState:{
      creation:undefined,createTargets:undefined,child:undefined,preparing:undefined,
    },
    reviewState:{
      review:undefined,toolTrace:undefined,reviewPrompts:false,nativeReviews:false,
      nativeScopes:false,nativeReview:undefined,restoredTurn:undefined,
      nativeIdleSent:false,desktopWaitEnabled:false,submittedPrompt:undefined,promptHooks:false,
    },
    questionState:{
      question:undefined,questionSeq:0,
    },
    taskState:{
      tree:undefined,taskSupport:undefined,stoppedTasks:new Map(),
    },
  }
}

const cfg = __TAPIT_SETTINGS__
const {sessionState,turnState,creationState,questionState,planState,modelStore,bridgeState,reviewState,taskState}=createState(cfg)

// src/transport.mjs
// Same Unicode limit as the private bridge. Slice a prefix, never a tail,
// and do not split a surrogate pair at the boundary.
const limit=240000
function boundedAnswer(text) {
  if(text.length<=limit)return {text}
  const chars=Array.from(text.slice(0,limit*2+1))
  return chars.length<=limit?{text}:{text:chars.slice(0,limit).join(''),truncated:true}
}
async function postLocal($,op,data,timeoutMs) {
  const res=await $.http.fetch('http://localhost/'+op,{
    socketPath:cfg.socket,method:'POST',redirect:'manual',timeoutMs,
    body:JSON.stringify({sid:sessionState.sid,id:sessionState.me?.id,project:sessionState.workspace?.id,launch:cfg.launch?.instance,...data})
  })
  if(!res.ok&&op==='ask')return {refused:true}
  if(!res.ok) throw Error('Tapit unavailable')
  return JSON.parse(res.text)
}
async function rpc($, op, data={}, timeoutMs=1700) {
  if(cfg.launch && !await bound($))throw Error('CLI project changed')
  return postLocal($,op,data,timeoutMs)
}
// Scoped to one step, and exclusively to visible text. Verify the CLI
// before the first batch and after every heartbeat. The bridge still
// checks the launch instance and registered directory for each batch.
function deltaSender($,current) {
  let verifiedPulse=null
  return async packet=>{
    if(cfg.launch&&verifiedPulse!==bridgeState.deltaPulse){
      const pulse=bridgeState.deltaPulse
      if(!await bound($))return 'stop'
      verifiedPulse=pulse
    }
    if(!current())return 'stop'
    try{
      const receipt=await postLocal($,'delta',packet,350)
      return receipt?.retire?'stop':'ok'
    }catch{return 'lost'}
  }
}
async function emit($,op,data) {
  try { return await rpc($,op,data) } catch { return {} }
}

// src/binding.mjs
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

// src/plans.mjs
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

// src/permissions.mjs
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

// src/catalog.mjs
// The engine resolves aliases, provider availability and organization caps.
// The picker exposes choices, not a guarantee that a provider will answer.
const levels=['low','medium','high','xhigh','max']
const publicModel=/^(?:sonnet|opus|haiku|fable|best|opusplan|claude-(?:sonnet|opus|haiku|fable)-[0-9]+(?:-[0-9]+)*)(?:\[1m\])?$/
const modelSlug=/^(?:[A-Za-z][A-Za-z0-9_-]*\/)?[A-Za-z][A-Za-z0-9_+-]*(?:\.[0-9][A-Za-z0-9_+-]*)*(?:@[0-9][A-Za-z0-9_+-]*)?$/
const privateModel=/(?:^|\/)(?:https?|file|ftp|localhost|default|inherit|private|auth|oauth|sk|pk|gh[pousr]|xox[a-z])(?:[\/_.@+-]|$)|^(?:claude-(?:sonnet|opus|haiku|fable)-|AKIA|ASIA|github_pat)|bearer|password|passwd|secret|token|credential|api[-_]?key|private[-_]?key|[a-z0-9]{21}/i
// Same bounded ID formats as models.go. A Bedrock route is still a custom ID.
const bedrockModel=/^bedrock\/(?:us|eu|apac|global)\.anthropic\.claude-(?:sonnet|opus|haiku|fable)-[0-9]+(?:-[0-9]+)*$/
const pooledModel=/^gateway\/[a-z][a-z0-9_-]{1,19}\/(?:sonnet|opus|haiku|fable)$/
// Magpie can route Claude through a provider-qualified deployment. Keep
// that exact ID (and any context marker) for both the picker and dispatch.
const magpieAlias=/^(?:(?:mythos-)?magpie-[0-9]{1,12}|magpie-[0-9]{1,12}\.anthropic\.claude-(?:opus|sonnet|haiku|fable)-[0-9]+(?:-[0-9]+)*)(?:\[1m\])?$/
function safeModel(id) {
  if(typeof id!=='string'||id.length<2||id.length>80||/[\r\n]/.test(id))return false
  if(publicModel.test(id)||magpieAlias.test(id))return true
  const base=id.replace(/\[1m\]$/,'')
  return (modelSlug.test(base)||bedrockModel.test(base)||pooledModel.test(base))&&!privateModel.test(base)
}
// Only recognize versioned Claude routes. A public list can contain unrelated
// providers and arbitrary text. Never derive traits, labels or permissions from it.
function desktopRoute(id) {
  if(!safeModel(id))return false
  const base=id.replace(/\[1m\]$/,'')
  return bedrockModel.test(base)||fixedModel.test(base.slice(base.lastIndexOf('/')+1))
}
// Desktop describes validation as the way to enumerate its actual picker.
// "/" cannot name a supported model. Only a matching native validation
// failure is useful. Do not persist a raw diagnostic, including in the log.
function parseDesktopMenu(text,activeModel) {
  const prefix='Unknown model "/". Available: '
  if(typeof text!=='string'||text.length>32768||!text.startsWith(prefix)||!text.endsWith('.'))return []
  try{
    const ids=JSON.parse('['+text.slice(prefix.length,-1)+']')
    if(!ids.length||ids.some(id=>typeof id!=='string')||
       new Set(ids).size!==ids.length||!ids.includes(activeModel))return []
    return ids.filter(safeModel)
  }catch{return []}
}
async function desktopModels($,activeModel,starting=false) {
  if(cfg.launch||!safeModel(activeModel)||!sessionState.me||!await bound($))return []
  const now=await $.clock.now()
  if(!Number.isSafeInteger(now))return []
  const cached=modelStore.desktopMenu
  // A background poll may find the just-launched target busy and cache
  // an empty list. Let the initial SDK prompt check once for itself.
  if(cached?.sid===sessionState.sid&&cached.until>now&&cached.active===activeModel&&
     (cached.ids.length||!starting||cached.starting))return cached.ids
  if(turnState.active||turnState.pending||planState.modeFlight||questionState.question||creationState.child){
    // A fresh native validation would touch a running Desktop turn. Keep
    // the last verified menu only for this engine and model until idle.
    return cached?.sid===sessionState.sid&&cached.active===activeModel?cached.ids:[]
  }
  const op='set_session_model',tool='mcp__ccd_session_mgmt__'+op
  const info=(await $.tool.list()).find(t=>t.mcp&&t.name===tool)
  if(!info?.description?.includes('model picker offers')||!info.description.includes('result lists them'))return []
  const menu=modelStore.desktopMenu={sid:sessionState.sid,active:activeModel,ids:[],starting,until:now+15000}
  try{
    const input={session_id:'self',model:'/'}
    if(!desktopAllowed(await $.tool.check({tool,input})))return []
    const before=await get($,'self')
    if(before.model!==activeModel||before.sessionId!==sessionState.me.id||before.isRunning&&!starting||
       descriptor(before)?.project!==sessionState.workspace.id||!await bound($)||turnState.active||turnState.pending||planState.modeFlight||questionState.question||creationState.child)return []
    const r=await $.mcp.call('ccd_session_mgmt',op,input)
    if(!r.isError||r.content?.length!==1||r.content[0].type!=='text')return []
    const ids=parseDesktopMenu(r.content[0].text,activeModel)
    if(!ids.length||modelStore.desktopMenu!==menu||!await bound($))return []
    const after=await get($,'self')
    if(after.sessionId!==before.sessionId||after.model!==activeModel||after.effort!==before.effort||
       descriptor(after)?.project!==sessionState.workspace.id||await $.session.model()!==activeModel)return []
    menu.ids=ids
    menu.until=now+300000
    return ids
  }catch{return []}
}
async function matchingGateway($) {
  const base=await $.env.get('ANTHROPIC_BASE_URL')
  return base===cfg.modelOrigin||base===cfg.modelOrigin+'/'
}
async function gatewayRoutes($,activeModel) {
  if(!cfg.modelOrigin||cfg.launch||!desktopRoute(activeModel))return []
  try{
    if(!await bound($)||!await matchingGateway($))return []
    const now=await $.clock.now()
    if(!Number.isSafeInteger(now))return []
    if(!modelStore.gatewayCache||modelStore.gatewayCache.sid!==sessionState.sid||now>=modelStore.gatewayCache.until){
      // Do not stall the control poll or issue requests from unbound projects.
      // Cache failures as well, including authentication prompts and redirects.
      const cache=modelStore.gatewayCache={sid:sessionState.sid,until:now+300000,ids:[]}
      $.clock.after(1,async()=>{
        try{
          if(cache!==modelStore.gatewayCache||cache.sid!==sessionState.sid||!await bound($)||!await matchingGateway($))return
          const res=await $.http.fetch(cfg.modelOrigin+'/v1/models?limit=1000',
            {method:'GET',redirect:'manual',timeoutMs:2600})
          if(cache!==modelStore.gatewayCache||cache.sid!==sessionState.sid||res.status!==200||
             typeof res.text!=='string'||res.text.length>2*1024*1024)return
          const page=JSON.parse(res.text)
          if(page?.has_more||!Array.isArray(page?.data)||page.data.length>1000)return
          cache.ids=[...new Set(page.data.map(item=>item?.id).filter(desktopRoute))]
        }catch{} // The local picker remains available.
      })
    }
    const list=modelStore.gatewayCache.ids
    return list.includes(activeModel)?list:[]
  }catch{return []}
}
// In 2.1.348 /config's Model row omits modelPicker and availableModels
// deployment IDs. Project only the safe model names; never send labels,
// descriptions, environment maps, or a gateway's address to the bridge.
async function pickerOptions($,row,activeModel,starting) {
  let picker,allowed,custom,discover=false
  try{
    allowed=await $.settings.read({key:'availableModels'})
    picker=await $.settings.read({key:'modelPicker'})
    discover=allowed===undefined&&picker===undefined
    if(!picker?.replaceBuiltInOptions)custom=await $.env.get("ANTHROPIC_CUSTOM_MODEL_OPTION")
  }catch{} // The original engine row still works on older hosts.
  // Desktop can report a whole set of generic aliases to /config while its
  // actual picker shows the gateway's concrete deployments.
  let native=[]
  if(!cfg.launch&&picker?.replaceBuiltInOptions!==true){
    try{native=await desktopModels($,activeModel,starting)}catch{}
  }
  const discovered=!native.length&&discover&&cfg.modelOrigin?await gatewayRoutes($,activeModel):[]
  const visible=new Set(row.options.filter(safeModel))
  const traits=new Map(),ids=new Set()
  function listed(id){
    if(allowed===undefined)return true
    if(!Array.isArray(allowed))return false
    if(allowed.includes(id))return true
    // The engine config row can retain all built-in aliases even under a
    // restricted picker. Only expand known Claude family/version entries.
    // Provider deployments must match their complete, exact ID.
    if(!publicModel.test(id))return false
    const clean=id.replace(/\[1m\]$/,'')
    const family=fixedModel.exec(id)?.[1]??clean
    if(!['opus','sonnet','haiku','fable'].includes(family))return false
    return allowed.some(item=>{
      if(item===family)return true
      if(typeof item!=='string'||fixedModel.exec(item)?.[1]!==family)return false
      return clean===family?visible.has(id):clean===item||clean.startsWith(item+'-')
    })
  }
  function add(id){
    if(!safeModel(id)||!listed(id))return
    ids.add(id)
  }
  if(safeModel(activeModel)&&(row.value===activeModel||visible.has(activeModel.split('-')[1])||
     !publicModel.test(activeModel)))add(activeModel)
  const options=Array.isArray(picker?.options)?picker.options:[]
  if(native.length){
    for(const id of native)add(id)
  }else if(picker?.replaceBuiltInOptions!==true){
    for(const id of visible)if(!discovered.length||!publicModel.test(id)||fixedModel.test(id))add(id)
    add(custom)
  }
  for(const entry of options){
    const id=entry?.model
    if(!safeModel(id))continue
    if(!native.length||native.includes(id))add(id)
    if(!publicModel.test(id)&&typeof entry.behavesAs==='string'&&fixedModel.test(entry.behavesAs))
      traits.set(id,entry.behavesAs)
  }
  if(!native.length&&picker?.replaceBuiltInOptions!==true&&Array.isArray(allowed)){
    for(const id of allowed)if(!publicModel.test(id))add(id)
  }
  for(const id of discovered)add(id)
  return {ids:[...ids],traits,native}
}
// An unchanged step effort can be interpreted as "use the target default".
// These are the two defaults reproduced on the Desktop 3P engine. A live
// step is better evidence than a family name. Neither is a saved setting.
function desktopDefault(id) {
  if(/(?:^|\/)claude-(?:sonnet|opus)-5-5(?:\[1m\])?$/.test(id))return 'medium'
  if(/(?:^|\/)claude-(?:sonnet|opus)-(?:4-6|5)(?:\[1m\])?$/.test(id))return 'high'
}

// src/effort.mjs
// The host treats a step whose effort equals the inherited level as if no
// effort had been picked. Only the two known collisions need a per-turn
// skill. Its first argument is a nonce, never executable user input.
const effortNonce=/^TAPIT-[a-f0-9]{8}-[a-f0-9]{4}-4[a-f0-9]{3}-[89ab][a-f0-9]{3}-[a-f0-9]{12}$/
async function effortCommand($,level) {
  if(cfg.launch||!['high','medium'].includes(level))return
  try{
    const name='tapit-cc:effort-'+level
    const all=(await $.command.list()).filter(c=>c.name===name)
    if(all.length===1&&all[0].source==='plugin'&&all[0].plugin==='tapit-cc')return name
  }catch{}
}
function submitEffort($,e,next) {
  if(e.origin?.kind!=='plugin'||e.origin.name!=='tapit-cc'||
     !/^tapit-cc:effort-(high|medium)$/.test(e.command?.name||''))return next(e)
  const p=turnState.pending?.skill
  if(!p||p.submitted||e.turnId||e.command.name!==p.name||e.command.args!==p.args.trim()||
     e.text!=='/'+p.name+' '+p.args)return {drop:'This Tapit message is no longer pending.'}
  p.submitted=true
  return next(e)
}
// Host versions differ in whether skill.prompt runs for a plugin's own
// command. Check the stored user row AND the invisible template row.
async function renderEffort($,e,next) {
  const p=turnState.pending?.skill
  if(!p?.submitted||p.rendered||e.skill!==p.name||e.pluginName!=='tapit-cc'||e.source!=='plugin'||
      e.frontmatter?.effort!==turnState.pending.effort||e.frontmatter?.['disable-model-invocation']!==true||
      !e.text?.endsWith('\n\n'+p.marker+'\n'))return next(e)
  const result=await next({...e,text:''})
  if(result?.text==='')p.rendered=true
  return result
}
async function appendEffort($,e,next) {
  const m=e.message
  if(e.agentId||e.origin?.kind!=='plugin'||e.origin.name!=='tapit-cc'||
     m?.type!=='user'||m.role!=='user'||m.content?.length!==1||m.content[0].type!=='text')return next(e)
  const raw=m.content[0].text
  if(e.door==='command'&&!m.isMeta){
    // A native hook may resume long after our caller timed out. Identify
    // only this plugin's command envelope, even with a new job in flight.
    // Don't retain expired user text or let a late command run as a plain
    // local prompt under the default model.
    const envelope=raw.match(/^<command-message>(tapit-cc:effort-(?:medium|high))<\/command-message>\n<command-name>\/\1<\/command-name>\n<command-args>(TAPIT-[a-f0-9-]{36}) /)
    const cmd=turnState.pending,p=cmd?.skill
    if(envelope&&effortNonce.test(envelope[2])&&(!p?.submitted||p.marker!==envelope[2]||p.seen)){
      const text='[Tapit: message expired before delivery]'
      modelStore.skillRow={text,skill:{marker:envelope[2],seen:true,expired:true}}
      return next({...e,message:{...m,content:[{type:'text',text}]}})
    }
    if(!p?.submitted||p.seen)return next(e)
    const exact='<command-message>'+p.name+'</command-message>\n<command-name>/'+p.name+'</command-name>\n<command-args>'+p.args.trim()+'</command-args>'
    modelStore.skillRow=cmd
    p.seen=true
    if(raw!==exact)return next(e)
    const result=await next({...e,message:{...m,content:[{type:'text',text:cmd.text}]}})
    if(result?.uuid===e.uuid&&result.message?.content?.length===1&&result.message.content[0].text===cmd.text)p.uuid=e.uuid
    return result
  }
  const p=modelStore.skillRow?.skill
  if(e.door==='prompt'&&m.isMeta&&p?.seen&&!p.rendered&&raw.startsWith('Base directory for this skill:')&&
     raw.endsWith('\n\n'+p.marker+'\n')){
    // A zero-length block is restored by some Desktop builds. A newline
    // removes the skill directory and opaque marker from the model context.
    const result=await next({...e,message:{...m,content:[{type:'text',text:'\n'}]}})
    p.rendered=result?.uuid===e.uuid&&result.message?.content?.length===1&&result.message.content[0].text==='\n'
    return result
  }
  return next(e)
}
async function sendEffort($,cmd,name) {
  const marker='TAPIT-'+cmd.key
  if(!effortNonce.test(marker)||!await bound($)||turnState.active||turnState.pending||planState.modeFlight)throw Error('Stale message')
  const token=turnState.pending={...cmd,skill:{name,marker,args:marker+' '+cmd.text}}
  try{
    $.clock.after(3600,async()=>{
      if(turnState.pending!==token)return
      token.skill.expired=true
      turnState.pending=null
      await emit($,'ack',{key:token.key,ok:false})
    })
    await $.command.run({command:name,args:token.skill.args})
  }catch(err){
    if(turnState.pending===token){token.skill.expired=true;turnState.pending=null;throw err}
  }
  // A returned command can have been blocked by a native prompt hook.
  // Only the matching initial step may acknowledge acceptance.
  return {deferred:true}
}

// src/models.mjs
async function modelChoices($,starting=false,first) {
  try{
    const rows=(await $.config.list()).filter(x=>x.key==='model'&&x.kind==='choice'&&
      x.provider?.plugin==='engine'&&x.provider.tier==='core')
    const row=rows[0]
    if(rows.length!==1||row.isLocked||!Array.isArray(row.options))return []
    let cap=-1,activeModel,perModel
    try{
      activeModel=await $.session.model()
      const ceiling=await $.settings.read({key:'maxEffortLevel'})
      cap=ceiling==null?levels.length-1:levels.indexOf(ceiling)
      perModel=await $.settings.read({key:'modelSettings'})
    }catch{} // Older hosts need not support either read.
    const {ids,traits,native}=await pickerOptions($,row,activeModel,starting)
    let inherited=!starting&&modelStore.baseline?.model===activeModel?modelStore.baseline.effort:undefined
    if(!starting&&!cfg.launch&&sessionState.me&&(inherited||native.length)){
      try{
        const hostRow=await get($,'self')
        if(hostRow.sessionId===sessionState.me.id&&descriptor(hostRow)?.project===sessionState.workspace?.id&&
           hostRow.model===activeModel&&await bound($)){
          if(levels.includes(hostRow.effort))inherited=undefined
          else if(native.length&&!inherited)inherited=desktopDefault(activeModel)
        }
      }catch{} // On older engines do not assume an explicit selection.
    }
    const command=inherited?await effortCommand($,inherited):undefined
    const modern=ids.includes('fable')||/^claude-(?:fable|opus|sonnet|haiku)-5-/.test(activeModel)
    const verified=modelStore.gatewayLevels
    const deployments=!cfg.launch&&cfg.userPlugin&&verified&&verified.sid===sessionState.sid&&
      verified.active===activeModel?verified.levels:undefined
    return ids.filter(id=>id!=='opusplan'||ids.includes('opus')&&ids.includes('sonnet')).map(id=>{
      const route=native.includes(id)&&desktopRoute(id)?id.slice(id.lastIndexOf('/')+1).replace(/^(?:us|eu|apac|global)\.anthropic\./,''):id
      const key=(traits.get(id)||route).replace(/\[1m\]$/,'')
      const limit=perModel?.[id]?.maxEffortLevel??perModel?.[id.replace(/\[1m\]$/,'')]?.maxEffortLevel
      const upper=limit==null?cap:Math.min(cap,levels.indexOf(limit))
      const pinned=key.startsWith('claude-')
      // The print CLI forwards explicit effort to custom deployments
      // without a behavesAs hint. Do not infer Desktop capabilities here.
      const direct=!!cfg.launch&&!publicModel.test(id)&&!traits.has(id)
      // Desktop recognizes Magpie's native reasoning aliases. The bridge
      // intersects this engine ceiling with both public gateway records.
      const magpie=!cfg.launch&&cfg.userPlugin&&magpieAlias.test(id)
      const all=direct||magpie|| (pinned?/^claude-(?:fable-|opus-(?:4-[789]|5(?:-|$))|sonnet-5(?:-|$)|haiku-5-5)/.test(key):modern&&publicModel.test(id))
      const fourSix=/^claude-(?:opus|sonnet)-4-6(?:-|$)/.test(key)
      // Desktop's settings fallback may list the gateway's raw provider/ID
      // instead of an alias. Only a matching local listing AND detail can
      // supply missing capabilities. Never override an explicit model hint.
      const deployment=!publicModel.test(id)&&!magpie&&!traits.has(id)
        ? starting&&first?.verifiedID===id ? first.levels
          : Array.isArray(deployments?.[id])?deployments[id]:undefined
        : undefined
      if(first&&deployment)(first.gateway??=[]).push(id)
      const efforts=levels.slice(0,upper+1).filter(level=>
        (!deployment||deployment.includes(level))&&(all||fourSix&&level!=='xhigh'||!fourSix&&!!deployment))
      first?.rows.push({id,efforts})
      if(id!==activeModel&&inherited&&efforts.includes(inherited)){
        const target=native.length?desktopDefault(key):fourSix?'high':'medium'
        if(inherited!==target){
          if(command){
            if(first?.model===id&&first.effort===inherited)first.command=command
            return {id,efforts}
          }
          if(first)first.omitted=inherited
          return {id,efforts:efforts.filter(v=>v!==inherited)}
        }
      }
      return {id,efforts}
    })
  }catch{return []}
}
async function canSelect($,cmd,probe) {
  if(!cmd.model)return !cmd.effort
  const current=await modelChoices($,false,probe)
  return current.some(m=>m.id===cmd.model&&(!cmd.effort||m.efforts.includes(cmd.effort)))
}
async function settingAllowed($,op,input) {
  const tool='mcp__ccd_session_mgmt__'+op
  if(!(await $.tool.list()).some(t=>t.name===tool&&t.mcp))return false
  const check=await $.tool.check({tool,input})
  return desktopAllowed(check)
}
async function readModel($,row,choices) {
  if(row?.sessionId!==sessionState.me?.id||descriptor(row)?.project!==sessionState.workspace?.id)return
  const actual=await $.session.model()
  if(!safeModel(actual))return
  if(row.model===undefined||row.model==='')return {model:actual}
  if(actual!==row.model)return
  const state={model:row.model}
  // A confirmed child or a switch to a previously verified deployment
  // can replace the original numeric alias as the active model.
  const meta=modelStore.gatewayLevels
  if(meta?.sid===sessionState.sid&&Array.isArray(meta?.levels[actual]))modelStore.gatewayRoute=actual
  if(cfg.userPlugin&&modelStore.gatewayRoute===actual)state.gatewayRoute=true
  if(!levels.includes(row.effort))return state
  state.effort=row.effort
  if(row.isRunning||turnState.active||turnState.pending||questionState.question)return state
  const here=choices.find(m=>m.id===row.model)
  const other=choices.find(m=>m.id!==row.model)
  const modelOnly=here&&!publicModel.test(row.model)&&!here.efforts.length
  const effort=modelOnly?row.effort:here?.efforts.find(v=>v!==row.effort)
  if(!here||!modelOnly&&!here.efforts.includes(row.effort))return state
  // Availability of an unrelated model or tool is not a prerequisite.
  // modelChange rechecks the precise tool and input before every mutation.
  try{
    if(other&&await settingAllowed($,'set_session_model',{session_id:'self',model:other.id})||
       !modelOnly&&effort&&await settingAllowed($,'set_session_effort',{session_id:'self',effort}))state.writable=true
  }catch{}
  return state
}
async function modelChange($,cmd) {
  const choices=await modelChoices($),row=await get($,'self')
  const state=await readModel($,row,choices)
  if(!state?.writable||cmd.previous!==state.model||cmd.previousLevel!==state.effort)return
  const picked=choices.find(m=>m.id===cmd.model)
  if(!picked)return
  let op,input
  if(picked.id!==state.model&&!cmd.effort){
    op='set_session_model';input={session_id:'self',model:picked.id}
  }else if(picked.id===state.model&&cmd.effort!==state.effort&&picked.efforts.includes(cmd.effort)){
    op='set_session_effort';input={session_id:'self',effort:cmd.effort}
  }else return
  if(!await settingAllowed($,op,input))return
  const fresh=await get($,'self')
  if(fresh.sessionId===sessionState.me?.id&&descriptor(fresh)?.project===sessionState.workspace?.id&&!fresh.isRunning&&
     fresh.model===state.model&&fresh.effort===state.effort&&await $.session.model()===state.model)return {op,input}
}
// Desktop documents Sonnet and Haiku as cheaper start_session choices.
// Never offer an upgrade: Desktop can ignore it and start the wrong model.
const fixedModel=/^claude-(sonnet|opus|haiku|fable)-[0-9]+(?:-[0-9]+)*(?:\[1m\])?$/
function matchesFirstModel(expected,actual) {
  return expected===actual||typeof actual==='string'&&['sonnet','haiku'].includes(expected)&&fixedModel.exec(actual)?.[1]===expected
}
function firstLevels(id,upper,modern) {
  const key=id.replace(/\[1m\]$/,'')
  if(/^(?:sonnet|haiku)$/.test(key)){
    if(!modern)return key==='sonnet'?levels.slice(0,Math.min(3,upper+1)):[]
  }else if(/^claude-(?:opus|sonnet)-4-6(?:-|$)/.test(key)){
    return levels.slice(0,upper+1).filter(v=>v!=='xhigh')
  }else if(!/^claude-(?:fable-5|opus-(?:4-[789]|5)|sonnet-5|haiku-5-5)(?:-|$)/.test(key))return []
  return levels.slice(0,upper+1)
}
async function firstChoices($,row,choices,report) {
  try{
    if(!cfg.create||cfg.launch||turnState.active||turnState.pending||creationState.child||planState.modeFlight||questionState.question||!row||row.isRunning||row.sessionId!==sessionState.me.id||
       descriptor(row)?.project!==sessionState.workspace.id||
       !safeModel(row.model)||row.model!==await $.session.model())return []
    if(!(await $.tool.list()).some(x=>x.mcp&&x.name==='mcp__ccd_session__start_session'))return []
    const id=row.model,here=choices?.find(m=>m.id===id)
    if(!here)return []
    const gated=await nativeFirst($,id,choices)
    if(gated){
      report.gated=true
      return gated
    }
    // behavesAs supplies engine capabilities. It says nothing about the
    // separate Desktop service's price tier for this gateway deployment.
    if(!publicModel.test(id))return [{id,efforts:here.efforts.filter(v=>levels.indexOf(v)<=levels.indexOf(row.effort))}]
    if(!fixedModel.test(id)||!levels.includes(row.effort))return []
    const parent=fixedModel.exec(id)[1]
    const cap=await $.settings.read({key:'maxEffortLevel'})
    const upper=Math.min(levels.indexOf(row.effort),cap===undefined?levels.length-1:levels.indexOf(cap))
    if(upper<0)return []
    const modern=choices.some(m=>m.id==='fable')||/^claude-(?:fable|opus|sonnet|haiku)-5(?:-|$)/.test(id)
    const families=parent==='opus'?['opus','sonnet','haiku']:parent==='sonnet'?['sonnet','haiku']:[parent]
    const permitted=[id]
    for(const family of families){
      const ids=choices.map(m=>m.id).filter(name=>fixedModel.exec(name)?.[1]===family)
      // Prefer exact picker IDs. If the engine lists only a family alias,
      // request that alias and require a matching family on the child.
      if(!ids.length&&family!==parent&&choices.some(m=>m.id===family))ids.push(family)
      for(const name of ids)if(name!==id)permitted.push(name)
    }
    return permitted.map(id=>({id,efforts:firstLevels(id,upper,modern)}))
  }catch{return []}
}
async function nativeFirst($,id,choices) {
  if(!cfg.userPlugin||cfg.launch||!cfg.create||!choices?.length)return false
  let offered=choices
  const menu=modelStore.desktopMenu
  if(menu?.sid===sessionState.sid&&menu.active===id&&menu.ids.length){
    if(!menu.ids.includes(id)||choices.some(m=>!menu.ids.includes(m.id)))return false
  }else{
    // An engine can keep using a previous Magpie alias while its configured
    // picker advertises provider IDs. Only verified deployments may be
    // forwarded to an independent child. No generic alias expands this set.
    const verified=modelStore.gatewayLevels
    if(!verified||verified.sid!==sessionState.sid||verified.active!==id)return false
    offered=choices.filter(m=>m.id===id||Array.isArray(verified.levels[m.id]))
    if(offered.length<2)return false
  }
  const other=offered.find(m=>m.id!==id)
  const tools=await $.tool.list()
  if(!tools.some(t=>t.mcp&&t.name==='mcp__ccd_session_mgmt__detach_session'))return false
  if(other&&!await settingAllowed($,'set_session_model',{session_id:'self',model:other.id}))return false
  return await settingAllowed($,'set_session_effort',{session_id:'self',effort:'low'})?offered:false
}

// src/progress.mjs
// Read only completed, main-session Desktop tools. Never turn free-form
// assistant text, failed calls or an application action into a send button.
const wrapTool='mcp__ccd_turn__wrap_up'
const planTool='mcp__ccd_turn__update_plan'
function visibleField(value,limit) {
  if(typeof value!=='string'||value.length>limit||/[\x00-\x08\x0b\x0c\x0e-\x1f\x7f-\x9f\u202a-\u202e\u2066-\u2069]/.test(value))return
  return value.trim()||undefined
}
function planChange(previous,input) {
  if(input.advance===true&&previous?.length&&!input.items){
    const i=previous.findIndex(item=>item.state==='in_progress')
    if(i<0)return previous
    const plan=previous.slice()
    plan[i]={...plan[i],state:'completed'}
    if(plan[i+1]?.state==='pending')plan[i+1]={...plan[i+1],state:'in_progress'}
    return plan
  }
  if(!Array.isArray(input.items)||!input.items.length||input.items.length>24)return
  const plan=[]
  for(const item of input.items){
    const text=visibleField(item?.content,180)
    if(!text||!['completed','in_progress','pending'].includes(item.status))return
    plan.push({text,state:item.status})
  }
  return plan
}
function wrapInfo(call) {
  const input=call.input
  const recap=visibleField(input.recap,400),ask=visibleField(input.ask,250)
  const out={recap,ask}
  if(!Array.isArray(input.actions)||input.blocked===true&&!ask)return out
  const replies=[]
  for(const choice of input.actions.slice(0,6)){
    const label=visibleField(choice?.label,60)
    // Desktop also tags ordinary verification replies with action=verify.
    // Forward only the chosen text. Never execute an application action.
    if(!label||Object.keys(choice).some(k=>k!=='label'&&(k!=='action'||choice.action!=='verify'))||
       /^[!\/]|[\r\n\t]/.test(label)||replies.includes(label))continue
    replies.push(label)
  }
  if(replies.length&&/^[A-Za-z0-9_.:-]{1,256}$/.test(call.tool_use_id)) {
    out.replies=replies
    out.reply_to=call.tool_use_id
  }
  return out
}
function turnCards(rows,proposalSteps,deliveries,visuals) {
  const cards=new Map()
  const failed=new Set(),succeeded=new Set(),seen=new Set()
  for(const row of rows)if(row?.role==='user'&&Array.isArray(row.toolResults))
    for(const result of row.toolResults){
      if(!result?.tool_use_id)continue
      if(result.isError)failed.add(result.tool_use_id)
      else if(result.isError===false||result.result!==undefined||typeof result.text==='string')succeeded.add(result.tool_use_id)
    }
  let plan,wrap,last=-1,files=[],fileStep=-1,caption
  function finish(current) {
    if(deliveries&&files.length)deliveries.set(last<0?fileStep:last,{files,caption})
    if(last<0||!plan&&!wrap)return
    const data={...wrap}
    if(plan)data.plan=plan
    // A completed proposal already has its own native card. Its standalone
    // wrap-up would otherwise reappear after the user resolves the card.
    if(proposalSteps?.has(last)&&!data.ask&&!data.replies)delete data.recap
    if(!current){delete data.replies;delete data.reply_to}
    if(data.recap===rows[last].text?.trim())delete data.recap
    if(data.plan||data.ask||data.recap||data.replies)cards.set(last,data)
  }
  for(let i=0;i<rows.length;i++){
    const row=rows[i]
    if(row?.role==='user'&&!row.toolResults?.length){
      finish(false)
      last=-1;plan=undefined;wrap=undefined
      files=[];fileStep=-1;caption=undefined
      continue
    }
    if(row?.role!=='assistant')continue
    if(row.text?.trim())last=i
    if(!Array.isArray(row.toolUses))continue
    for(const call of row.toolUses){
      const id=call?.tool_use_id
      if(!id||!call.input||seen.has(id)||call.isError||failed.has(id)||
         (!succeeded.has(id)&&call.result===undefined))continue
      seen.add(id)
      if(call.tool===planTool)plan=planChange(plan,call.input)
      if(call.tool===wrapTool)wrap=wrapInfo(call)
      // A widget is a separate assistant item in the Desktop transcript.
      // Keep it at its original position between the prose and the recap.
      if(visuals&&call.tool==='mcp__visualize__show_widget'&&
         !row.agentId&&!row.agent_id&&!row.isMeta&&!row.isSynthetic){
        const code=call.input.widget_code
        if(typeof code==='string'&&code.length<=384*1024&&code.trim()&&!code.includes('\0')){
          const list=visuals.get(i)||[]
          list.push(code)
          visuals.set(i,list)
        }
      }
      // Only completed native deliveries, never a path in assistant text,
      // a failed attempt or an intermediate tool's image result.
      if(deliveries&&call.tool==='SendUserFile'&&Array.isArray(call.input.files)&&
         !row.agentId&&!row.agent_id&&!row.isMeta&&!row.isSynthetic){
        for(const path of call.input.files){
          if(files.length>=128)break
          if(typeof path!=='string'||!path.startsWith('/')||visibleField(path,4096)!==path||
             /[\r\n\t]/.test(path)||files.includes(path))continue
          fileStep=i
          files.push(path)
          caption??=visibleField(call.input.caption,400)
        }
      }
    }
  }
  finish(true)
  return cards
}
function currentSuggestion(rows,cmd) {
  if(!Array.isArray(rows))return false
  for(const card of turnCards(rows).values())
    if(card.reply_to===cmd.suggestion&&card.replies?.includes(cmd.text))return true
  return false
}

// src/suggested.mjs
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

// src/historyImages.mjs
// The normal transcript has stable row UUIDs but only joined text. The
// Messages API form has the original image blocks and no UUIDs. Compare the
// ordered main-user rows, excluding tool results in *both* representations.
// A merged, shifted or ambiguous prompt never inherits a neighbour's image.
function inputPrompt(row) {
  return row?.role==='user'&&!row.toolResults?.length&&!row.toolUses?.length&&!row.isMeta&&!row.isSynthetic&&
    !row.agentId&&!row.agent_id&&!row.name&&typeof row.text==='string'&&
    !/^\s*(?:<side-sessions-event|<local-command-|<command-name>|<system-reminder>|<task-notification>|Background \(from the session that started this one\):|The [^\n]+ plugin sent a message:)/.test(row.text)
}
function apiPrompt(row) {
  if(row?.role!=='user'||!Array.isArray(row.content)||row.content.some(b=>b?.type==='tool_result'))return
  const blocks=row.content.filter(b=>b?.type!=='text'||typeof b.text!=='string'||
    !b.text.trim().startsWith('<system-reminder>')||!b.text.trim().endsWith('</system-reminder>'))
  if(!blocks.length)return
  const text=blocks.filter(b=>b?.type==='text').map(b=>b.text)
  if(text.some(x=>typeof x!=='string'))return
  const joined=text.join('\n')
  if(!inputPrompt({...row,text:joined}))return
  const images=blocks.every(b=>b?.type==='text'||b?.type==='image')?blocks.filter(b=>b.type==='image'):[]
  return {text:joined,images}
}
function imageRows(rows,api,start,end) {
  const messages=api.map(apiPrompt).filter(Boolean)
  const empty=new Map(),out=new Map(),ids=new Set()
  let j=messages.length
  for(let i=rows.length-1;i>=start;i--){
    const row=rows[i]
    if(!inputPrompt(row))continue
    const message=messages[--j]
    if(!message||row.text!==message.text||typeof row.uuid!=='string'||!row.uuid||ids.has(row.uuid))return empty
    ids.add(row.uuid)
    if(i<end&&message.images.length)out.set(i,message.images)
  }
  // The API may move the cut back to a preceding clean prompt. It must
  // not add a prompt if the requested range already began on that row.
  return j>0&&(start===0||inputPrompt(rows[start]))?empty:out
}
// Match only successful, unique main-session calls. Neither filenames
// nor tool arguments grant access to files. Use only inline result blocks.
function viewedRows(rows,api,start,end,views) {
  const calls=new Map(),results=new Map(),seen=new Set()
  const main=row=>row&&!row.isMeta&&!row.isSynthetic&&!row.agentId&&!row.agent_id&&!row.name
  for(let i=0;i<rows.length;i++){
    const r=rows[i]
    if(!main(r))continue
    if(r.role==='assistant')for(const call of r.toolUses||[]){
      const id=call?.tool_use_id
      if(typeof id!=='string'||!id)continue
      const blocked=calls.has(id)||call.isError||!call.tool||
        ['mcp__visualize__show_widget','SendUserFile','mcp__ccd_turn__wrap_up','Agent','Task'].includes(call.tool)
      calls.set(id,blocked?-1:i)
    }
    if(r.role==='user')for(const result of r.toolResults||[]){
      const id=result?.tool_use_id
      results.set(id,results.has(id)||result?.isError?-1:i)
    }
  }
  const matched=new Map()
  for(const row of api){
    if(!main(row)||row.role!=='user'||!Array.isArray(row.content))continue
    for(const b of row.content){
      if(b?.type!=='tool_result')continue
      const id=b.tool_use_id,call=calls.get(id),result=results.get(id)
      if(seen.has(id)){matched.delete(id);continue}
      seen.add(id)
      if(!(call>=0)||result!==undefined&&result<=call||b.is_error||!Array.isArray(b.content))continue
      const index=result!==undefined&&!rows[result].text?.trim()?result:call
      if(index<start||index>=end||rows[index].text?.trim())continue
      const images=b.content.filter(c=>c?.type==='image'&&inlineInput(c)).slice(0,128)
      if(images.length)matched.set(id,{index,images})
    }
  }
  for(const [id,{index,images}] of matched){
    const list=views.get(index)?.images||[]
    views.set(index,{id,images:list.concat(images).slice(0,128)})
  }
}

async function pageImages($,rows,end,limit,views) {
  const id=sessionState.me?.id,sid=sessionState.sid,tail=rows[rows.length-1]?.uuid
  if(!id||!sid||!tail||end<1||rows.length>4096)return
  let start=end,n=0,user=false
  while(start>0&&n<=limit){
    const row=rows[--start]
    if(inputPrompt(row)&&row.uuid)user=true
    if(row?.text?.trim()&&(row.role==='user'||row.role==='assistant'))n++
  }
  if(!user&&!views)return
  // Cache only a short-lived negative result. No media, messages or
  // model-request contents are retained after a history read.
  const first=rows[start]?.uuid,last=rows.length-start,prior=sessionState.noImages
  if(first&&prior&&prior.tail===tail&&prior.first===first&&prior.last===last&&prior.views===!!views&&prior.until>bridgeState.ticks)return
  try{
    if(!await bound($))return
    const api=await $.session.messages({as:'api',last})
    if(!Array.isArray(api)||api.length>4096||sessionState.sid!==sid||sessionState.me?.id!==id)return
    const viewed=new Map()
    if(views)viewedRows(rows,api,start,end,viewed)
    if(!viewed.size&&!api.some(r=>r?.role==='user'&&Array.isArray(r.content)&&r.content.some(b=>b?.type==='image'))){
      sessionState.noImages={first,tail,last,views:!!views,until:bridgeState.ticks+40}
      return
    }
    const matched=imageRows(rows,api,start,end)
    if(!matched.size&&!viewed.size)return
    const check=await $.session.messages({last:1})
    if(!Array.isArray(check)||check.length!==1||check[0]?.uuid!==tail||sessionState.sid!==sid||
       sessionState.me?.id!==id||!await bound($))return
    for(const [index,v] of viewed){
      views.set(index,v)
      matched.set(index,v.images)
    }
    return matched
  }catch{} // A legacy/denied API view must not take ordinary history down.
}

const chunkChars=1536*1024
function inlineInput(block) {
  const source=block?.source
  if(source?.type!=='base64'||Object.keys(source).some(k=>!['type','data','media_type'].includes(k)))return
  const media=source.media_type,data=source.data
  if(typeof data!=='string'||!data.length||data.length%4||data.length>4*Math.ceil(16*1024*1024/3))return
  const padding=data.endsWith('==')?2:data.endsWith('=')?1:0
  const size=data.length/4*3-padding
  if(size>16*1024*1024||/[^A-Za-z0-9+/=]/.test(data)||data.indexOf('=')!==(padding?data.length-padding:-1))return
  if(!(media==='image/png'&&data.startsWith('iVBORw0KGgo')||media==='image/jpeg'&&data.startsWith('/9j/')||
       media==='image/webp'&&data.startsWith('UklGR')||media==='image/gif'&&data.startsWith('R0lGOD')))return
  return {media,data,size}
}
// Transfer only for entries that actually fit this page, newest first.
// The page acknowledgement stays small and carries no encoded images.
async function sendPageImages($,key,entries,images) {
  if(!images?.size)return
  const id=sessionState.me?.id,sid=sessionState.sid
  let budget=32*1024*1024,sequence=0
  try{
    const deadline=await $.clock.now()+3100
    for(let i=entries.length-1;i>=0;i--){
      const entry=entries[i],step=entry.step
      for(const image of images.get(step)||[]){
        const source=inlineInput(image)
        if(!source||source.size>budget)continue
        const {media,data,size}=source
        for(let pos=0;pos<data.length;pos+=chunkChars){
          if(sessionState.sid!==sid||sessionState.me?.id!==id||!await bound($)||await $.clock.now()>=deadline)return
          const inputImage={step,sequence,size,offset:pos/4*3,media,data:data.slice(pos,pos+chunkChars)}
          const receipt=await rpc($,'history/image',{key,inputImage},700)
          if(!receipt?.accepted||receipt.complete!==(pos+chunkChars>=data.length))return
        }
        budget-=size
        sequence++
        if(entry.imageOnly)entry.text=''
      }
    }
  }catch{} // Leave a placeholder on partial transfer, never retry a chunk.
}

// src/history.mjs
// Naming the normal 4096-row window asks the host for stable row UUIDs.
// SessionMessage has no timestamp. Never sample a clock while reading history.
async function transcript($) {
  try { return await $.session.messages({last:4096}) }
  catch { return $.session.messages() } // Older hosts may only accept a bare read.
}
async function observedMS($) {
  try {
    const ms=await $.clock.now()
    if(Number.isSafeInteger(ms)&&ms>=946684800000&&ms<4102444800000)return ms
  }catch{}
}
async function beginObservation($,text) {
  const sent=await observedMS($)
  try {
    // A repeated prompt and answer alone cannot identify a new turn.
    const rows=await $.session.messages({last:1})
    if(!Array.isArray(rows))return
    if(!rows.length)return {sent,text}
    const tail=rows[rows.length-1].uuid
    if(typeof tail==='string'&&tail)return {sent,text,tail}
  }catch{}
}
function remember(row,i,info) {
  turnState.metadata.set(row.uuid||i,{role:row.role,end:row.text.slice(-96),info})
  if(turnState.metadata.size>300)turnState.metadata.delete(turnState.metadata.keys().next().value)
}
function recordAnswer(rows,i,info,e,start,end) {
  const row=rows[i]
  if(row.uuid&&turnState.metadata.has(row.uuid))return
  const anchor=start?.tail?rows.findIndex(r=>r.uuid===start.tail):-1
  if(start?.tail&&(anchor<0||anchor>=i))return
  if(start&&typeof row.uuid==='string'&&row.uuid&&!e.isAborted&&
     (!e.reason||e.reason==='answer')&&e.answer&&row.text===e.answer){
    if(end)info.sent_at_ms=end
    if(Number.isSafeInteger(e.durationMs)&&e.durationMs>0&&e.durationMs<=604800000)info.duration_ms=e.durationMs
    // The prompt may already be the tail at turn.start. Ignore tool-only rows.
    for(let j=i-1;start.sent&&j>=Math.max(0,anchor);j--){
      const prompt=rows[j]
      if(prompt.role!=='user'||!prompt.text)continue
      if(typeof prompt.uuid==='string'&&prompt.uuid&&prompt.text===start.text&&!turnState.metadata.has(prompt.uuid)){
        remember(prompt,j,{sent_at_ms:start.sent})
      }
      break
    }
  }
  remember(row,i,info)
}
// Tool IDs in this turn's trace establish order even when the transcript
// contains older turns. Keep the boundary on the user row's stable UUID so
// it survives the final snapshot, which releases the live trace.
function recordSteerPositions(rows, turn) {
  const trace=reviewState.toolTrace
  if(!turn?.tid||turnState.active!==turn||trace?.turn!==turn||!trace.telemetry?.calls?.size)return
  let through=0
  for(let i=0;i<rows.length;i++){
    const row=rows[i]
    if(row.isMeta||row.isSynthetic||row.agentId||row.agent_id)continue
    if(row.role==='assistant'){
      for(const tool of row.toolUses||[]){
        const seq=trace.telemetry.calls.get(tool?.tool_use_id)?.seq
        if(Number.isSafeInteger(seq)&&seq>through)through=seq
      }
    }else if(through&&row.role==='user'&&row.uuid&&row.text?.trim()&&!row.toolResults?.length&&
             !turnState.metadata.has(row.uuid)){
      remember(row,i,{steer:{turn:turn.tid,through}})
    }
  }
}
// An assistant update followed by a tool belongs to the process. Never
// infer this from wording, or fold an unconfirmed last answer on the phone.
function processRows(rows,views) {
  const out=new Map(),calls=reviewState.toolTrace?.telemetry?.calls
  let turn,after,last=-1
  for(let i=0;i<rows.length;i++){
    const r=rows[i],view=views.get(i)
    if(r.role==='user'&&!r.toolResults?.length){
      turn='cc-'+i;after=undefined;last=-1
      continue
    }
    if(r.isMeta||r.isSynthetic||r.agentId||r.agent_id)continue
    if(r.role==='assistant'&&r.text?.trim()){
      last=i
      out.set(i,{kind:'answer',turn,after})
    }
    for(const call of r.role==='assistant'?r.toolUses||[]:[]){
      const seq=calls?.get(call?.tool_use_id)?.seq
      if(seq)after='cc-'+seq
      if(last>=0&&!['AskUserQuestion','SendUserFile','mcp__ccd_turn__wrap_up','mcp__ccd_turn__update_plan'].includes(call?.tool))
        out.get(last).kind='note'
    }
    if(view){
      const seq=calls?.get(view.id)?.seq
      out.set(i,{kind:'view',turn,after:seq?'cc-'+seq:after,viewed:view.images.length})
    }
  }
  return out
}
async function history($, before, limit, imageKey, taskReports, owner, delivered, widgets, process, steerPosition) {
  const turn=turnState.active
  const rows=await transcript($)
  if(!Array.isArray(rows))throw Error('No transcript')
  if(steerPosition)recordSteerPositions(rows,turn)
  let i=before?Math.min(before,rows.length):rows.length
  const views=process?new Map():undefined
  const images=imageKey?await pageImages($,rows,i,limit,views):undefined
  const activity=views?processRows(rows,views):undefined
  let proposals=[]
  if(!cfg.launch&&taskReports)try{proposals=proposalRows(rows)}catch{}
  const deliveries=!cfg.launch&&delivered?new Map():undefined
  const visuals=!cfg.launch&&widgets?new Map():undefined
  const cards=turnCards(rows,new Set(proposals.map(p=>p.step)),deliveries,visuals)
  // Leave space for the page and other metadata in the 2 MiB local RPC.
  // Count escaped JSON units, including up to three UTF-8 bytes per unit.
  let remaining=384*1024
  const entries=[]
  let bytes=0,more=false
  while(i>0) {
    const row=rows[--i]
    const marker=activity?.get(i)
    const view=marker?.kind==='view'
    const imageOnly=!view&&images?.has(i)&&!row.text?.trim()
    const delivery=deliveries?.get(i)
    const visual=visuals?.get(i)
    if(!['user','assistant'].includes(row.role)||!row.text?.trim()&&!view&&!imageOnly&&!delivery&&!visual)continue
    if(entries.length>=limit||bytes>=20000){more=true;break}
    if(visual){
      const cost=JSON.stringify(visual).length+16
      if(cost>remaining&&entries.length){more=true;break}
      if(cost<=remaining){widgets[i]=visual;remaining-=cost}
    }
    const text=view?'':imageOnly?'[Image]':row.text?.trim()?row.text.slice(0,12000).replace(/[\ud800-\udbff]$/,''):
      delivery?delivery.caption||'[File]':widgets?.[i]?'':'[Visualization]'
    if(delivery){
      const paths=[]
      for(const path of delivery.files){
        if(bytes+path.length>48000)break
        paths.push(path)
        bytes+=path.length
      }
      if(paths.length)delivered[i]=paths
    }
    bytes+=text.length
    const tag=turnState.metadata.get(row.uuid||i)
    const info=tag&&row.role===tag.role&&tag.end===row.text.slice(-96)&&(!tag.info.steer||steerPosition)?tag.info:{}
    const progress=cards.get(i)
    if(progress)bytes+=JSON.stringify(progress).length
    const tagProcess=marker&&(marker.kind==='answer'||!delivery&&!visual&&!progress)?{process:marker}:{}
    entries.unshift({...tagProcess,...(view?{intermediate:true}:{}),...(imageOnly?{imageOnly}:{}),...(progress?{progress}:{}),step:i,role:view?'assistant':row.role,text,truncated:!imageOnly&&text.length<(row.text?.length||0),...info})
  }
  if(images){
    await sendPageImages($,imageKey,entries,images)
    for(const e of entries)delete e.imageOnly
  }
  if(taskReports)try{
    taskReports.push(...await proposalReports($,proposals,entries,owner))
  }catch{} // A missing or malformed optional card cannot hide ordinary history.
  return {session_id:sessionState.me.id,entries,more}
}

// src/creation.mjs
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

// src/management.mjs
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

// src/questions.mjs
// Leave the native dialog in place. Only an actual user's reply to the same
// checked call can win the race. Returning first cancels the outstanding next.
async function askUser($,e,next) {
  if(!sessionState.workspace||!turnState.active||questionState.question||e.agentId||!e.tool_use_id||next.origin?.plugin!=='engine'||
     e.tool!=='AskUserQuestion'||e.answers||e.response)return next(e)
  const q={turn:turnState.active,call:e.tool_use_id,token:String(++questionState.questionSeq),signal:next.signal}
  questionState.question=q
  const phone=new Promise(resolve=>{q.resolve=resolve})
  try {
    const result=await Promise.race([next(e),phone])
    if(q.confirm&&result===q.reply)q.confirm(true)
    return result
  }finally{
    if(questionState.question===q)questionState.question=null
    if(q.confirm)q.confirm(false)
  }
}
function checkedQuestion(e,next,native) {
  const q=questionState.question,input=e.input
  if(!q||q.turn!==turnState.active||e.tool_use_id!==q.call||e.agentId||next.origin?.plugin!=='engine')return
  q.report=undefined
  if(native.decision!=='ask'||native.rule||native.hook||native.plugin||native.ceiling||native.isCeilingUnread||
     e.ceiling||e.isCeilingUnread||e.isReadOnly!==true||input?.answers||input?.response||
     !Array.isArray(input?.questions)||input.questions.length<1||input.questions.length>4)return
  const questions=[]
  for(const x of input.questions){
    if(!x||typeof x.question!=='string'||typeof x.header!=='string'||typeof x.multiSelect!=='boolean'||
       !Array.isArray(x.options)||x.options.length<2||x.options.length>4||
       x.options.some(o=>!o||typeof o.label!=='string'||o.preview||
         o.description!==undefined&&typeof o.description!=='string'))return
    questions.push({id:'q'+questions.length,header:x.header,question:x.question,multiple:x.multiSelect,
      allow_custom:true,options:x.options.map(o=>({label:o.label,description:o.description||''}))})
  }
  q.original=input.questions
  q.report={tid:q.turn.tid,call:q.call,token:q.token,questions,draftID:''}
}
async function answerQuestion($,cmd) {
  const q=questionState.question,a=cmd.answer,report=q?.report
  if(!q?.report||q.turn!==turnState.active||q.signal?.aborted||q.token!==cmd.token||q.confirm||
     cmd.tid!==q.turn.tid||a?.session_id!==sessionState.me.id||a.turn_id!==cmd.tid||a.call_id!==q.call||
     !Array.isArray(a.answers)||a.answers.length!==q.original.length||!await bound($)||
     q!==questionState.question||q.turn!==turnState.active||q.signal?.aborted||q.confirm||q.report!==report)throw Error('Question unavailable')
  const answers=Object.create(null)
  for(const item of q.report.questions){
    const reply=a.answers.find(r=>r.id===item.id)
    if(!Array.isArray(reply?.selected)||new Set(reply.selected).size!==reply.selected.length)throw Error('Invalid answer')
    const labels=reply.selected.map(i=>{
      if(!Number.isInteger(i)||!item.options[i])throw Error('Invalid option')
      return item.options[i].label
    })
    if(reply.custom?.trim())labels.push(reply.custom)
    if(!labels.length||!item.multiple&&labels.length!==1)throw Error('Invalid selection')
    answers[item.question]=labels.join(', ')
  }
  q.reply={result:{questions:q.original,answers}}
  const won=await new Promise(confirm=>{q.confirm=confirm;q.resolve(q.reply)})
  if(!won)throw Error('Native answer won')
  return {}
}

// src/review.mjs
// Same shape as pendingToken on the private bridge. The initial wait and
// the final receipt must both belong to this live invocation.
const reviewToken=/^[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}\.[0-9a-f]{64}$/

// Only the actual classic.PermissionRequest callback can enter this wait.
// A missing or invalid response must leave that callback unanswered.
async function reviewPrompt($,e,next,t,call,ask,policy,promptSlot){
  const input=project(e.tool,e.input)
  if(!input)return
  const current={turn:t,call,promptSlot,signal:next.signal,version:policy.version,mode:policy.value,id:sessionState.me.id,sid:sessionState.sid,pulses:0}
  const slot=reviewState.toolTrace?.last
  if(slot?.eligible&&slot.call===call&&slot.tool===e.tool)slot.review=current
  reviewState.review=current
  ask.hostManaged=true
  ask.review={}
  try{
    for(let i=0;turnState.active===t&&reviewState.review===current&&!current.invalid&&!next.signal?.aborted;i++){
      let reply
      try{reply=await rpc($,'ask',ask,6500)}catch{
        if(ask.review.token&&await resumeReview($,current,next.budget?.remainingMs))continue
        return
      }
      if(reply.retire||reply.refused)return
      if(reply.tid!==t.tid||reply.call!==call||reply.sid!==sessionState.sid)return
      if(!i){
        if(reply.choice!=='wait'||typeof reply.token!=='string'||!reviewToken.test(reply.token))return
        ask.review.token=reply.token
        current.negotiated=true
        continue
      }
      if(reply.token!==ask.review.token)return
      if(reply.choice==='retry'){
        if(await resumeReview($,current,next.budget?.remainingMs))continue
        return
      }
      if(reply.choice==='wait')continue
      current.terminal=true
      if(!['once','deny'].includes(reply.choice)||turnState.active!==t||reviewState.review!==current||current.invalid||next.signal?.aborted)return
      const fresh=await permissionMode($)
      if(fresh?.version!==current.version||fresh?.value!==current.mode)return
      if(ask.edit&&(!localEdit(e.input)||e.input.file_path!==ask.path||e.input.old_string!==ask.old||
         e.input.new_string!==ask.content))return
      if(!ask.edit&&(e.input.file_path!==ask.path||e.input.content!==ask.content))return
      if(!await bound($)||next.signal?.aborted||current.invalid||turnState.active!==t||reviewState.review!==current||
         !matches(e.tool,input,e.input))return
      // Never retry a terminal decision. The bridge has already consumed
      // its pending marker, even if this receipt is lost in transport.
      const received=await emit($,'ask',{...ask,review:{token:ask.review.token,received:reply.choice}})
      if(received.choice!=='received'||received.token!==ask.review.token||received.call!==call||
         received.sid!==sessionState.sid||received.tid!==t.tid)return
      if(!matches(e.tool,input,e.input))return
      if(!promptSlot.screen||promptSlot.finished||current.invalid||next.signal?.aborted||
         reviewState.review!==current||promptSlot!==reviewState.toolTrace?.last||turnState.active!==t)return
      promptSlot.answered=reply.choice
      return reply.choice
    }
  }finally{if(reviewState.review===current)reviewState.review=null}
}
async function resumeReview($,current,remaining) {
  const pulse=current.pulses
  // This grace is only for a broken local socket. A disconnected phone
  // costs no retries and a healthy long poll has no Tapit duration limit.
  // clock.sleep counts against the host's own 10 s or 40 s hook budget.
  // Reserve time for a receipt and fail closed on hosts with less time left.
  const grace=Number.isFinite(remaining)?Math.min(60000,remaining-500):60000
  for(let waited=0;waited<grace;waited+=200){
    if(reviewState.review!==current||current.invalid||current.signal?.aborted||turnState.active!==current.turn||
       current.sid!==sessionState.sid||current.id!==sessionState.me?.id)return false
    if(current.pulses>pulse&&await bound($))return true
    await $.clock.sleep(200)
  }
  return false
}

// src/native.mjs
const nativeHooks=cfg.userPlugin&&!cfg.launch&&!!(cfg.writeRoot||cfg.editRoot||cfg.commandRoot||
  cfg.dynamicDirectories||cfg.sessionReadRoot||cfg.webFetchApprovals===true)
// Keep explicit project grants distinct from live native file offers.
const scopeProjects=nativeHooks&&Array.isArray(cfg.projects)?
  cfg.projects.filter(p=>p.id!=='@general'&&p.scopeIdentity).map(({id,path})=>({id,path})):[]
const nativeKey={plugin:'tapit-cc',key:'nativeReviewIDs'}
// PermissionRequest has no tool ID. Withhold repeated input on this turn
// even if the first call has finished. Keep bounded, in-memory comparison
// values only. A collision can only leave an extra prompt on the Desktop.
function firstNativeInput(trace,e) {
  if(!trace||!e.input)return false
  const v=e.input
  const data=JSON.stringify([e.tool,typeof v.file_path==='string'?v.file_path.replace(/^\/private\/tmp\//,'/tmp/'):'',
    v.content,v.old_string,v.new_string,v.command,v.dangerouslyDisableSandbox===true,v.url,v.prompt])
  const seen=trace.seen||(trace.seen=new Set())
  if(seen.size>=256)return false
  let index=0
  for(let i=0;i<data.length;i++)index=(Math.imul(index,31)+data.charCodeAt(i))|0
  if(seen.has(index))return false
  seen.add(index)
  return true
}
function sameNative(n) {
  return n===reviewState.nativeReview&&n.sid===sessionState.sid&&n.id===sessionState.me?.id&&n.project===sessionState.workspace?.id
}
async function closeNative($,n) {
  if(!sameNative(n))return
  reviewState.nativeReview=null
  const close=emit($,'native-close',{tid:n.tid,call:n.call})
  try{await $.state.set(nativeKey,null)}catch{}
  await close
}
async function stageNative($,slot,ask,mode) {
  if(reviewState.nativeReview||!slot?.eligible||slot.finished||slot.staged||slot.signal?.aborted||
      slot!==reviewState.toolTrace?.last||slot.call!==ask.call||reviewState.toolTrace.running!==1||turnState.active!==reviewState.toolTrace.turn)return
  const ids={sid:sessionState.sid,id:sessionState.me.id,project:sessionState.workspace.id,tid:ask.tid,call:ask.call,version:mode.version}
  const n=slot.staged=reviewState.nativeReview={...ids,slot}
  // The external native callback owns the wait. Never block tool.check on
  // the user, substitute a decision here, or repeat a lost registration.
  const ok=await emit($,'native-stage',ask)
  if(!sameNative(n))return
  if(ok?.staged!==true||slot.finished||slot.signal?.aborted||slot!==reviewState.toolTrace?.last||
      reviewState.toolTrace.running!==1||turnState.active!==reviewState.toolTrace.turn||!await bound($))return closeNative($,n)
  // No lasts option: only this live engine may observe IDs across a reload.
  if(sameNative(n))try{await $.state.set(nativeKey,ids)}catch{}
}
async function restoreNative($) {
  try{
    const rec=(await $.state.get(nativeKey))?.value
    if(rec?.sid!==sessionState.sid||!localID.test(rec?.id)||rec.project!==sessionState.workspace?.id||
       !Number.isSafeInteger(rec.version)||rec.version<0||
       ![rec.tid,rec.call].every(x=>typeof x==='string'&&x&&x.length<=256))return
    const {id,project,tid,call,version}=rec
    reviewState.restoredTurn=reviewState.nativeReview={sid:sessionState.sid,id,project,tid,call,version,restored:true}
  }catch{}
}
function freshIdle() {
  return !reviewState.nativeIdleSent&&!reviewState.nativeReview&&!reviewState.restoredTurn&&!turnState.active&&!turnState.last&&!turnState.pending&&!reviewState.review&&!planState.modeFlight
}
function canReportDesktopWait(turn) {
  return reviewState.desktopWaitEnabled&&!cfg.launch&&sessionState.identified&&localID.test(sessionState.me?.id)&&
    !!turn?.tid&&turn===turnState.active&&turn.state==='running'&&turn===reviewState.toolTrace?.turn&&
    !questionState.question&&!planState.modeFlight&&!turnState.pending&&!reviewState.review&&!reviewState.restoredTurn&&
    (!reviewState.toolTrace.running||reviewState.toolTrace.running===1&&reviewState.toolTrace.last?.eligible&&!reviewState.toolTrace.last.finished)
}
async function readDesktopWait($,turn) {
  try{
    const state=(await $.session.info()).state
    // A session-level observation has no tool, target or decision reference.
    // Recheck the binding after the read and never reuse an older sample.
    return state?.status==='waiting'&&state.waitingFor==='permission prompt'&&
      canReportDesktopWait(turn)&&await bound($)
  }catch{return false}
}
async function nativeStatus($,mode) {
  const n=reviewState.nativeReview
  if(n){
    if(!sameNative(n))return
    let waiting=mode?.value==='default'&&mode.version===n.version
    if(n.restored){
      // One failed read during reload does not say the host made a
      // decision. Re-read once, without accepting an earlier observation.
      let state
      for(let i=0;i<2&&waiting&&sameNative(n);i++){
        try{state=(await $.session.info()).state;break}catch{}
      }
      waiting=waiting&&!turnState.active&&!turnState.last&&!turnState.pending&&state?.status==='waiting'&&state.waitingFor==='permission prompt'
    }else waiting=waiting&&turnState.active===reviewState.toolTrace?.turn&&turnState.active?.tid===n.tid&&
      n.slot===reviewState.toolTrace?.last&&reviewState.toolTrace.running===1&&!n.slot.finished&&!n.slot.signal?.aborted
    if(!waiting){await closeNative($,n);return}
    if(sameNative(n))return {pendingCall:n.call,nativePending:true,
      turn:n.restored?{tid:n.tid,state:'running'}:turnState.active}
  }else if(freshIdle()){
    try{
      if((await $.session.info()).state?.status==='idle'&&freshIdle())return {nativeIdle:true}
    }catch{}
  }
}
// Track only the last call, never its input. A later or overlapping tool
// may have resolved the task, so the phone must not suggest resuming it.
async function observeCall($,e,next) {
  if(e.tool===deleteTool)return deletionCall($,e,next)
  const trace=reviewState.toolTrace
  if(!trace||trace.turn!==turnState.active)return e.tool==='AskUserQuestion'?askUser($,e,next):next(e)
  const slot={call:e.tool_use_id,tool:e.tool,signal:next.signal,eligible:!e.agentId&&trace.running===0}
  trace.running++
  trace.last=slot
  const probe=beginTool($,trace,e)
  let result
  try{
    if(reviewState.nativeReview)await closeNative($,reviewState.nativeReview)
    result=await (e.tool==='AskUserQuestion'?askUser($,e,next):next(e))
    // A higher-priority native decision could leave the call successful.
    // An error from the actual checked call is required in addition to timeout.
    slot.failed=!!result?.ref&&result.isError===true
    return result
  }finally{
    trace.running--
    slot.finished=true
    if(slot.staged)await closeNative($,slot.staged)
    if(slot.screen&&reviewState.review?.promptSlot===slot){
      reviewState.review.invalid=true
      reviewState.review=null
    }
    const ask=slot.screen?.ask
    slot.screen=undefined
    // The desktop can answer before the next heartbeat, even in a batch.
    // Revoke the exact pending challenge before this tool.call unwinds.
    if(!slot.answered&&ask?.review?.token){
      try{await rpc($,'review-close',ask,550)}catch{}
    }
    if(probe)await finishTool($,trace,probe,result,slot.signal?.aborted)
  }
}
function observeBatch($,e,next) {
  const slot=reviewState.toolTrace?.last
  if(slot?.expired){
    const calls=e.tool_calls
    if(slot.batch||e.agent_id||!Array.isArray(calls)||calls.length!==1||
       calls[0]?.tool_use_id!==slot.call||calls[0]?.tool_name!==slot.tool)slot.expired=false
    else slot.batch=true
  }
  return next(e)
}

// src/tasks.mjs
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

// src/panel.mjs
// Only native relay envelopes have event. Text that happens to look like
// a notification is never proof of an association or a PR's current state.
const githubPR=/^([A-Za-z0-9-]{1,39}\/[A-Za-z0-9_.-]{1,100})#([1-9][0-9]{0,11})$/
function observePanelEvent($,e,next) {
  const event=e.event,owner=sessionState.workspace
  if(!cfg.redact&&!e.agentId&&owner&&sessionState.identified&&sessionState.me&&
     e.origin?.kind==='task-notification'&&event?.source==='github'&&event.from==='system'&&Array.isArray(event.untrustedKeys)&&
     !event.untrustedKeys.includes('pr')&&typeof event.data?.pr==='string'){
    const m=githubPR.exec(event.data.pr)
    if(m){
      const merged=event.kind==='pull_request.closed'&&!event.untrustedKeys.includes('outcome')&&event.data.outcome==='merged'
      const key=sessionState.me.id+'|'+sessionState.sid
      if(sessionState.panelEvents?.key!==key||sessionState.panelEvents.owner!==owner)sessionState.panelEvents={key,owner,links:new Map()}
      const links=sessionState.panelEvents.links
      links.delete(m[0])
      links.set(m[0],{kind:'pr',url:'https://github.com/'+m[1]+'/pull/'+m[2],status:merged?'merged-event':'event'})
      if(links.size>24)links.delete(links.keys().next().value)
    }
  }
  return next(e)
}

function panelLabel(s) {
  if(typeof s!=='string'||s.length>512||/[\x00-\x1f\x7f-\x9f\u2028-\u202e\u2066-\u2069]/.test(s))return
  return s.trim()||undefined
}

async function panelRelations($,self,report) {
  const response=await host($,'list_sessions',{include_archived:false,limit:2000})
  const rows=Array.isArray(response)?response:response?.sessions
  if(!Array.isArray(rows))throw Error('No sidebar')
  if(rows.length>=2000)report.incomplete=true
  const byId=new Map()
  for(const row of rows){
    const id=row?.sessionId
    if(typeof id==='string'&&localID.test(id))byId.set(id,byId.has(id)?null:row)
  }
  const parent=desktopParent(self)
  if(byId.get(self.sessionId)===null)throw Error('Ambiguous owner')
  if(parent&&!byId.get(parent))report.incomplete=true
  for(const [id,row] of byId){
    if(id===self.sessionId||!row)continue
    const child=desktopParent(row)===self.sessionId
    if(child===(id===parent))continue
    if(row.isRemote||row.isArchived||typeof row.cwd!=='string'||!row.cwd.startsWith('/')||
       row.cwd.length>4096||spareRoot(row.cwd)||row.worktreePath&&row.worktreePath!==row.cwd||
       row.originCwd!=null&&(typeof row.originCwd!=='string'||row.originCwd.length>4096)||
       row.cliSessionId!=null&&(typeof row.cliSessionId!=='string'||row.cliSessionId.length>256))continue
    const side=child&&attachedSide(row)
    if(report.relations.length>=128){report.incomplete=true;break}
    report.relations.push({id,cwd:row.cwd,originCwd:row.originCwd,worktreePath:row.worktreePath,
      sid:row.cliSessionId,kind:child?(side?'side':'child'):'parent',
      parent:child?self.sessionId:parent,detached:child?row.detached===true:self.detached===true})
  }
}

async function panelCopies($,root,report) {
  const copy=await $.vcs.detect({path:root})
  if(!copy||copy.vcs!=='git'||typeof copy.root!=='string'||!same(copy.root,root))return
  report.worktrees.push({path:root,branch:panelLabel(copy.branch)})
  const others=await $.vcs.list({path:root})
  if(!Array.isArray(others))return
  for(const row of others){
    if(row?.vcs!=='git'||typeof row.path!=='string'||row.path.length>4096||!row.path.startsWith('/')||same(row.path,root))continue
    if(report.worktrees.length>=64){report.incomplete=true;break}
    report.worktrees.push({path:row.path,branch:panelLabel(row.branch)})
  }
}

async function panelAgents($,root,add,tracked) {
  const rows=await $.agent.list()
  if(!Array.isArray(rows))return
  const all=new Map()
  for(const a of rows){
    const id=a?.id
    if(typeof id==='string'&&/^[A-Za-z0-9_.:-]{1,256}$/.test(id))all.set(id,all.has(id)?null:a)
  }
  for(const [id,a] of all){
    tracked.add(id)
    if(!a)continue
    let cursor=id
    const seen=new Set()
    while(cursor){
      const src=all.get(cursor)
      if(seen.size>=32||seen.has(cursor)||src?.kind!=='local_agent'||src.teammateId||src.spawnedBy||
         typeof src.cwd!=='string'||!same(src.cwd,root))break
      seen.add(cursor)
      cursor=src.parentId
    }
    if(cursor)continue
    const status=['pending','running','waiting','idle','completed','failed','killed','paused'].includes(a.taskStatus)?a.taskStatus:a.status
    add({kind:'agent',key:id,status:panelLabel(status),title:cfg.redact?'Agent':panelLabel(a.name)||panelLabel(a.label)||panelLabel(a.type)||'Agent',
      detail:cfg.redact?undefined:panelLabel(a.description)})
  }
}

function panelLink(text,add) {
  // The linked title and URL are revalidated and canonicalized in Go.
  if(typeof text!=='string')return
  const links=/https:\/\/github\.com\/[A-Za-z0-9-]{1,39}\/[A-Za-z0-9_.-]{1,100}\/(pull|issues)\/[1-9][0-9]{0,11}(?![A-Za-z0-9_])/gi
  for(const m of text.slice(0,12000).matchAll(links))add({kind:m[1].toLowerCase()==='pull'?'pr':'issue',url:m[0],status:'mentioned'})
}

async function panelSources($,add,report,tracked) {
  const rows=await $.session.messages({last:512})
  if(!Array.isArray(rows))throw Error('No messages')
  if(rows.length>=512)report.incomplete=true
  const main=rows.filter(row=>row&&!row.agentId&&!row.agent_id&&!row.isMeta&&!row.isSynthetic&&!row.isSidechain)
  const results=new Map(),calls=new Set(),duplicates=new Set()
  for(const row of main){
    if(row.role==='user'&&Array.isArray(row.toolResults))for(const r of row.toolResults){
      const id=r?.tool_use_id
      if(results.has(id)||!calls.has(id))duplicates.add(id)
      results.set(id,r&&!r.isError&&(r.isError===false||r.result!==undefined||typeof r.text==='string')?r:null)
    }
    if(row.role==='assistant'&&Array.isArray(row.toolUses))for(const call of row.toolUses){
      if(calls.has(call?.tool_use_id))duplicates.add(call?.tool_use_id)
      calls.add(call?.tool_use_id)
    }
  }
  const lastUser=main.findLastIndex(r=>r.role==='user'&&!r.toolResults?.length)
  const cards=turnCards(main.slice(Math.max(0,lastUser)))
  for(const card of cards.values())for(const [i,p] of (card.plan||[]).entries())add({kind:'task',key:'plan-'+i,title:p.text,status:p.state})
  for(let i=main.length-1;i>=0;i--){
    const r=main[i]
    if(r.role!=='assistant')continue
    panelLink(r.text,add)
    if(!Array.isArray(r.toolUses))continue
    for(const use of r.toolUses){
      const id=use?.tool_use_id
      const outcome=results.get(id)
      if(!id||duplicates.has(id)||use.isError||outcome===null||(!outcome&&use.result===undefined))continue
      const result=outcome?.result??use.result
      if(use.tool==='Agent'){
        // Detached jobs may be evicted from agent.list; only the original
        // Agent tool's own result can still identify them. Never open them.
        const agent=use.agentId||result?.agentId
        if(typeof agent==='string'&&!tracked.has(agent)&&/^[A-Za-z0-9_.:-]{1,256}$/.test(agent)&&
           (!result?.agentId||result.agentId===agent)&&!result?.teammateId){
          add({kind:'agent',key:agent,title:panelLabel(use.input?.description)||'Agent',
            status:Number.isSafeInteger(use.durationMs)&&use.durationMs>=0?'completed':undefined})
        }
        continue
      }
      if(use.agentId||use.agent_id)continue
      if(use.tool==='Read'){
        const title=localTarget(result?.file?.filePath??result?.filePath??result?.file_path??use.input?.file_path)
        if(title)add({kind:'file',title})
      }else if(use.tool==='WebFetch'){
        try{
          const url=new URL(use.input?.url)
          if(url.protocol==='https:'&&!url.username&&!url.password&&!url.port){
            add({kind:'web',url:url.origin})
            panelLink(url.href,add)
          }
        }catch{}
      }else if(use.tool==='Skill'){
        const name=use.input?.skill
        if(typeof name==='string'&&/^[A-Za-z0-9_.:-]{1,128}$/.test(name))add({kind:'skill',title:name})
      }else if(typeof use.tool==='string'&&use.tool.startsWith('mcp__')){
        const server=use.tool.split('__')[1]
        if(server&&!server.startsWith('ccd_')&&server!=='visualize'&&/^[A-Za-z0-9_.-]{1,80}$/.test(server))add({kind:'mcp',title:server})
      }
    }
  }
}

// The summary breakdown estimates locally. Never ask for the full
// breakdown, which can submit a token-count request per file and tool.
async function panelMemory($,add) {
  const files=(await $.session.usage({breakdown:'summary'}))?.context?.breakdown?.memoryFiles
  if(!Array.isArray(files))return
  const counts=new Map()
  for(const file of files){
    if(!['User','Local','Project','Managed','AutoMem'].includes(file?.type))continue
    counts.set(file.type,(counts.get(file.type)||0)+1)
  }
  for(const [title,n] of counts)add({kind:'memory',title,key:String(n)})
}

async function readPanel($,self) {
  const owner=sessionState.workspace,id=sessionState.me?.id,sid=sessionState.sid
  if(!owner||!id||self.sessionId!==id||self.cliSessionId&&self.cliSessionId!==sid||!await bound($))throw Error('Unbound panel')
  const report={root:owner.path,relations:[],worktrees:[],items:[]}
  const seen=new Set(),tracked=new Set()
  const add=item=>{
    const key=item.kind+'\0'+(item.kind==='memory'?item.title:item.key||item.url||item.title)
    if(seen.has(key))return
    if(report.items.length>=192){report.incomplete=true;return}
    seen.add(key)
    report.items.push(item)
  }
  if(!cfg.launch)try{await panelRelations($,self,report)}catch{report.incomplete=true}
  try{await panelCopies($,owner.path,report)}catch{report.incomplete=true}
  try{await panelAgents($,owner.path,add,tracked)}catch{report.incomplete=true}
  if(!cfg.redact){
    try{await panelMemory($,add)}catch{} // Optional on older host builds.
    const ev=sessionState.panelEvents
    if(ev?.key===id+'|'+sid&&ev.owner===owner)for(const item of ev.links.values())add(item)
    try{await panelSources($,add,report,tracked)}catch{report.incomplete=true}
  }
  if(owner!==sessionState.workspace||id!==sessionState.me?.id||sid!==sessionState.sid||!await bound($))throw Error('Stale panel')
  // Private Mod replies are capped at 2 MiB. Include escaped fields and
  // account for up to three UTF-8 bytes per UTF-16 code unit.
  for(const [rows,limit] of [[report.relations,192],[report.items,192],[report.worktrees,128]]){
    let remaining=limit*1024
    for(let i=0;i<rows.length;i++){
      remaining-=JSON.stringify(rows[i]).length+1
      if(remaining<0){rows.length=i;report.incomplete=true;break}
    }
  }
  return report
}

// src/composer.mjs
// The registration token never goes to the phone. A reloaded Mod cannot
// execute an old menu entry just because its command name still exists.
const slashWord=/^[A-Za-z0-9_][A-Za-z0-9_.-]*(:[A-Za-z0-9_][A-Za-z0-9_.-]*)*$/
const unsafeLabel=/[\x00-\x1f\x7f-\x9f\u2028\u2029\u202a-\u202e\u2066-\u2069]/u
function commandChoice(row) {
  const name=row?.name,source=row?.source,plugin=row?.plugin
  if(typeof name!=='string'||name.length>128||!slashWord.test(name)||/^tapit-cc:/i.test(name))return
  if(source==='builtin'){
    if(plugin||!['compact','context','btw'].includes(name))return
  }else if(source==='plugin'){
    if(typeof plugin!=='string'||!plugin||plugin.includes(':')||!name.startsWith(plugin+':'))return
  }else if(source!=='user'||plugin||/^(?:compact|context|btw)$/i.test(name))return
  const description=typeof row.description==='string'?row.description.trim().replace(/\s+/gu,' '):''
  if(unsafeLabel.test(description)||description.length>512||new TextEncoder().encode(description).length>512)return
  return {name,source,description,...(plugin?{plugin}:{})}
}
async function readCommands($,cmd) {
  if(cfg.launch)throw Error('No CLI commands')
  const rows=await $.command.list()
  if(!Array.isArray(rows))throw Error('No command list')
  const seen=new Set(),duplicate=new Set(),items=[]
  for(const r of rows){
    if(typeof r?.name!=='string')continue
    const key=r.name.toLowerCase()
    if(seen.has(key))duplicate.add(key)
    seen.add(key)
  }
  let incomplete=false
  for(const r of rows){
    const item=commandChoice(r)
    if(!item||duplicate.has(item.name.toLowerCase()))continue
    if(items.length===192){incomplete=true;break}
    items.push(item)
  }
  if(cmd.op==='commands')sessionState.commandRegistration??=cmd.key
  if(!sessionState.commandRegistration)throw Error('Refresh commands')
  return {registration:sessionState.commandRegistration,tid:cmd.tid||'',items,incomplete}
}
function sameComposer(cmd) {
  return !!cmd.id&&cmd.id===sessionState.me?.id&&cmd.sid===sessionState.sid&&
    cmd.project===sessionState.workspace?.id&&sessionState.identified
}
function composerIdle(cmd,last) {
  return sameComposer(cmd)&&turnState.last===last&&(last?.tid||'')===(cmd.tid||'')&&
    !turnState.active&&!turnState.pending&&!turnState.steering&&!planState.modeFlight&&
    !creationState.child&&!creationState.preparing&&!reviewState.review&&!reviewState.nativeReview&&!questionState.question
}
// Only observe what the host has already shown. A suggestion carries no
// turn ID of its own. Pin the exact completed main turn across next(e)
// and the next verified heartbeat. Never look at the prompt box or history.
function nativeHintCurrent(hint) {
  return !cfg.launch&&!!hint.epoch&&hint.epoch===bridgeState.promptEpoch&&hint.owner===sessionState.workspace&&
    hint.last?.state==='completed'&&!hint.last.approvalExpired&&!!hint.tid&&hint.tid!=='idle'&&
    composerIdle(hint,hint.last)&&!turnState.hostCommand
}
async function observePromptSuggestion($,e,next) {
  turnState.promptHint=undefined
  if(e.origin?.kind!=='suggestion'||e.agentId)return next(e)
  // Keep only two facts for this binding. A callback can precede a
  // completed turn or be refused by the host. Neither authorizes a relay.
  const signals=sessionState.identified&&bridgeState.promptSignals
  if(signals)signals.received=true
  const last=turnState.last,owner=sessionState.workspace
  const hint={id:sessionState.me?.id,sid:sessionState.sid,project:owner?.id,owner,last,tid:last?.tid,epoch:bridgeState.promptEpoch}
  if(typeof e.text==='string'&&e.text&&e.text===e.text.trim()&&e.text.length<=512&&
     !unsafeLabel.test(e.text)&&!/^[!／/]/u.test(e.text)&&nativeHintCurrent(hint)&&
     (e.turnId===undefined||e.turnId===hint.tid))turnState.promptHint=hint
  const result=await next(e)
  if(signals&&result?.isShown===true)signals.shown=true
  if(turnState.promptHint===hint){
    if(result?.isShown===true&&nativeHintCurrent(hint)&&new TextEncoder().encode(e.text).length<=512){
      hint.text=e.text
      hint.until=performance.now()+30000
    }else turnState.promptHint=undefined
  }
  return result
}
function clearPromptSuggestion($,e,next) {
  turnState.promptHint=undefined
  return next(e)
}
function promptSuggestionReport(verified) {
  const hint=turnState.promptHint
  if(!hint?.text)return
  if(!verified||!nativeHintCurrent(hint)||performance.now()>=hint.until){
    turnState.promptHint=undefined
    return
  }
  return {tid:hint.tid,epoch:hint.epoch,text:hint.text}
}
async function composerReady($,cmd,last,row) {
  if(!composerIdle(cmd,last)||row.sessionId!==cmd.id||row.isRunning||row.cliSessionId&&row.cliSessionId!==cmd.sid)return false
  const status=(await $.session.info()).state?.status
  return (!status||status==='idle')&&await bound($)&&composerIdle(cmd,last)
}
function commandText(text) {
  if(typeof text!=='string')return ''
  // A terminal host may style even /context. Keep plain, visible output
  // only. Neither hidden model context nor arbitrary error objects belong
  // in the reply to a paired device.
  const clean=text.replace(/\x1b\[[0-9;]*m/g,'').trim()
  if(/[\x00-\x08\x0b\x0c\x0e-\x1f\x7f-\x9f\u202a-\u202e\u2066-\u2069]/u.test(clean))return ''
  const bytes=new TextEncoder().encode(clean)
  if(bytes.length<=4096)return clean
  let end=4093
  while((bytes[end]&192)===128)end--
  return new TextDecoder().decode(bytes.slice(0,end)).trimEnd()+'…'
}
// A prompt-based skill can start a turn without returning any command
// text. Require the plugin's exact command and the observed main turn.
function commandPrompt(e) {
  const run=turnState.hostCommand
  if(!run)return true
  if(e.command.name!==run.name||e.command.args.trim()!==run.args.trim()||e.turnId||run.prompt||!composerIdle(run.cmd,run.last))return false
  run.prompt=e.text
  return true
}
function commandTurn(e) {
  const run=turnState.hostCommand
  if(!run?.prompt||run.tid||!sameComposer(run.cmd))return
  // Claude's skill expansion reaches turn.start as a command envelope.
  const header='<command-message>'+run.name+'</command-message>\n<command-name>/'+run.name+'</command-name>'
  const args=run.args.trim()
  if(e.text===run.prompt||e.text===header+'\n<command-args>'+args+'</command-args>'||!args&&e.text===header)run.tid=e.turnId
}
// In SDK hosts /compact has no command output, and session.compact() as
// a direct plugin call is unavailable. Observe only the token counts of
// this exact manual operation. Never inspect either set of messages.
async function observeCompact($,e,next) {
  const run=turnState.hostCommand
  if(e.agentId||e.trigger!=='manual'||run?.name!=='compact'||run.compacting||
     (e.instructions||'').trim()!==run.args.trim()||!composerIdle(run.cmd,run.last))return next(e)
  run.compacting=true
  const result=await next(e)
  if(turnState.hostCommand===run&&result?.skip===undefined&&Number.isSafeInteger(result?.tokensBefore)&&
     Number.isSafeInteger(result.tokensAfter)&&result.tokensBefore>=0&&result.tokensAfter>=0)
    run.compacted='/compact · '+result.tokensBefore+' → '+result.tokensAfter+' tokens'
  return result
}
async function runHostCommand($,cmd,last) {
  const commandList=await readCommands($,cmd)
  if(!await composerReady($,cmd,last,await identify($)))throw Error('Command unavailable')
  const grant=await rpc($,'composer/arm',{key:cmd.key,commandList})
  const item=commandList.items.find(c=>c.name===grant?.name)
  if(grant?.armed!==true||!item||!composerIdle(cmd,last)||item.name==='context'&&cmd.text||
     item.name==='btw'&&!cmd.text?.trim())throw Error('Command refused')
  // Never fall back to prompt.submit or to a command of a different origin.
  const fresh=(await readCommands($,cmd)).items.find(c=>c.name===item.name)
  if(!fresh||fresh.source!==item.source||fresh.plugin!==item.plugin||fresh.description!==item.description||
     sessionState.commandRegistration!==commandList.registration||!composerIdle(cmd,last))throw Error('Menu changed')
  turnState.promptHint=undefined
  const run=turnState.hostCommand={cmd,last,name:item.name,args:cmd.text||''}
  try{
    const answer=await $.command.run({command:run.name,args:run.args})
    const text=run.compacted||commandText(answer?.text)
    // A host can resolve command.run before it delivers prompt.submit.
    // Wait for turn.start to publish its ID to Go before acknowledging it.
    if(!text&&item.source!=='builtin')
      for(let i=0;i<45&&!run.tid&&turnState.hostCommand===run;i++)await $.clock.sleep(50)
    if(turnState.hostCommand!==run||!await bound($)||!sameComposer(cmd))throw Error('Engine changed')
    if(run.tid)return {commandResult:{name:run.name,tid:run.tid}}
    if(!text||!composerIdle(cmd,last))throw Error('Unconfirmed command')
    return {commandResult:{name:run.name,text}}
  }finally{
    if(turnState.hostCommand===run)turnState.hostCommand=null
  }
}
async function composerCommand($,cmd,row) {
  const last=turnState.last
  if(turnState.hostCommand||!await composerReady($,cmd,last,row))throw Error('Busy')
  if(cmd.op==='commands'){
    const commandList=await readCommands($,cmd)
    if(!composerIdle(cmd,last))throw Error('Session changed')
    return {commandList}
  }
  if(cmd.op!=='runCommand'||cfg.launch)throw Error('Command unavailable')
  // Keep heartbeats, approval delivery and stop available while the host
  // resolves the action. Each operation receives one keyed acknowledgement.
  $.clock.after(1,async()=>{
    let result={ok:false}
    try{
      if(!await composerReady($,cmd,last,await identify($)))throw Error('Session changed')
      const response=await runHostCommand($,cmd,last)
      result={ok:true,...response}
    }catch{}
    if(sameComposer(cmd))await emit($,'ack',{key:cmd.key,...result})
  })
  return {deferred:true}
}

// src/commands.mjs
function currentSteer(cmd,t) {
  return !cfg.launch&&!!t&&t===turnState.active&&t.state==='running'&&t.tid===cmd.tid&&
    cmd.id===sessionState.me?.id&&cmd.sid===sessionState.sid&&!turnState.pending&&
    !planState.modeFlight&&!questionState.question&&!reviewState.review&&!reviewState.nativeReview
}
// wait:false can resolve only after a tool finishes. Keep the poll free for
// Stop, native approvals and stream updates. Never resubmit a late message.
function scheduleSteer($,cmd) {
  const t=turnState.active
  if(!reviewState.canGuardSteer||!currentSteer(cmd,t)||turnState.steering||!cmd.text?.trim()||cmd.text.trim().startsWith('/'))return false
  const active={cmd,t}
  turnState.steering=active
  try{
    $.clock.after(1,async()=>{
      let result={ok:false,notSubmitted:true}
      try{
        if(turnState.steering===active&&await bound($)&&currentSteer(cmd,t)){
          result={ok:false}
          const response=await $.prompt.submit({text:cmd.text,asUser:true,wait:false})
          if(typeof response?.drop==='string'&&response.text===undefined)result={ok:false,notSubmitted:true}
          else if(response?.text===cmd.text&&turnState.active===t)result={ok:true}
        }
      }catch{}finally{
        if(turnState.steering===active)turnState.steering=null
        if(cmd.id===sessionState.me?.id&&cmd.sid===sessionState.sid)await emit($,'ack',{key:cmd.key,...result})
      }
    })
    return true
  }catch{turnState.steering=null;return false}
}
function validateSteer(e){
  const active=turnState.steering
  if(!active||e.origin?.kind!=='plugin'||e.origin.name!=='tapit-cc'||e.text!==active.cmd.text)return true
  return currentSteer(active.cmd,active.t)&&!e.command&&(!e.turnId||e.turnId===active.cmd.tid)
}
async function execute($,cmd) {
  if(cmd.id!==sessionState.me.id||cmd.sid!==sessionState.sid)throw Error('Wrong engine')
  if(planState.modeFlight&&!['history','stopAll','stop','answer'].includes(cmd.op))throw Error('Desktop confirmation pending')
  if(cmd.op==='steer')return scheduleSteer($,cmd)?{deferred:true}:{notSubmitted:true}
  if(cmd.op==='stopAll')return stopTree($,cmd)
  if(cmd.op==='enterPlan')return enterPlan($,cmd)
  if(cmd.op==='answer')return answerQuestion($,cmd)
  if(cmd.op==='stop') {
    if(!turnState.active||turnState.active.tid!==cmd.tid)throw Error('Stale turn')
    await $.turn.abort({turnId:cmd.tid})
    return {}
  }
  const row=await identify($)
  if(cmd.op==='panel')return {panel:await readPanel($,row)}
  if(cmd.op==='fileAccess'){
    if(typeof cmd.text!=='string'||!cmd.text)throw Error('Missing file')
    const check=await $.tool.check({tool:'Read',input:{file_path:cmd.text}})
    if(!desktopAllowed(check)||check.hook||check.plugin||!await bound($))throw Error('Desktop must review')
    return {path:cmd.text}
  }
  if(cmd.op==='history'){
    const taskReports=[],delivered={},widgets={}
    const page=await history($,cmd.before,cmd.limit,cmd.inputImages?cmd.key:undefined,taskReports,row,delivered,widgets,cmd.process,cmd.steerPosition)
    return {page,...(taskReports.length?{taskReports}:{}),...(Object.keys(delivered).length?{delivered}:{}),
      ...(Object.keys(widgets).length?{widgets}:{})}
  }
  if(turnState.active||turnState.pending||row.isRunning)throw Error('Busy')
  if(cmd.op==='commands'||cmd.op==='runCommand')return composerCommand($,cmd,row)
  if(cmd.op==='task'&&!cfg.launch)return dispatchProposal($,cmd,row,await transcript($))
  if(cmd.op==='manage'&&!cfg.launch)return manageDesktop($,cmd)
  if(cmd.op==='create'&&!cfg.launch)return spawn($,cmd)
  if(cmd.op==='continue'){
    if(!turnState.last||turnState.last.tid!==cmd.tid)throw Error('Stale turn')
    if(turnState.last.state==='completed'&&turnState.last.approvalExpired&&turnState.last.expiredCall){
      // A fresh user prompt, not a replay of the tool input or its decision.
      delete turnState.last.approvalExpired
      delete turnState.last.expiredCall
      cmd={...cmd,text:'Please continue the task whose approval expired. Check the current state first and do not repeat completed work. If the operation is still necessary, request fresh approval and wait for the user. No approval has been granted.'}
    }else if(turnState.last.state!=='cancelled')throw Error('Stale turn')
  }
  if(!['send','continue'].includes(cmd.op)||!cmd.text?.trim())throw Error('No message')
  const probe={rows:[],model:cmd.model,effort:cmd.effort}
  if(!await canSelect($,cmd,probe)||turnState.active||turnState.pending||cmd.model&&!await bound($))throw Error('Unavailable selection')
  if(cmd.suggestion){
    if(cmd.op!=='send'||!currentSuggestion(await transcript($),cmd)||turnState.active||turnState.pending)
      return {notSubmitted:true}
  }
  if(probe.command)return sendEffort($,cmd,probe.command)
  turnState.pending=cmd
  try {
    // A resolved promise can still be an explicit refusal (e.g. Desktop
    // Stop is in effect). Do not relay the host's arbitrary reason text.
    const reply=await $.prompt.submit({text:cmd.text,asUser:true})
    if(typeof reply?.drop==='string'&&reply.text===undefined&&turnState.pending===cmd){
      turnState.pending=null
      return {notSubmitted:true}
    }
    if(reply?.drop!==undefined||reply?.text!==cmd.text)throw Error('Unconfirmed prompt')
  }catch(err){
    if(turnState.pending===cmd)turnState.pending=null
    throw err
  }
  return {}
}

// src/heartbeat.mjs
async function poll($,initialTurn=false) {
  if(bridgeState.busy||creationState.preparing)return
  bridgeState.busy=true
  // Invalidate the previous step's CLI check even if this poll fails.
  if(cfg.launch)bridgeState.deltaPulse={}
  try {
    if(sessionState.discovery&&(!sessionState.workspace||bridgeState.ticks%16===0)){
      const d=sessionState.discovery
      if(d.retired){stopHeartbeat();sessionState.workspace=null;return}
      if(!sessionState.workspace&&d.attempts++%4!==0)return
      const synced=await syncProjects($,d)
      if(d!==sessionState.discovery||!sessionState.workspace||creationState.preparing)return
      // A resumed checkout needs fresh proof when its Desktop row differs.
      // Retry discovery before offering another command to this engine.
      if(!synced&&d.binding&&!same(d.binding.listed,sessionState.workspace.path))return
    }
    const self=sessionState.me,engine=sessionState.sid,verified=await bound($)
    if(!verified)planState.exitDisplay=null
    let mode=verified?await permissionMode($):undefined
    if(verified&&reviewState.nativeReview&&!mode)mode=await permissionMode($)
    if(!initialTurn&&verified&&(!modelStore.models||bridgeState.ticks%8===0)){
      const full={rows:[]}
      const choices=await modelChoices($,false,full)
      let selected,first=[],targets=[]
      try{
        if(cfg.launch){
          const model=await $.session.model()
          if(safeModel(model))selected={model}
        }else{
          const row=await get($,'self')
          selected=await readModel($,row,choices)
          if(cfg.create&&!row.isRunning&&row.sessionId===self.id&&descriptor(row)?.project===self.project&&
             (!row.cliSessionId||row.cliSessionId===engine)){
            targets=await allowedTargets($,mode)
            if(targets.length)first=await firstChoices($,row,choices,full)
            // Scoped to the authorized Desktop registration. The bridge
            // intersects these opaque IDs with its own current project set.
            if(selected&&first.length&&cfg.projects.length>1)selected.startProjects=targets
            if(selected&&full.gated&&first.length){
              selected.firstGate=true
              if(cfg.discoverProjects)selected.worktree=true
              const modes=await firstModes($,mode)
              if(modes.length)selected.startPermissions=modes
              if(full.omitted&&!selected.effort){
                selected.startExtra=full.omitted
                const offered=new Set(first.map(m=>m.id))
                first=full.rows.filter(m=>offered.has(m.id))
              }
            }
          }
        }
      }catch{}
      if(self!==sessionState.me||engine!==sessionState.sid||!await bound($))return
      modelStore.models=choices;modelStore.modelState=selected;modelStore.startModels=first;creationState.createTargets=targets
      modelStore.usedGateway=full.gateway
    }
    if(!initialTurn&&cfg.stopAll&&verified&&(taskState.taskSupport===undefined||bridgeState.ticks%40===0))taskState.taskSupport=await supportsStop($)
    if(self!==sessionState.me||engine!==sessionState.sid)return
    const management=verified&&!initialTurn?await managementPoll($):undefined
    if(self!==sessionState.me||engine!==sessionState.sid)return
    // nativePending may outlive an answered dialog while its command is
    // running. The bridge gives a live actionable card precedence.
    const observed=turnState.active
    const waiting=verified&&!initialTurn&&canReportDesktopWait(observed)&&await readDesktopWait($,observed)
    if(self!==sessionState.me||engine!==sessionState.sid)return
    const report=verified&&questionState.question?.turn===turnState.active&&!questionState.question?.signal?.aborted&&!questionState.question?.confirm?questionState.question?.report:undefined
    const checked=reviewState.review
    const pendingCall=verified&&reviewState.review&&reviewState.review.turn===turnState.active&&!reviewState.review.signal?.aborted&&
      mode?.version===reviewState.review.version&&mode?.value===reviewState.review.mode?reviewState.review.call:undefined
    // The first unbound poll returns no capabilities. During a reload the
    // first *bound* heartbeat must already report a verified, surviving wait.
    const witness=reviewState.nativeReview
    const pulse=(reviewState.nativeReviews||witness?.restored)&&verified?await nativeStatus($,mode):undefined
    const telemetry=verified&&observed===turnState.active?await sampleTelemetry($,observed):undefined
    if(self!==sessionState.me||engine!==sessionState.sid||pulse?.nativeIdle&&!freshIdle()||
       pulse?.nativePending&&(witness!==reviewState.nativeReview||witness.restored&&turnState.active))return
    const heartbeat=await rpc($,'poll',{self,management,path:sessionState.discovery&&self?sessionState.workspace?.path:undefined,canSteer:!!(verified&&!cfg.launch&&reviewState.canGuardSteer),turn:turnState.active||turnState.last,mode,models:verified?modelStore.models:[],
      canPanel:verified,sideCatalog:verified&&!cfg.launch,childCatalog:verified&&!cfg.launch,canCommands:verified&&!cfg.launch,
      canPromptSuggestion:verified&&bridgeState.canPromptSuggestion,promptSuggestion:promptSuggestionReport(verified),
      promptSignals:verified?bridgeState.promptSignals:undefined,
      modelState:verified&&modelStore.modelState?{...modelStore.modelState,writable:!!modelStore.modelState.writable&&!planState.modeFlight&&!turnState.pending&&!turnState.active}:undefined,
      gatewayLevels:verified?modelStore.usedGateway:undefined,
      creationNotes:cfg.create&&!cfg.launch&&verified&&mode&&creationState.creation?.version===mode.version&&!planState.modeFlight&&!turnState.pending&&!turnState.active&&!creationState.child&&!questionState.question?creationState.creation.notes:undefined,
      createTargets:cfg.create&&!cfg.launch?(verified&&mode&&creationState.creation?.version===mode.version&&!planState.modeFlight&&!turnState.pending&&!turnState.active&&!creationState.child&&!questionState.question?creationState.createTargets||[]:[]):undefined,
      startModels:verified&&!planState.modeFlight&&!turnState.active&&!turnState.pending&&!creationState.child?modelStore.startModels:[],question:report,pendingCall,stopAll:verified&&taskState.taskSupport||undefined,
      desktopWait:waiting&&canReportDesktopWait(observed)||undefined,...pulse,...(observed===turnState.active?telemetry:undefined)})
    if(report&&report===questionState.question?.report&&!report.draftID&&questionState.question.turn===turnState.active&&!questionState.question.signal?.aborted&&
       !questionState.question.confirm&&self===sessionState.me&&engine===sessionState.sid&&typeof heartbeat.questionDraft==='string'&&
       /^[a-f0-9]{8}-[a-f0-9]{4}-4[a-f0-9]{3}-[89ab][a-f0-9]{3}-[a-f0-9]{12}$/.test(heartbeat.questionDraft)){
      report.draftID=heartbeat.questionDraft
    }
    if(!heartbeat.op){
      const epoch=verified&&typeof heartbeat.promptEpoch==='string'?heartbeat.promptEpoch:undefined
      if(epoch!==bridgeState.promptEpoch){
        turnState.promptHint=undefined
        bridgeState.promptSignals=epoch&&bridgeState.canPromptSuggestion?{epoch,received:false,shown:false}:undefined
      }
      bridgeState.promptEpoch=epoch
      // This is an intersection with the current engine's own choices.
      // Never use a returned map to add routes to the picker.
      if(!cfg.launch&&cfg.userPlugin&&verified&&self===sessionState.me&&engine===sessionState.sid){
        const levels=heartbeat.gatewayLevels
        const next=levels&&typeof levels==='object'&&!Array.isArray(levels)
          ? {sid:engine,active:modelStore.modelState?.model,levels}:undefined
        if(JSON.stringify(next)!==JSON.stringify(modelStore.gatewayLevels)){
          modelStore.gatewayLevels=next
          modelStore.models=null
        }
      }
      reviewState.desktopWaitEnabled=!cfg.launch&&verified&&self===sessionState.me&&engine===sessionState.sid&&heartbeat.desktopWait===true
      reviewState.reviewPrompts=heartbeat.reviewPrompts===true
      reviewState.nativeReviews=nativeHooks&&heartbeat.nativeReviews===true
      reviewState.nativeScopes=reviewState.nativeReviews&&heartbeat.nativeScopes===true
      if(pulse?.nativeIdle&&reviewState.nativeReviews)reviewState.nativeIdleSent=true
    }
    if(heartbeat.retire){stopHeartbeat();sessionState.workspace=null;sessionState.me=null;turnState.pending=null;turnState.active=null;turnState.lastAnswer=null;turnState.observation=null;turnState.metadata.clear();return}
    bridgeState.ticks++
    if(creationState.preparing)return
    if(!cfg.launch&&(!sessionState.me||heartbeat.refresh||bridgeState.ticks%40===0)){
      try{await rpc($,'index',await catalog($))}catch{}
    }
    if(!sessionState.me)return
    // Do not wake a reconnect during identify(): that lookup deliberately
    // drops the old binding while it verifies the Desktop session again.
    if(checked&&checked===reviewState.review){
      if(pendingCall!==checked.call||checked.sid!==sessionState.sid||checked.id!==sessionState.me.id)checked.invalid=true
      else if(sessionState.identified)checked.pulses++
    }
    if(verified&&turnState.lastAnswer&&heartbeat.replay===turnState.last?.tid)await emit($,'end',{turn:turnState.last,...turnState.lastAnswer})
    if(heartbeat.op){
      if(heartbeat.op==='exitPlan'){
        if(!schedulePlanExit($,heartbeat))await emit($,'plan/done',{key:heartbeat.key,ok:false})
        return
      }
      if(['desktopMode','desktopModel'].includes(heartbeat.op)&&scheduleSetting($,heartbeat))return
      let result
      try {
        const outcome=await execute($,heartbeat)
        result={...outcome,ok:outcome?.notSubmitted!==true}
      }
      catch { result={ok:false} }
      if(result.deferred)return
      await emit($,'ack',{key:heartbeat.key,...result})
      // A nested result can wake the parent. Don't wait for the first
      // reply, and don't delay acknowledgment on the optional detach.
      if(heartbeat.op==='create'&&result.ok&&creationState.child)await detach($)
    }else if(creationState.child&&bridgeState.ticks%4===0)await detach($)
  }catch{
    turnState.promptHint=bridgeState.promptEpoch=bridgeState.promptSignals=undefined
    planState.exitDisplay=null;reviewState.desktopWaitEnabled=false
  }finally{bridgeState.busy=false}
}

// Current engines return a cancellation handle. Older engines return
// the disposer itself. Neither should keep polling a retired binding.
function stopHeartbeat() {
  turnState.promptHint=bridgeState.promptEpoch=bridgeState.promptSignals=undefined
  const timer=bridgeState.timer
  bridgeState.timer=null
  if(typeof timer==='function')timer()
  else timer?.cancel()
}

function startHeartbeat($) {
  if(!bridgeState.timer)bridgeState.timer=$.clock.every(250,()=>poll($))
}

// src/inputs.mjs
// Input objects have already been parsed by the host. Project only
// fields whose meaning is understood by both ends of the private IPC.
// Case variants of known fields are ambiguous. Never forward extensions.
const fields=new Map([
  ['Write',['file_path','content','append']],
  ['Edit',['file_path','old_string','new_string','replace_all']],
  ['Read',['file_path','offset','limit','pages']],
  ['Bash',['command','description','timeout','run_in_background','dangerouslyDisableSandbox','extraPermission']],
  ['WebFetch',['url','prompt']],
])
function project(tool,input) {
  const keys=fields.get(tool)
  if(!keys||!input||typeof input!=='object'||Array.isArray(input))return
  const result={}
  for(const name of Object.keys(input)){
    if(keys.includes(name))result[name]=input[name]
    else if(keys.some(key=>key.toLowerCase()===name.toLowerCase()))return
  }
  if(tool==='Read'&&['offset','limit','pages'].some(key=>key in result))return
  const flag=tool==='Write'?'append':tool==='Edit'?'replace_all':tool==='Bash'?'extraPermission':null
  if(flag&&flag in result){
    if(result[flag]!==false&&result[flag]!==undefined)return
    delete result[flag]
  }
  return result
}
function matches(tool,snapshot,current) {
  const value=project(tool,current)
  return !!snapshot&&!!value&&fields.get(tool).every(k=>snapshot[k]===value[k])
}
function eligible(path,content,root=cfg.writeRoot) {
  if(typeof path!=='string')return false
  const i=path.lastIndexOf('/')
  return root&&same(path.slice(0,i),root)&&/^[A-Za-z0-9][A-Za-z0-9_-]{0,63}\.(txt|md)$/.test(path.slice(i+1))&&
    typeof content==='string'&&content.length<=4096&&!/[\u0000-\u0008\u000b\u000c\u000e-\u001f\u202a-\u202e\u2066-\u2069]/.test(content)
}
function simpleCommand(input) {
  return reviewCommand(input)&&/^[A-Za-z0-9_./+-]+( +[A-Za-z0-9_./:+@%,=-]+)*$/.test(input.command)
}
function reviewCommand(input,outside=false) {
  return !!project('Bash',input)&&(input.description===undefined||typeof input.description==='string')&&
    (input.run_in_background===undefined||input.run_in_background===false)&&
    (outside?input.dangerouslyDisableSandbox===true:
      input.dangerouslyDisableSandbox===undefined||input.dangerouslyDisableSandbox===false)&&
    (input.timeout===undefined||Number.isSafeInteger(input.timeout)&&input.timeout>0)&&
    typeof input.command==='string'&&input.command.length<=5000&&!!input.command.trim()&&
    !/[\p{Cc}\p{Cf}\p{Cs}\p{Zl}\p{Zp}\ufffd]/u.test(input.command)
}
const sourceFile=/^[a-zA-Z0-9][a-zA-Z0-9_-]{0,63}\.(c|cc|cpp|h|hpp|go|rs|py|rb|java|kt|kts|swift|m|mm|js|jsx|mjs|cjs|ts|tsx|vue|svelte|dart|scala|cs|php|lua|html|css|scss|less|sql|proto|graphql)$/
function localEdit(input,root=cfg.editRoot,textOnly=false) {
  if(!input||typeof input.file_path!=='string'||typeof input.old_string!=='string'||!input.old_string||
     typeof input.new_string!=='string'||input.old_string===input.new_string||
     input.old_string.length>4096||input.new_string.length>4096||
     !project('Edit',input))return false
  const i=input.file_path.lastIndexOf('/')
  return i>0&&root&&same(input.file_path.slice(0,i),root)&&
    (textOnly?scopeLeaf(input.file_path.slice(i+1)):sourceFile.test(input.file_path.slice(i+1)))
}
function scopeLeaf(name) {
  return /^[A-Za-z0-9][A-Za-z0-9_-]{0,63}\.(txt|md)$/.test(name)&&
    !/(?:private[-_ ]?key|api[-_ ]?key|secret|password|passwd|token|credentials?|access[-_ ]?key|id_rsa|id_ed25519)/i.test(name)&&
    !/(^|[-_])(auth|config|settings|env|key|keys|wallet|private|identity|cert|ssh|session)([-_.]|$)/i.test(name)
}
function liveDirectory(input,read=false) {
  if(!nativeHooks||cfg.dynamicDirectories!==true||(read?cfg.sessionReadRoot:cfg.sessionWriteRoot))return
  const file=input?.file_path
  if(typeof file!=='string'||!file.startsWith('/')||file.includes('/../')||file.includes('/./'))return
  const pos=file.lastIndexOf('/')
  if(pos>0&&pos<file.length-1)return file.slice(0,pos)
}
function directRead(input) {
  const path=input?.file_path
  if(typeof path!=='string'||!project('Read',input))return false
  if(liveDirectory(input,true))return true
  if(!cfg.sessionReadRoot)return false
  const i=path.lastIndexOf('/')
  return i>0&&same(path.slice(0,i),cfg.sessionReadRoot)&&scopeLeaf(path.slice(i+1))
}
function scopedFetch(input) {
  if(cfg.webFetchApprovals!==true||typeof input?.url!=='string'||input.url.length>2048||
     typeof input.prompt!=='string'||!input.prompt.trim()||input.prompt.length>4096||
     /[\u0000-\u0008\u000b\u000c\u000e-\u001f\u007f\u202a-\u202e\u2066-\u2069]/.test(input.prompt)||
     !project('WebFetch',input))return false
  const m=/^https?:\/\/([a-z0-9.-]+)(\/[a-zA-Z0-9_./~-]*)?$/.exec(input.url)
  if(!m||m[1].length>253||!/\.[a-z]{2,63}$/.test(m[1]))return false
  return m[1].split('.').every(s=>!s.startsWith('xn--')&&/^[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?$/.test(s))&&
    !(m[2]||'').split('/').some(s=>s==='.'||s==='..')
}
async function commandBound($) {
  try{return await bound($)&&same(await $.session.cwd(),cfg.commandRoot)}
  catch{return false}
}

// src/checks.mjs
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

// src/classic.mjs
async function onSubmit($,e,next){
  const token=turnState.pending,p=token?.skill
  const steer=turnState.steering
  const guiding=!!steer&&!e.agent_id&&e.session_id===steer.cmd.sid&&e.prompt===steer.cmd.text
  const intended=p?.submitted&&!e.agent_id&&e.session_id===sessionState.sid&&e.prompt==='/'+p.name+' '+p.args
  const prior=await next(e)
  // wait:false may otherwise start an unrelated new turn if the original
  // model step finished without a tool. This is the host event that also
  // fires on our own submission. Never change a separate hook's refusal.
  if(guiding&&!prior?.block&&!prior?.preventContinuation&&
     (turnState.steering!==steer||!currentSteer(steer.cmd,steer.t))){
    return {...prior,block:'The original Tapit turn is no longer available.'}
  }
  // Another prompt hook can delay the original command past its
  // delivery deadline. Stop it here, before it creates a history row.
  if(intended&&!prior?.block&&!prior?.preventContinuation&&(turnState.pending!==token||p.expired)){
    reviewState.submittedPrompt=undefined
    return {...prior,block:'This Tapit message expired before delivery.'}
  }
  if(!e.agent_id&&(cfg.writeRoot||cfg.editRoot)){
    // Only the prompt ID goes into the file-approval correlation.
    reviewState.submittedPrompt=sessionState.workspace&&sessionState.sid&&e.session_id===sessionState.sid&&typeof e.prompt_id==='string'&&
      e.prompt_id.length>0&&e.prompt_id.length<=128&&e.cwd&&same(e.cwd,sessionState.workspace.path)&&
      !prior?.block&&!prior?.preventContinuation&&!next.signal?.aborted?e.prompt_id:undefined
  }
  return prior
}
async function onPreTool($,e,next){
  if(e.tool===deleteTool)return deletionPre($,e,next)
  const slot=reviewState.toolTrace?.last
  // 2.1.348 passes a ToolCallEnvelope here. If a newer host also
  // supplies session/prompt identity, both must agree.
  if(slot?.eligible&&!slot.finished&&slot.call===e.tool_use_id&&slot.tool===e.tool&&
     ((!('session_id' in e)&&!('prompt_id' in e))||(e.session_id===sessionState.sid&&e.prompt_id===reviewState.toolTrace.prompt))&&
     !e.agentId&&next.origin?.plugin==='engine')slot.prechecked=true
  return next(e)
}
async function onRequest($,e,next){
  if(e.tool_name===deleteTool)return deletionRequest($,e,next)
  // Capture the slot before yielding. The classic event has no tool_use_id.
  const slot=reviewState.toolTrace?.last,checked=slot?.screen
  const prior=await next(e)
  const live=()=>checked&&slot.screen===checked&&!slot.finished&&!slot.signal?.aborted&&slot===reviewState.toolTrace?.last&&
    reviewState.toolTrace.running===1&&turnState.active===checked.t&&!next.signal?.aborted&&sessionState.sid===checked.sid&&
    sessionState.me?.id===checked.id&&sessionState.workspace===checked.workspace&&
    e.tool_name===slot.tool&&matches(slot.tool,checked.input,checked.e.input)&&
    matches(slot.tool,checked.input,e.tool_input)
  if(!live()||slot.claimed||reviewState.review||prior?.decision||prior?.block||prior?.preventContinuation||
     next.origin?.plugin!=='engine'||e.agent_id||e.session_id!==sessionState.sid||!e.prompt_id||e.prompt_id!==reviewState.toolTrace.prompt||
     e.permission_mode!=='default'||!e.cwd||!same(e.cwd,sessionState.workspace.path))return prior
  slot.claimed=true
  const mode=await permissionMode($)
  if(!live()||reviewState.review||mode?.value!=='default'||mode.version!==checked.policy.version||!await bound($)||!live()||reviewState.review)return prior
  try{await reviewPrompt($,checked.e,next,checked.t,slot.call,checked.ask,checked.policy,slot)}catch{return prior}
  if(!live()||!slot.answered)return prior
  if(slot.answered==='once')return {...prior,decision:{behavior:'allow'}}
  if(slot.answered==='deny')return {...prior,decision:{behavior:'deny',message:'Denied from Tapit.'}}
  return prior
}

// Only an actual unanswered PermissionRequest can time out. Losing a
// check, a session sample or a transport receipt is not an expiry.
function onRequestFailure($,e,next){
  const trace=reviewState.toolTrace,slot=trace?.last,review=slot?.review
  if(next.error?.kind==='timeout'&&trace?.running===1&&review?.negotiated&&
     !review.invalid&&!review.terminal&&review.turn===turnState.active&&review.promptSlot===slot&&
     slot.eligible&&slot.claimed&&!slot.finished&&slot.call===review.call&&slot.tool===e.tool_name&&
     trace.prompt===e.prompt_id&&sessionState.sid===e.session_id&&
     matches(slot.tool,slot.screen?.input,e.tool_input)){
    slot.expired=true
    review.invalid=true
    if(reviewState.review===review)reviewState.review=null
  }
  return next(e)
}

// src/session.mjs
async function onSessionStart($,e,next){
  turnState.hostCommand=sessionState.commandRegistration=undefined
  modelStore.gatewayCache=modelStore.desktopMenu=creationState.preparing=undefined
  modelStore.gatewayLevels=modelStore.usedGateway=modelStore.gatewayRoute=undefined
  taskState.tree=null;taskState.taskSupport=undefined;taskState.stoppedTasks.clear()
  sessionState.noImages=undefined
  sessionState.management=sessionState.nextManagement=undefined
  sessionState.identified=false;sessionState.identityCheck=undefined
  modelStore.models=null;modelStore.baseline=null;modelStore.startModels=null;modelStore.modelState=null;creationState.creation=null;creationState.createTargets=[]
  planState.planCheck=planState.exitDisplay=null
  modelStore.skillGate=null;modelStore.skillRow=null
  planState.planReminder=null
  planState.desktopCheck=null;planState.modeFlight=null
  questionState.question=null
  reviewState.review=null
  reviewState.toolTrace=null
  reviewState.submittedPrompt=undefined
  reviewState.reviewPrompts=false
  reviewState.nativeReviews=reviewState.nativeScopes=reviewState.nativeIdleSent=false
  reviewState.desktopWaitEnabled=false
  reviewState.nativeReview=reviewState.restoredTurn=null
  creationState.child=null
  stopHeartbeat()
  sessionState.workspace=null;sessionState.sid=null;sessionState.discovery=null;sessionState.spare=null;bridgeState.ticks=0
  sessionState.me=null;turnState.last=null;turnState.lastAnswer=null;turnState.active=null;turnState.pending=null;turnState.observation=null;turnState.metadata.clear()
  const p=findProject(e.cwd)
  if(!p&&cfg.userPlugin&&!cfg.launch&&spareRoot(e.cwd)){
    sessionState.spare={}
    return next(e)
  }
  const discover=cfg.userPlugin&&cfg.discoverProjects&&!cfg.launch
  if(!p&&!discover||!cfg.userPlugin&&p.id!==cfg.local)return next(e)
  sessionState.workspace=p
  sessionState.sid=await $.session.id()
  if(discover){
    sessionState.discovery={cwd:e.cwd,sid:sessionState.sid,attempts:0}
    if(!sessionState.workspace)await syncProjects($,sessionState.discovery)
  }
  if(cfg.launch){
    // The launcher supplies the expected engine UUID. CLI sessions never
    // call Desktop tools, submit prompts on their own, or claim local_ IDs.
    if(!cfg.launch.instance||sessionState.sid!==cfg.launch.session||!same(await $.session.root(),p.path)){
      sessionState.workspace=null
      return next(e)
    }
    sessionState.me={id:'cli_'+sessionState.sid,project:p.id}
    if(cfg.launch.interrupted)turnState.last={tid:cfg.launch.interrupted,state:'cancelled',step:-1}
    sessionState.identified=true
    if(cfg.launch.probe){
      await emit($,'catalog',{models:await modelChoices($)})
      sessionState.workspace=null
      return next(e)
    }
  }
  if(sessionState.workspace&&nativeHooks)await restoreNative($)
  startHeartbeat($)
  return next(e)
}
async function onTurnStart($,e,next){
  const warming=sessionState.spare&&!e.agentId
  if(warming&&!await attachSpare($,sessionState.spare))return next(e)
  if(sessionState.workspace&&!e.agentId){
    turnState.promptHint=undefined
    // A delayed idle sample must never retire this or any later turn.
    reviewState.nativeIdleSent=true
    if(reviewState.nativeReview)await closeNative($,reviewState.nativeReview)
    reviewState.restoredTurn=null
    planState.planCheck=planState.exitDisplay=null
    questionState.question=null
    const row=modelStore.skillRow
    modelStore.skillRow=null
    const own=row||(turnState.pending&&!turnState.pending.skill&&e.text===turnState.pending.text?turnState.pending:null)
    const t={tid:e.turnId,state:'running',remote:!!own,model:own?.model||'',effort:own?.effort||''}
    modelStore.skillGate=row?{turn:t,key:row.key,answered:row.skill.expired===true,
      valid:row===turnState.pending&&!row.skill.expired&&!!row.skill.uuid&&row.skill.rendered===true&&e.text===row.text}:null
    if(own?.firstGate){
      t.firstKey=own.key
      if(own.firstBase)t.firstBase=own.firstBase
      if(own.firstMode)t.firstMode=own.firstMode
    }
    turnState.active=t
    reviewState.toolTrace={turn:t,running:0,prompt:reviewState.submittedPrompt}
    reviewState.submittedPrompt=undefined
    if(cfg.stopAll)taskState.tree={turn:t,jobs:new Map(),running:new Set()}
    if(own===turnState.pending)turnState.pending=null
    turnState.last=null
    turnState.lastAnswer=null
    turnState.sequence=0
    turnState.observation=null
    const start=await beginObservation($,e.text)
    if(turnState.active!==t)return next(e)
    turnState.observation=start
    if(warming){
      // Negotiate native review before the first tool call. Leave model
      // discovery to the regular timer, off the user's first request.
      startHeartbeat($)
      await poll($,true)
    }else if(sessionState.me){
      await emit($,'turn',{turn:t})
      commandTurn(e)
      // A marked first prompt may have attached a spare before turn.start.
      if(t.firstKey)await poll($,true)
    }
  }
  return next(e)
}

// src/deltas.mjs

// Each step has at most one in-flight request and one bounded prefix.
// A slow bridge must not stall the host between visible tokens.
function open($,turn) {
  const {sid,workspace}=sessionState,trace=reviewState.toolTrace
  const id=sessionState.me?.id
  const current=()=>turnState.active===turn&&sid===sessionState.sid&&id&&
    id===sessionState.me?.id&&workspace?.id===sessionState.workspace?.id&&
    workspace?.path===sessionState.workspace?.path
  const send=deltaSender($,current)
  let pending='',worker,closing=false,clipped=false
  const maxUnits=2*limit+1

  async function drain(){
    while(pending&&current()){
      let take=pending.length
      const last=pending.charCodeAt(take-1)
      if(!closing&&take<maxUnits&&last>=0xd800&&last<=0xdbff)take--
      if(!take)return
      const batch=boundedAnswer(pending.slice(0,take))
      pending=pending.slice(take)
      if(batch.truncated){
        pending=''
        clipped=true
      }
      // No blocking retry. A lost packet or receipt can be reconciled
      // with the next batch, including across steps of the same turn.
      const frame={seq:++turnState.sequence,...batch}
      const repair=trace?.turn===turn?trace.repair:undefined
      const result=await send({tid:turn.tid,...frame,repair})
      if(result==='stop'||!current()){
        pending='';clipped=true
        return
      }
      if(trace?.turn===turn){
        const lost=result==='lost'?[...(repair||[]),frame]:[]
        // Leave ample room for the largest new (escaped) batch in the
        // 2 MiB bridge envelope. Larger holes fall back to turn.complete.
        trace.repair=lost.length&&lost.length<=8&&lost.reduce((n,x)=>n+x.text.length,0)<=32768?lost:undefined
      }
    }
  }
  function pump(){
    if(!worker)worker=drain().finally(()=>{
      worker=undefined
      // A token may arrive between drain resolving and this callback.
      // Let a lone high surrogate wait for its matching low surrogate.
      if(!closing&&pending&&current()&&!/^[\ud800-\udbff]$/.test(pending))pump()
    })
  }
  function push(text){
    if(clipped||closing||!current()||typeof text!=='string'||!text)return
    pending+=text.slice(0,maxUnits-pending.length)
    pump()
  }
  async function finish(){
    closing=true
    if(worker)await worker
    if(pending&&current())await drain()
    pending=''
  }
  return {push,finish}
}

// src/telemetry.mjs
// Keep call ids local, solely to match host results. Never parse streamed
// arguments or sample thinking. Only visible command lines and host result
// text can be projected into the optional tool details.
const maxToolSteps=96
const maxCommandBytes=1024,maxOutputBytes=4096,maxDetailBytes=24576
function toolKind(name) {
  switch(name){
    case 'Read':return 'read'
    case 'Write':return 'write'
    case 'Edit':case 'MultiEdit':case 'NotebookEdit':return 'edit'
    case 'Glob':case 'Grep':case 'ToolSearch':return 'search'
    case 'Bash':case 'PowerShell':return 'command'
    case 'WebFetch':case 'WebSearch':return 'web'
    case 'Agent':case 'Task':return 'agent'
    default:return 'other'
  }
}
// Check explicit credential files on each path component before sampling
// a result. All text display policy lives in the local Go adapter.
const privateToolFile=/^(?:auth|env|cookies?|tokens?)\.(?:json|txt|ya?ml|toml|ini|conf)(?:$|\.)|^(?:secrets?|passwords?|passwd|credentials?|keystore|(?:api|access|private|session)[-_ ]?key|id_(?:rsa|ed25519|ecdsa|dsa))(?:$|\.)|\.(?:pem|p12|pfx|key|crt|der|cer|jks|kdbx|sqlite3?|db)(?:$|[.-])/i
function localTarget(path) {
  const root=sessionState.workspace?.path
  if(typeof path!=='string'||typeof root!=='string'||!root.startsWith('/')||path.length>4096)return
  const base=root.replace(/^\/private\/tmp\//,'/tmp/')+'/'
  path=path.replace(/^\/private\/tmp\//,'/tmp/')
  if(!path.startsWith(base))return
  const rel=path.slice(base.length)
  if(!rel||rel.length>1024||previewBytes(rel,1024).units!==rel.length||
     /[\\:\x00-\x1f\x7f-\x9f\u200b-\u200f\u2028-\u202e\u2060-\u206f\ud800-\udfff\ufeff\ufffd]/u.test(rel))return
  for(const part of rel.split('/')){
    if(!part||part[0]==='.'||part.trim()!==part||privateToolFile.test(part))return
  }
  return rel
}

function publicExcerpt(s) {
  return typeof s==='string'&&s.length<=262144&&!!s.trim()&&
    !/[\x00-\x08\x0b-\x1f\x7f-\x9f\u200b-\u200f\u2028-\u202e\u2060-\u206f\ud800-\udfff\ufeff\ufffd]/u.test(s)
}
function previewBytes(text,limit) {
  let bytes=0,units=0
  for(const ch of text){
    const n=ch.codePointAt(0),width=n<=127?1:n<=2047?2:n<=65535?3:4
    if(bytes+width>limit)break
    bytes+=width
    units+=ch.length
  }
  return {bytes,units}
}
function publicCommand(line) {
  if(typeof line!=='string'||line.length>maxCommandBytes||!publicExcerpt(line)||/[\n\t]|%[a-z0-9_]+%/i.test(line))return
  if(previewBytes(line,maxCommandBytes).units===line.length)return line
}
function visibleResult(row,result,text) {
  let output,file
  if(row.tool==='command'&&row.command&&!result?.isImage){
    const out=result?.stdout,err=result?.stderr
    if(typeof out==='string'&&out||typeof err==='string'&&err){
      if(out!=null&&typeof out!=='string'||err!=null&&typeof err!=='string')return
      output=(out||'')+(out&&err&&!out.endsWith('\n')?'\n':'')+(err||'')
    }else if(row.status==='completed'&&!result?.noOutputExpected&&!result?.backgroundTaskId){
      output=text
    }
  }else if(row.tool==='read'&&row.status==='completed'&&row.target&&result?.type==='text'){
    file=result.file
    // A hook may redirect a read. Only use the host-returned text for
    // the exact same in-project file, never reopen it or follow a link.
    if(!file||localTarget(file.filePath)!==row.target||/\.(?:png|jpe?g|gif|webp|ico|pdf|zip|gz|bz2|xz|7z|tar|jar|apk|so|dll|exe|o|a|class|pyc|bin|wasm|mp[34]|mov|woff2?|ttf|p8|p7b)$/i.test(row.target))return
    output=file.content
  }
  if(typeof output!=='string')return
  output=output.replace(/\r\n/g,'\n')
  if(!publicExcerpt(output))return
  const {units}=previewBytes(output,maxOutputBytes)
  row.output=output.slice(0,units)
  if(!row.output.trim()){row.output=undefined;return}
  if(units<output.length)row.truncated=true
  if(file&&Number.isSafeInteger(file.startLine)&&file.startLine>0&&file.startLine<4294967296){
    row.startLine=file.startLine
    const lines=row.output.replace(/\n$/,'').split('\n').length
    if(Number.isSafeInteger(file.numLines)&&file.numLines>=lines&&lines>1&&file.startLine+lines<=4294967296)
      row.endLine=file.startLine+lines-1
  }
}

// Keep the newest details within the wire's escaped JSON byte budget.
function includeDetails(steps) {
  let budget=maxDetailBytes
  for(let i=steps.length-1;i>=0;i--){
    const row=steps[i]
    if(!row.command&&!row.output)continue
    const raw=JSON.stringify({command:row.command,output:row.output,truncated:row.truncated}).replace(/[<>&]/g,'xxxxxx')
    const n=previewBytes(raw,raw.length*4).bytes-1
    if(n<=budget){budget-=n;continue}
    delete row.command;delete row.output;delete row.truncated;delete row.startLine;delete row.endLine
  }
}
function toolRecord(trace,id,name,input) {
  if(!trace||trace!==reviewState.toolTrace||trace.turn!==turnState.active||!trace.telemetry||
     typeof id!=='string'||!id||id.length>256||typeof name!=='string'||!name||name.length>256)return
  const data=trace.telemetry,tool=toolKind(name)
  let row=data.calls.get(id)
  if(row&&row.name!==name)return
  if(!row){
    row={seq:++data.count,name,tool,status:'running'}
    data.calls.set(id,row)
    if(data.calls.size>maxToolSteps)data.calls.delete(data.calls.keys().next().value)
    data.dirty=true
  }
  if(name===planTool&&input)row.proposedPlan=planChange(data.plan,input)
  if(tool==='command'&&typeof input?.command==='string'){
    // Some engines leave the streamed tool input empty until tool.call.
    // Two different supplied commands are ambiguous, never merge them.
    if(!row.commandSeen)row.command=publicCommand(input.command)
    else if(row.command!==input.command)row.command=row.output=row.truncated=undefined
    row.commandSeen=true
    data.dirty=true
  }
  if(!row.target&&['read','write','edit'].includes(tool)){
    row.target=localTarget(name==='NotebookEdit'?input?.notebook_path:input?.file_path)
    if(row.target)data.dirty=true
  }
  return row
}
function recordOutcome(data,row,status,result,ms,text) {
  if(!row||!data)return
  if(Number.isSafeInteger(ms)&&ms>0)row.durationMS=ms
  row.status=status
  if(status==='completed'&&row.proposedPlan&&row.seq>(data.planSeq||0)){
    data.plan=row.proposedPlan
    data.planSeq=row.seq
  }
  data.dirty=true
  visibleResult(row,result,text)
  if(status!=='completed'||(row.tool!=='write'&&row.tool!=='edit'))return
  // A downstream hook may have changed the target. Prefer the executed
  // file recorded by the host; never use a path from command text.
  const actual=result?.filePath??result?.file_path??result?.notebook_path
  if(actual!==undefined)row.target=localTarget(actual)
  if(!row.target||!data.files||data.files.has(row.target))return
  data.units+=previewBytes(row.target,1024).bytes
  // Never pretend that an overflowed set is the whole observed set.
  if(data.files.size>=1024||data.units>49152)data.files=null
  else data.files.add(row.target)
}

// Only the already registered, narrow tool.call filters can time the full
// call. The host clock includes any time spent waiting for its permission.
function beginTool($,trace,e) {
  if(e.agentId)return
  const row=toolRecord(trace,e.tool_use_id,e.tool,e.input)
  if(row)return {row,start:observedMS($)}
}
async function finishTool($,trace,probe,result,aborted) {
  if(!probe||trace!==reviewState.toolTrace||trace.turn!==turnState.active)return
  const end=await observedMS($),start=await probe.start
  if(trace!==reviewState.toolTrace||trace.turn!==turnState.active)return
  const status=aborted?'cancelled':result?.isError||typeof result?.deny==='string'?'failed':
    result&&typeof result==='object'&&'result' in result?'completed':undefined
  if(status)recordOutcome(trace.telemetry,probe.row,status,result?.result,end-start,result?.text)
}

// For tools running on native streaming paths, only a matching result
// block proves how they ended. A new model step alone is not such proof.
function reconcileTools(turn,rows) {
  const trace=reviewState.toolTrace
  if(!trace||trace.turn!==turn||turnState.active!==turn||!trace.telemetry||!Array.isArray(rows))return
  const data=trace.telemetry
  for(let i=rows.length-1;i>=0;i--){
    const row=rows[i]
    if(turnState.observation?.tail&&row?.uuid===turnState.observation.tail)break
    if(row?.role==='user'&&row.text&&!row.toolResults?.length)break
    const uses=row?.role==='assistant'?row.toolUses:row?.toolResults
    if(!Array.isArray(uses))continue
    for(const use of uses){
      const call=data.calls.get(use?.tool_use_id)
      if(!call||call.status!=='running'||row.role==='assistant'&&use.tool!==call.name||
         use.isError!==true&&typeof use.text!=='string'&&use.result===undefined)continue
      recordOutcome(data,call,use.isError?'failed':'completed',use.result,use.durationMs,use.text)
    }
  }
}
async function beginToolStep($,turn) {
  const trace=reviewState.toolTrace
  if(!trace||trace.turn!==turn||turnState.active!==turn)return
  const data=trace.telemetry||(trace.telemetry={calls:new Map(),count:0,files:new Set(),units:0})
  let pending=0
  for(const row of data.calls.values())if(row.status==='running')pending++
  if(pending)try{reconcileTools(turn,await $.session.messages({last:pending*2+6}))}catch{}
}
function finishToolStep(turn,step,tools,result) {
  const trace=reviewState.toolTrace
  if(!trace?.telemetry||trace.turn!==turn||turnState.active!==turn||result?.turnId!==turn.tid||result.index!==step.index)return
  // turn.complete.usage sums multiple requests. Only use the input side of
  // one response, including both ways of serving the prompt cache.
  const u=result.usage
  const parts=[u?.input_tokens,u?.cache_creation_input_tokens,u?.cache_read_input_tokens]
  if(parts.every(n=>Number.isSafeInteger(n)&&n>=0)){
    const tokens=parts[0]+parts[1]+parts[2]
    if(Number.isSafeInteger(tokens))trace.telemetry.usage={tokens}
  }
  if(!Array.isArray(result.toolUses))return
  // TurnStepToolUse has no id. Join only matching, ordered tool blocks
  // from this exact step. Input chunks are never assembled or retained.
  const calls=result.toolUses.slice(-maxToolSteps)
  if(calls.length!==tools.length||calls.some((use,i)=>use?.name!==tools[i].name))return
  for(let i=0;i<calls.length;i++)toolRecord(trace,tools[i].id,calls[i].name,calls[i].input)
}

function toolImage(data,terminal) {
  if(!data?.count)return
  const steps=[]
  for(const row of data.calls.values()){
    if(row.name===planTool||row.name===wrapTool)continue
    let {seq,tool,status,target,durationMS,command,output,truncated,startLine,endLine}=row
    if(status==='running'&&terminal){
      if(terminal!=='cancelled')continue
      status='cancelled'
    }
    steps.push({seq,tool,status,target,durationMS,command,output,truncated,startLine,endLine})
  }
  includeDetails(steps)
  data.dirty=false
  return {steps,...(data.plan?{plan:data.plan}:{}),files:data.files?[...data.files]:undefined}
}
function contextReading(c,fallback) {
  if(!c)return fallback
  // A fresh or compacted window has no reading. Missing is not zero.
  if(!Number.isSafeInteger(c.tokens)||c.tokens<0)return {}
  const window=Number.isSafeInteger(c.window)&&c.window>0?c.window:undefined
  return {tokens:c.tokens,window}
}
// The host reports no subscription windows off-plan. Reject a gateway's
// spend_limit, mixed sources and unknown windows without requesting identity.
function subscriptionWindows(rows) {
  if(!Array.isArray(rows)||rows.length>2)return []
  const windows=[]
  for(const row of rows){
    const windowMinutes=row?.kind==='five_hour'?300:row?.kind==='seven_day'?10080:0
    if(!windowMinutes||windows.some(w=>w.windowMinutes===windowMinutes))return []
    const {percentUsed,resetsAt}=row
    if(!Number.isFinite(percentUsed)||percentUsed<0||percentUsed>100||!Number.isInteger(percentUsed*10)||
       typeof resetsAt!=='string'||!/^\d{4}-\d\d-\d\dT\d\d:\d\d:\d\d(?:\.\d{1,9})?(?:Z|[+-]\d\d:\d\d)$/.test(resetsAt))return []
    windows.push({windowMinutes,remaining:100-Math.round(percentUsed),resetsAt})
  }
  return windows
}
async function sampleTelemetry($,turn,terminal) {
  const trace=reviewState.toolTrace
  const data=trace?.turn===turn?trace?.telemetry:undefined
  const last=turnState.last
  const full=!!terminal||bridgeState.ticks%8===0
  const reading=data?.usage
  let context,rateLimits
  if(full||reading!==data?.sampled){
    let usage
    try{usage=await $.session.usage()}catch{}
    context=contextReading(usage?.context,reading)
    // Only verified polls report limits. Never put a snapshot in a replayed /end.
    if(!terminal)rateLimits=subscriptionWindows(usage?.rateLimits)
  }
  if(turnState.active!==turn||last!==turnState.last||trace!==reviewState.toolTrace)return
  if(data)data.sampled=reading
  const timeline=turn?(full||data?.dirty?toolImage(data,terminal):undefined):
    full?turnState.lastAnswer?.timeline:undefined
  return {timeline,context,rateLimits}
}

// src/stream.mjs
async function* onStep($,e,next){
  const t=turnState.active
  if(taskState.tree?.stopping&&taskState.tree.turn===t&&(e.turnId===t.tid||taskState.tree.jobs.has(e.agentId)))await $.clock.sleep(400)
  if(e.agentId||!t||t.tid!==e.turnId)return yield* next(e)
  if(modelStore.skillGate?.turn===t){
    const gate=modelStore.skillGate
    if(!gate.answered&&gate.valid&&e.index===0&&e.effort===t.effort&&await bound($)){
      gate.answered=true
      try{
        const reply=await rpc($,'ack',{key:gate.key,ok:true})
        gate.accepted=!!reply&&!reply.retire&&modelStore.skillGate===gate&&turnState.active===t
      }catch{}
    }
    if(!gate.accepted){
      if(!gate.answered){gate.answered=true;await emit($,'ack',{key:gate.key,ok:false})}
      return {turnId:e.turnId,index:e.index,answer:'',toolUses:[],stopReason:null,usage:null}
    }
  }
  const step=t.model?{...e,model:t.model,...(t.effort?{effort:t.effort}:{})}:e
  if(t.firstKey){
    const key=t.firstKey
    let accepted=false
    try{
      if(e.index===0&&e.model===t.model&&(!t.effort||(t.firstBase||t.effort)===e.effort)&&await bound($)){
        const mode=await verifyFirstMode($,t.firstMode)
        if(t!==turnState.active)throw Error('Turn changed')
        const checkout=sessionState.discovery?.binding?.worktree
        if(checkout&&((await identify($)).detached!==true||!await bound($)))throw Error('Checkout changed')
        const ok=await rpc($,'first/step',{key,path:checkout?sessionState.workspace?.path:undefined,tid:t.tid,mode,
          turnEffort:t.firstBase?step.effort:undefined,modelState:{model:e.model,effort:e.effort}},checkout?5100:undefined)
        accepted=!!ok&&!ok.retire&&(!checkout||await bound($))&&(!mode||!!await verifyFirstMode($,mode))&&turnState.active===t
      }
    }catch{}
    if(!accepted){
      await emit($,'first/cancel',{key})
      return {turnId:e.turnId,index:e.index,answer:'',toolUses:[],stopReason:null,usage:null}
    }
    delete t.firstKey
    delete t.firstMode
    delete t.firstBase
  }
  if(modelStore.skillGate?.turn!==t)modelStore.baseline={model:e.model,effort:e.effort}
  t.requested=safeModel(step.model)?step.model:''
  // A rewritten effort can be lowered by the engine. turn.complete.usage
  // reports its actual model, but not its resulting effort.
  t.level=!t.model&&typeof step.effort==='string'?step.effort:''
  await beginToolStep($,t)
  const stream=next(step),deltas=open($,t),tools=[]
  try{
    for(;;){
      const piece=await stream.next()
      if(piece.done){
        finishToolStep(t,step,tools,piece.value)
        return piece.value
      }
      const v=piece.value
      if(v.kind==='text')deltas.push(v.text)
      if(v.kind==='tool'){
        tools.push({id:v.id,name:v.name})
        if(tools.length>maxToolSteps)tools.shift()
      }
      yield v
    }
  }finally{await deltas.finish()}
}
async function onComplete($,e,next){
  if(!e.agentId&&!turnState.active&&!turnState.last&&!turnState.pending&&reviewState.restoredTurn&&reviewState.restoredTurn.tid===e.turnId){
    const n=reviewState.restoredTurn
    try{
      if(!sessionState.me||!sessionState.identified)await identify($)
      if(n.id===sessionState.me?.id&&n.sid===sessionState.sid&&n.project===sessionState.workspace?.id&&await bound($)&&
         reviewState.restoredTurn===n&&!turnState.active&&!turnState.last&&!turnState.pending){
        turnState.active={tid:n.tid,state:'running'}
        reviewState.restoredTurn=null
      }
    }catch{}
  }
  if(sessionState.workspace&&!e.agentId&&turnState.active?.tid===e.turnId){
    const t=turnState.active,start=turnState.observation
    if(reviewState.nativeReview)await closeNative($,reviewState.nativeReview)
    const end=await observedMS($)
    if(turnState.active!==t)return next(e)
    const state=e.isAborted?'cancelled':e.answer?'completed':'failed'
    const model=safeModel(e.usage?.model)?e.usage.model:''
    let step=-1
    try {
      const rows=await transcript($)
      reconcileTools(t,rows)
      if(Array.isArray(rows))recordSteerPositions(rows,t)
      if(turnState.active===t&&Array.isArray(rows))for(let i=rows.length-1;i>=0;i--){
        if(rows[i].role==='user'&&rows[i].text)break
        if(rows[i].role==='assistant'&&rows[i].text){
          step=i
          recordAnswer(rows,i,{model,effort:t.level},e,start,end)
          break
        }
      }
    }catch{}
    if(turnState.active!==t)return next(e)
    const telemetry=await sampleTelemetry($,t,state)
    if(turnState.active!==t)return next(e)
    turnState.lastAnswer={...boundedAnswer(e.answer||''),...telemetry}
    turnState.last={tid:t.tid,state,step,requested:t.requested,level:t.level,reported:model,snapshot:!!e.answer}
    if(state==='completed'&&reviewState.toolTrace?.turn===t&&reviewState.toolTrace.running===0&&reviewState.toolTrace.last?.expired&&
       reviewState.toolTrace.last.failed&&reviewState.toolTrace.last.batch){
      turnState.last.approvalExpired=true
      turnState.last.expiredCall=reviewState.toolTrace.last.call
    }
    reviewState.toolTrace=null
    modelStore.skillGate=null
    turnState.active=null
    turnState.observation=null
    if(sessionState.me)await emit($,'end',{turn:turnState.last,...turnState.lastAnswer})
  }
  return next(e)
}

// src/hooks.mjs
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
