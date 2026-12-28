import { cfg, creationState, modelStore, planState, questionState, sessionState, turnState } from './state.mjs'
import { bound, descriptor, desktopAllowed, get } from './binding.mjs'
import { desktopDefault, desktopRoute, levels, magpieAlias, pickerOptions, publicModel, safeModel } from './catalog.mjs'
import { effortCommand } from './effort.mjs'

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

export { canSelect, firstChoices, fixedModel, matchesFirstModel, modelChange, modelChoices, readModel, settingAllowed }
