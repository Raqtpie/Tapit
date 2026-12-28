import { bridgeState, cfg, sessionState } from './state.mjs'
import { bound } from './binding.mjs'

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

export { boundedAnswer, deltaSender, emit, limit, rpc }
