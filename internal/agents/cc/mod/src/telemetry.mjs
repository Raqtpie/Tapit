import { planChange, planTool, wrapTool } from './progress.mjs'
import { bridgeState, reviewState, sessionState, turnState } from './state.mjs'
import { observedMS } from './history.mjs'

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

export { localTarget, beginTool, beginToolStep, finishTool, finishToolStep, maxToolSteps, reconcileTools, sampleTelemetry }
