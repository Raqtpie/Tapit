import { cfg, modelStore, planState, turnState } from './state.mjs'
import { emit } from './transport.mjs'
import { bound } from './binding.mjs'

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

export { appendEffort, effortCommand, renderEffort, sendEffort, submitEffort }
