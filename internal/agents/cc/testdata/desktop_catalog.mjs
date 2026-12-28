// Offline get_session/list_sessions responses and a real Tapit Unix socket.
import {strict as assert} from 'node:assert'
import {request} from 'node:http'
import {mkdirSync,readFileSync,writeFileSync} from 'node:fs'
import {assemble} from '../mod/build.mjs'

const {socket,sid,self,rows,engineRoot}=JSON.parse(readFileSync(0,'utf8'))
if(engineRoot!==self.cwd){
  assert.ok(socket.startsWith(process.env.HOME+'/tapit/cc/'))
  const dir=process.env.HOME+'/.claude/sessions'
  mkdirSync(dir,{recursive:true,mode:0o700})
  writeFileSync(dir+'/'+process.pid+'.json',JSON.stringify({pid:process.pid,sessionId:sid,hostSessionId:self.id,cwd:engineRoot}),{flag:'wx',mode:0o600})
}
const cfg={socket,userPlugin:true,discoverProjects:true,create:true,projects:[],redact:true}
const code=(await assemble()).replace('__TAPIT_SETTINGS__',JSON.stringify(cfg))
const mod=await import('data:text/javascript;base64,'+Buffer.from(code).toString('base64'))
const hooks={},posts=[]
mod.register((name,...args)=>{hooks[name]=args.at(-1);return {catch(){}}})
const model='claude-opus-5-5'
const native=({id,...row})=>({...row,sessionId:id,model,effort:'high',title:'sensitive sample',other:'not projected'})
const invalid={sessionId:'local_11223344-0123-4123-8321-102938475612',cwd:'/excluded'}
let poll,folder=engineRoot,policy='allow',moved=false
const api={
  clock:{every(_ms,cb){poll=cb;return ()=>{poll=undefined}}},
  session:{root:async()=>folder,id:async()=>sid,model:async()=>model,
    messages:async()=>[{role:'user',text:'resumed question'},{role:'assistant',text:'resumed answer'}]},
  settings:{read:async()=>undefined},
  config:{list:async()=>[{key:'model',kind:'choice',provider:{plugin:'engine',tier:'core'},value:model,options:[model,'sonnet']}]},
  state:{get:async()=>({value:'default',version:1})},
  tool:{list:async()=>['mcp__ccd_session_mgmt__get_session','mcp__ccd_session_mgmt__list_sessions','mcp__ccd_session__start_session'].map(name=>({mcp:true,name})),
    check:async({tool})=>({decision:tool.endsWith('__list_sessions')?policy:'allow'})},
  mcp:{async call(group,op,input){
    assert.equal(group,'ccd_session_mgmt')
    if(op==='get_session'){
      assert.equal(input.session_id,'self')
      return {structuredContent:{...native(self),cliSessionId:sid}}
    }
    assert.equal(op,'list_sessions')
    assert.deepEqual(input,{include_archived:false,limit:2000})
    if(moved)folder='/elsewhere'
    return {structuredContent:[...rows.map(native),{...invalid,isRemote:true},{...invalid,isArchived:true},
      {...invalid,sessionId:'remote_11112222-5555-6666-7777-555533332222'},{...invalid,worktreePath:'/wrong'}]}
  }},
  http:{fetch:async(url,{body,socketPath})=>{
    assert.equal(socketPath,socket)
    assert.doesNotMatch(body,/sensitive sample|not projected|excluded|elsewhere|remote_/)
    const path=new URL(url).pathname
    const response=await new Promise((resolve,reject)=>{
      const req=request({method:'POST',socketPath,path,headers:{host:'localhost'}},res=>{
        let text=''
        res.setEncoding('utf8')
        res.on('data',s=>{text+=s})
        res.on('end',()=>resolve({ok:res.statusCode===200,text}))
      })
      req.on('error',reject)
      req.end(body)
    })
    posts.push({path,body:JSON.parse(body),ok:response.ok})
    return response
  }}
}
await hooks['session.start'](api,{cwd:engineRoot},x=>x)
assert.equal(typeof poll,'function')
await poll()
await poll()
assert.ok(posts.every(p=>p.ok))
const index=posts.find(p=>p.path==='/index')?.body
assert.equal(index?.rows.length,rows.length)
assert.equal(index.rows[0].id,self.id)
assert.ok(index.rows.every(r=>r.title===''&&!r.cwd&&!r.worktreePath&&!r.originCwd))
const live=posts.find(p=>p.path==='/poll'&&p.body.self?.id===self.id)?.body
assert.equal(live?.path,engineRoot)
assert.ok(live?.createTargets?.includes('@general'))
assert.ok(live?.modelState?.startProjects?.includes('@general'))
if(engineRoot!==self.cwd){
  process.stdout.write('ready\n')
  const answered=()=>posts.some(p=>p.path==='/ack'&&p.body.page&&p.ok)
  for(let i=0;i<250&&!answered();i++){
    await poll()
    if(!answered())await new Promise(resolve=>setTimeout(resolve,10))
  }
  assert.ok(answered())
}
// A denied refresh or a changed reporter cannot overwrite a good index.
policy='ask'
for(let i=0;i<40;i++)await poll()
policy='allow'
moved=true
for(let i=0;i<40;i++)await poll()
assert.equal(posts.filter(p=>p.path==='/index').length,1)
folder=engineRoot
moved=false
for(let i=0;i<48;i++)await poll()
assert.ok(posts.filter(p=>p.path==='/index').length>1)
