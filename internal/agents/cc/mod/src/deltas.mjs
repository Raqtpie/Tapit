import { reviewState, sessionState, turnState } from './state.mjs'
import { boundedAnswer, deltaSender, limit } from './transport.mjs'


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

export { open }
