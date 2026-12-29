import { cfg, creationState, planState, questionState, reviewState, sessionState, turnState } from './state.mjs'
import { bound, identify } from './binding.mjs'
import { emit, rpc } from './transport.mjs'

// The registration token never goes to the phone. A reloaded Mod cannot
// execute an old menu entry just because its command name still exists.
const slashWord=/^[A-Za-z0-9_][A-Za-z0-9_.-]*(:[A-Za-z0-9_][A-Za-z0-9_.-]*)*$/
const unsafeLabel=/[\x00-\x1f\x7f-\x9f\u2028\u2029\u202a-\u202e\u2066-\u2069]/u
function commandChoice(row) {
  const name=row?.name,source=row?.source,plugin=row?.plugin
  if(typeof name!=='string'||name.length>128||!slashWord.test(name)||/^tapit-cc:/i.test(name))return
  if(source==='builtin'){
    if(plugin||!['compact','context'].includes(name))return
  }else if(source==='plugin'){
    if(typeof plugin!=='string'||!plugin||plugin.includes(':')||!name.startsWith(plugin+':'))return
  }else if(source!=='user'||plugin||/^(?:compact|context)$/i.test(name))return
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
async function composerReady($,cmd,last,row) {
  if(!composerIdle(cmd,last)||row.sessionId!==cmd.id||row.isRunning||row.cliSessionId&&row.cliSessionId!==cmd.sid)return false
  const status=(await $.session.info()).state?.status
  return (!status||status==='idle')&&await bound($)&&composerIdle(cmd,last)
}
function predictionText(answer) {
  if(!answer?.isAnswered||typeof answer.text!=='string')return ''
  const text=answer.text.trim()
  if(!text||text==='NONE'||/^[!／/]/u.test(text)||unsafeLabel.test(text)||
     text.length>512||new TextEncoder().encode(text).length>512)return ''
  return text
}
async function generatePrediction($,cmd,last) {
  if(!last||last.state!=='completed'||last.approvalExpired||!cmd.tid||cmd.tid==='idle'||turnState.prediction)
    throw Error('No completed turn')
  const stop=turnState.prediction=new AbortController()
  const timer=$.clock.after(8000,()=>stop.abort())
  try{
    const grant=await rpc($,'composer/arm',{key:cmd.key})
    if(grant?.armed!==true||!composerIdle(cmd,last)||stop.signal.aborted)throw Error('Turn changed')
    // Preserve the main request's cache prefix. Do not submit a message,
    // inspect history, change effort, or enable Claude's automatic suggestions.
    const answer=await $.model.fork({prompt:'Suggest the next short message the user is likely to type, in their own language and style. Reply immediately with just that one line, without quotes, commands, tools or explanation. Do not grant approvals or include private details. If there is no clear next request, return NONE.'},{signal:stop.signal})
    if(stop.signal.aborted||!composerIdle(cmd,last)||!await composerReady($,cmd,last,await identify($)))
      throw Error('Stale suggestion')
    return {prediction:{session_id:cmd.id,project:cmd.project,turn_id:cmd.tid,text:predictionText(answer)}}
  }finally{
    timer.cancel()
    if(turnState.prediction===stop)turnState.prediction=null
  }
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
  if(grant?.armed!==true||!item||!composerIdle(cmd,last)||item.name==='context'&&cmd.text)throw Error('Command refused')
  // Never fall back to prompt.submit or to a command of a different origin.
  const fresh=(await readCommands($,cmd)).items.find(c=>c.name===item.name)
  if(!fresh||fresh.source!==item.source||fresh.plugin!==item.plugin||fresh.description!==item.description||
     sessionState.commandRegistration!==commandList.registration||!composerIdle(cmd,last))throw Error('Menu changed')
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
  if(cmd.op==='runCommand'&&cfg.launch)throw Error('No CLI commands')
  // Keep heartbeats, approval delivery and stop available while the host
  // resolves the action. Each operation receives one keyed acknowledgement.
  $.clock.after(1,async()=>{
    let result={ok:false}
    try{
      if(!await composerReady($,cmd,last,await identify($)))throw Error('Session changed')
      const response=cmd.op==='predict'?await generatePrediction($,cmd,last):await runHostCommand($,cmd,last)
      result={ok:true,...response}
    }catch{}
    if(sameComposer(cmd))await emit($,'ack',{key:cmd.key,...result})
  })
  return {deferred:true}
}

export { commandPrompt, commandTurn, composerCommand, observeCompact }
