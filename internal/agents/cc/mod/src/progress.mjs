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

export { currentSuggestion, turnCards, planChange, planTool, wrapTool }
