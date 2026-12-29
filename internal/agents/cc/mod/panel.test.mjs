import test from 'node:test'
import assert from 'node:assert/strict'
import {assemble} from './build.mjs'

const source=await assemble()
const root='/work/lab',id='local_01020304-0506-0708-090a-0b0c0d0e0f10'
const sid=n=>id.slice(0,-1)+n
const row=(n,fields={})=>({sessionId:sid(n),cwd:root,...fields})
const main=row(0,{cliSessionId:'engine',parentSessionId:sid(1)})
async function fixture(opts={}){
  const c={local:'p',socket:'unused',projects:[{id:'p',path:root}],...opts}
  const script=source.replace('__TAPIT_SETTINGS__',JSON.stringify(c))+'\nexport {sessionState,execute,observePanelEvent,catalog}\n// '+Math.random()
  const m=await import('data:text/javascript;base64,'+Buffer.from(script).toString('base64'))
  const state={sid:'engine',rows:[main],messages:[],agents:[],tools:[],usage:[]}
  Object.assign(m.sessionState,{me:{id,project:'p'},workspace:c.projects[0],sid:'engine',identified:true})
  const api={
    session:{root:async()=>root,id:async()=>state.sid,messages:async args=>{
      assert.deepEqual(args,{last:512})
      return state.messages
    },usage:async args=>{
      assert.deepEqual(args,{breakdown:'summary'})
      return {context:{breakdown:{memoryFiles:state.usage}}}
    }},
    tool:{list:async()=>['get_session','list_sessions'].map(k=>({mcp:true,name:'mcp__ccd_session_mgmt__'+k})),
          check:async()=>({decision:'allow'})},
    mcp:{call:async(group,op,input)=>{
      state.tools.push([group,op])
      if(op==='get_session'){assert.equal(input.session_id,'self');return {structuredContent:main}}
      assert.equal(op,'list_sessions')
      assert.equal(input.include_archived,false)
      return {structuredContent:{sessions:state.rows}}
    }},
    vcs:{detect:async()=>({vcs:'git',root,branch:'main',remote:'private url'}),list:async()=>[{path:root,vcs:'git'},{path:'/work/feature',vcs:'git',branch:'feature'}]},
    agent:{list:async()=>state.agents}
  }
  const panel=async()=> (await m.execute(api,{id,sid:'engine',project:'p',op:'panel'})).panel
  const receive=e=>m.observePanelEvent(api,e,x=>x)
  return {api,state,panel,receive,catalog:()=>m.catalog(api)}
}
test('panel requires direct, unambiguous relationships and never opens a sibling',async()=>{
  const {state,panel}=await fixture()
  state.rows.push(row(1),row(2,{parentSessionId:id,sideChat:true}),row(3,{parentSessionId:id,detached:true}),
    row(4,{title:'side chat'}),row(5,{isArchived:true,parentSessionId:id}),row(6,{parentSessionId:id,isRemote:true}),
    row(7,{parentSessionId:id}),row(7,{parentSessionId:id}),row(8,{parentSessionId:sid(1)}))
  const r=await panel()
  assert.deepEqual(r.relations.map(x=>[x.id,x.kind,x.detached]),[[sid(1),'parent',false],[sid(2),'side',false],[sid(3),'child',true]])
  assert.deepEqual(state.tools.map(x=>x[1]),['get_session','list_sessions'])
  assert.deepEqual(r.worktrees.map(x=>x.branch),['main','feature'])
  assert.doesNotMatch(JSON.stringify(r),/private url|side chat/)
})
test('only local parent chains and completed, main-session evidence are projected',async()=>{
  const {state,panel,receive}=await fixture()
  const agent=(id,props={})=>({kind:'local_agent',id,cwd:root,label:id,taskStatus:'running',...props})
  state.agents=[agent('root'),agent('child',{parentId:'root'}),agent('orphan',{parentId:'absent'}),agent('loop',{parentId:'loop'}),
    agent('plugin',{spawnedBy:'plugin'}),agent('foreign',{cwd:'/other'}),agent('teammate',{teammateId:'peer'})]
  state.usage=[{type:'Project',path:'private-settings'},{type:'AutoMem',path:'private-memory'}]
  const event={source:'github',from:'system',kind:'pull_request.closed',data:{pr:'owner/repo#12',outcome:'merged'},untrustedKeys:[]}
  const frame={origin:{kind:'task-notification'},event}
  assert.equal(receive(frame),frame)
  receive({...frame,event:{...event,data:{pr:'evil/private#1'},untrustedKeys:['pr']}})
  const use=(id,tool,input,other={})=>({tool_use_id:id,tool,input,result:{},...other})
  state.messages=[
    {role:'user',text:'private prompt'},
    {role:'assistant',agentId:'x',text:'https://github.com/evil/private/pull/3'},
    {role:'assistant',text:'https://github.com/owner/repo/pull/12 and https://github.com/owner/repo/issues/8',toolUses:[
      use('1','Read',{file_path:root+'/ok.md'}),use('2','Read',{file_path:root+'/.env'}),
      use('3','WebFetch',{url:'https://example.com/secret?token=hidden'}),
      use('4','Skill',{skill:'research'}),use('5','Read',{file_path:root+'/forbidden'}),
      use('6','mcp__ccd_turn__update_plan',{items:[{content:'Plan',status:'completed'}]}),
      use('7','mcp__service__list',{token:'hidden'}),use('8','Agent',{description:'hidden'},{agentId:'foreign'})]},
    {role:'user',toolResults:[{tool_use_id:'5',isError:true}]}]
  const r=await panel()
  assert.deepEqual(r.items.filter(x=>x.kind==='agent').map(x=>x.key),['root','child'])
  assert.deepEqual(r.items.filter(x=>x.kind==='pr').map(x=>x.status),['merged-event'])
  assert.deepEqual(r.items.filter(x=>x.kind==='file').map(x=>x.title),['ok.md'])
  assert.equal(r.items.filter(x=>x.kind==='memory').length,2)
  for(const kind of ['web','issue','task','skill','mcp'])assert.ok(r.items.some(x=>x.kind===kind),kind)
  assert.doesNotMatch(JSON.stringify(r),/evil|hidden|private|secret|forbidden|\.env/)
})
test('panel rejects a changed binding, degrades without optional APIs and honors redaction',async()=>{
  const {api,panel,state}=await fixture()
  delete api.vcs
  assert.equal((await panel()).incomplete,true)
  api.agent.list=async()=>{state.sid='replaced';return []}
  await assert.rejects(panel(),/Stale panel/)
  const f=await fixture({redact:true})
  f.state.agents=[{kind:'local_agent',cwd:root,id:'job',name:'private-title',description:'private-text'}]
  f.state.messages=[{role:'assistant',text:'https://github.com/private/issue/pull/1'}]
  const r=await f.panel()
  assert.equal(r.items[0].title,'Agent')
  assert.doesNotMatch(JSON.stringify(r),/private/)
})

test('uses observed targets, retains completed Agent records, and bounds local replies',async()=>{
  const {state,panel}=await fixture()
  state.rows=Array.from({length:128},(_,i)=>row(1,{sessionId:id.slice(0,-4)+(i+1).toString(16).padStart(4,'0'),
    parentSessionId:id,cwd:'/'+ 'x'.repeat(4000),originCwd:'/'+'z'.repeat(4000)}))
  state.messages=[{role:'assistant',toolUses:[
    {tool:'Agent',tool_use_id:'a',agentId:'known',durationMs:500,input:{description:'Check'},result:{}},
    {tool:'Read',tool_use_id:'b',input:{file_path:root+'/before.txt'}},
    {tool:'Read',tool_use_id:'c',input:{file_path:root+'/misleading.txt'}},
  ]},{role:'user',toolResults:[
    {tool_use_id:'b',result:{file:{filePath:root+'/actual.txt'}}},
    {tool_use_id:'c',result:{filePath:'/another-project/private'}},
  ]}]
  const r=await panel()
  assert.equal(r.incomplete,true)
  assert.ok(JSON.stringify(r).length<550000)
  assert.ok(r.items.some(x=>x.kind==='file'))
  state.rows=[main]
  const out=await panel()
  assert.deepEqual(out.items.filter(x=>x.kind==='file').map(x=>x.title),['actual.txt'])
  assert.deepEqual(out.items.filter(x=>x.kind==='agent').map(x=>x.status),['completed'])
})

test('Desktop lists other sessions with startedBy and omits the caller',async()=>{
  const {state,panel,catalog}=await fixture()
  state.rows=[row(1),row(2,{startedBy:id,sideChat:true}),row(3,{startedBy:id}),
    row(4,{nestedUnder:id,sideChat:true}),row(5,{startedBy:id,parentSessionId:sid(1),sideChat:true}),
    row(6,{startedBy:id,sideChat:true,detached:true}),row(7,{startedBy:id,sideChat:true,isRemote:true}),
    row(8,{startedBy:id,sideChat:true}),row(8,{startedBy:id,sideChat:true})]
  const index=await catalog()
  assert.deepEqual(index.sideChats,[{id:sid(2),parent:id}])
  assert.deepEqual(index.childChats,[{id:sid(3),parent:id},{id,parent:sid(1)}])
  assert.equal(index.rows[0].id,id)
  assert.ok(index.rows.some(r=>r.id===sid(2)))
  assert.deepEqual((await panel()).relations.map(r=>[r.id,r.kind]),
    [[sid(1),'parent'],[sid(2),'side'],[sid(3),'child'],[sid(6),'child']])
})

test('index keeps direct children separate from side chats and excludes detached and ambiguous links',async()=>{
  const {state,catalog}=await fixture()
  state.rows=[row(2,{startedBy:id}),row(3,{sideChat:{parentSessionId:sid(2)}}),
    row(4,{parentSessionId:id,detached:true}),row(5,{startedBy:id,sideChat:true,detached:true}),
    row(6,{startedBy:sid(9)}),row(7,{nestedUnder:id}),row(8,{startedBy:id,isArchived:true})]
  const result=await catalog()
  assert.deepEqual(result.childChats,[{id:sid(2),parent:id}])
  assert.deepEqual(result.sideChats,[{id:sid(3),parent:sid(2)}])
  assert.ok(result.rows.some(r=>r.id===sid(4)))
  state.rows[0].detached=true
  assert.deepEqual((await catalog()).childChats,[])
})
