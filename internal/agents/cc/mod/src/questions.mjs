import { questionState, sessionState, turnState } from './state.mjs'
import { bound } from './binding.mjs'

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

export { answerQuestion, askUser, checkedQuestion }
