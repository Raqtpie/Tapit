import { cfg, creationState, modelStore, planState, questionState, sessionState, turnState } from './state.mjs'
import { bound, descriptor, desktopAllowed, get } from './binding.mjs'
import { fixedModel } from './models.mjs'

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

export { desktopDefault, desktopRoute, levels, magpieAlias, pickerOptions, publicModel, safeModel }
