import { cfg, sessionState } from './state.mjs'
import { bound, host, localID, same, spareRoot } from './binding.mjs'
import { localTarget } from './telemetry.mjs'
import { turnCards } from './progress.mjs'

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

// Resolve only an explicit direct relationship. A title, nested sidebar
// position, or a sibling with the same cwd does not establish one.
function panelParent(row) {
  const a=row?.parentSessionId,b=row?.sideChat?.parentSessionId
  if(a&&b&&a!==b)return
  const id=a||b
  if(typeof id==='string'&&localID.test(id)&&id!==row?.sessionId)return id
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
  const parent=panelParent(self)
  if(byId.get(self.sessionId)===null)throw Error('Ambiguous owner')
  if(parent&&!byId.get(parent))report.incomplete=true
  for(const [id,row] of byId){
    if(id===self.sessionId||!row)continue
    const child=panelParent(row)===self.sessionId
    if(child===(id===parent))continue
    if(row.isRemote||row.isArchived||typeof row.cwd!=='string'||!row.cwd.startsWith('/')||
       row.cwd.length>4096||spareRoot(row.cwd)||row.worktreePath&&row.worktreePath!==row.cwd||
       row.originCwd!=null&&(typeof row.originCwd!=='string'||row.originCwd.length>4096)||
       row.cliSessionId!=null&&(typeof row.cliSessionId!=='string'||row.cliSessionId.length>256))continue
    const side=child&&(row.sideChat===true||!!row.sideChat&&typeof row.sideChat==='object'&&!Array.isArray(row.sideChat))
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

export { observePanelEvent, readPanel }
