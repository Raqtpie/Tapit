import { cfg } from './state.mjs'
import { bound, same } from './binding.mjs'
import { nativeHooks } from './native.mjs'

// Input objects have already been parsed by the host. Project only
// fields whose meaning is understood by both ends of the private IPC.
// Case variants of known fields are ambiguous. Never forward extensions.
const fields=new Map([
  ['Write',['file_path','content','append']],
  ['Edit',['file_path','old_string','new_string','replace_all']],
  ['Read',['file_path','offset','limit','pages']],
  ['Bash',['command','description','timeout','run_in_background','dangerouslyDisableSandbox','extraPermission']],
  ['WebFetch',['url','prompt']],
])
function project(tool,input) {
  const keys=fields.get(tool)
  if(!keys||!input||typeof input!=='object'||Array.isArray(input))return
  const result={}
  for(const name of Object.keys(input)){
    if(keys.includes(name))result[name]=input[name]
    else if(keys.some(key=>key.toLowerCase()===name.toLowerCase()))return
  }
  if(tool==='Read'&&['offset','limit','pages'].some(key=>key in result))return
  const flag=tool==='Write'?'append':tool==='Edit'?'replace_all':tool==='Bash'?'extraPermission':null
  if(flag&&flag in result){
    if(result[flag]!==false&&result[flag]!==undefined)return
    delete result[flag]
  }
  return result
}
function matches(tool,snapshot,current) {
  const value=project(tool,current)
  return !!snapshot&&!!value&&fields.get(tool).every(k=>snapshot[k]===value[k])
}
function eligible(path,content,root=cfg.writeRoot) {
  if(typeof path!=='string')return false
  const i=path.lastIndexOf('/')
  return root&&same(path.slice(0,i),root)&&/^[A-Za-z0-9][A-Za-z0-9_-]{0,63}\.(txt|md)$/.test(path.slice(i+1))&&
    typeof content==='string'&&content.length<=4096&&!/[\u0000-\u0008\u000b\u000c\u000e-\u001f\u202a-\u202e\u2066-\u2069]/.test(content)
}
function simpleCommand(input) {
  return reviewCommand(input)&&/^[A-Za-z0-9_./+-]+( +[A-Za-z0-9_./:+@%,=-]+)*$/.test(input.command)
}
function reviewCommand(input,outside=false) {
  return !!project('Bash',input)&&(input.description===undefined||typeof input.description==='string')&&
    (input.run_in_background===undefined||input.run_in_background===false)&&
    (outside?input.dangerouslyDisableSandbox===true:
      input.dangerouslyDisableSandbox===undefined||input.dangerouslyDisableSandbox===false)&&
    (input.timeout===undefined||Number.isSafeInteger(input.timeout)&&input.timeout>0)&&
    typeof input.command==='string'&&input.command.length<=5000&&!!input.command.trim()&&
    !/[\p{Cc}\p{Cf}\p{Cs}\p{Zl}\p{Zp}\ufffd]/u.test(input.command)
}
const sourceFile=/^[a-zA-Z0-9][a-zA-Z0-9_-]{0,63}\.(c|cc|cpp|h|hpp|go|rs|py|rb|java|kt|kts|swift|m|mm|js|jsx|mjs|cjs|ts|tsx|vue|svelte|dart|scala|cs|php|lua|html|css|scss|less|sql|proto|graphql)$/
function localEdit(input,root=cfg.editRoot,textOnly=false) {
  if(!input||typeof input.file_path!=='string'||typeof input.old_string!=='string'||!input.old_string||
     typeof input.new_string!=='string'||input.old_string===input.new_string||
     input.old_string.length>4096||input.new_string.length>4096||
     !project('Edit',input))return false
  const i=input.file_path.lastIndexOf('/')
  return i>0&&root&&same(input.file_path.slice(0,i),root)&&
    (textOnly?scopeLeaf(input.file_path.slice(i+1)):sourceFile.test(input.file_path.slice(i+1)))
}
function scopeLeaf(name) {
  return /^[A-Za-z0-9][A-Za-z0-9_-]{0,63}\.(txt|md)$/.test(name)&&
    !/(?:private[-_ ]?key|api[-_ ]?key|secret|password|passwd|token|credentials?|access[-_ ]?key|id_rsa|id_ed25519)/i.test(name)&&
    !/(^|[-_])(auth|config|settings|env|key|keys|wallet|private|identity|cert|ssh|session)([-_.]|$)/i.test(name)
}
function liveDirectory(input,read=false) {
  if(!nativeHooks||cfg.dynamicDirectories!==true||(read?cfg.sessionReadRoot:cfg.sessionWriteRoot))return
  const file=input?.file_path
  if(typeof file!=='string'||!file.startsWith('/')||file.includes('/../')||file.includes('/./'))return
  const pos=file.lastIndexOf('/')
  if(pos>0&&pos<file.length-1)return file.slice(0,pos)
}
function directRead(input) {
  const path=input?.file_path
  if(typeof path!=='string'||!project('Read',input))return false
  if(liveDirectory(input,true))return true
  if(!cfg.sessionReadRoot)return false
  const i=path.lastIndexOf('/')
  return i>0&&same(path.slice(0,i),cfg.sessionReadRoot)&&scopeLeaf(path.slice(i+1))
}
function scopedFetch(input) {
  if(cfg.webFetchApprovals!==true||typeof input?.url!=='string'||input.url.length>2048||
     typeof input.prompt!=='string'||!input.prompt.trim()||input.prompt.length>4096||
     /[\u0000-\u0008\u000b\u000c\u000e-\u001f\u007f\u202a-\u202e\u2066-\u2069]/.test(input.prompt)||
     !project('WebFetch',input))return false
  const m=/^https?:\/\/([a-z0-9.-]+)(\/[a-zA-Z0-9_./~-]*)?$/.exec(input.url)
  if(!m||m[1].length>253||!/\.[a-z]{2,63}$/.test(m[1]))return false
  return m[1].split('.').every(s=>!s.startsWith('xn--')&&/^[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?$/.test(s))&&
    !(m[2]||'').split('/').some(s=>s==='.'||s==='..')
}
async function commandBound($) {
  try{return await bound($)&&same(await $.session.cwd(),cfg.commandRoot)}
  catch{return false}
}

export { commandBound, directRead, eligible, liveDirectory, localEdit, matches, project, scopeLeaf, scopedFetch, simpleCommand, reviewCommand }
