// Offline contract test. Only synthetic Desktop rows and in-memory commands.
import test from 'node:test'
import assert from 'node:assert/strict'
import {readFile} from 'node:fs/promises'
import {assemble} from './build.mjs'

const source=await readFile(new URL('./register.js',import.meta.url),'utf8')
test('the installed standalone module exactly matches its sources',async()=>{
 assert.equal(source.replace(/\r\n/g,'\n'),await assemble())
 assert.equal(source.split('__TAPIT_SETTINGS__').length,2)
 assert.equal(source.match(/^export /gm)?.length,1)
 assert.doesNotMatch(source,/^import /m)
})
test('the Claude static hook loader sees a literal or a top-level callback for every registration',()=>{
 const top=new Set([...source.matchAll(/^(?:async )?function\*? (\w+)\(\$,e,next\)/gm)].map(m=>m[1]))
 const hooks=source.split('\n').filter(line=>/\bon\('/.test(line))
 assert.ok(hooks.length>=15)
 for(const line of hooks){
   if(line.includes(',($,e,next)=>'))continue
   const handler=line.match(/,(\w+)\)(?:[.}]|$)/)?.[1]
   assert.ok(top.has(handler),line)
 }
 assert.ok(top.has(source.match(/\.catch\((onCheckFailure)\)/)?.[1]))
 assert.doesNotMatch(source,/\bcore\./)
})
const id='local_01020304-0506-0708-090a-0b0c0d0e0f10'
const seed={sessionId:id,title:'seed',cwd:'/work/lab'}
const cfg={local:'p',socket:'/private/cc.sock',projects:[{id:'p',path:seed.cwd}],writeRoot:seed.cwd}
const reviewToken='aaaaaaaa-bbbb-4ccc-8ddd-eeeeeeeeeeee.'+'b'.repeat(64)
const identity=x=>x
async function fixture(overrides={},start=true,sourceModule) {
 const settings={...cfg,...overrides}
 const hooks={},posts=[],state={rows:[],response:{},args:null,filters:{}}
 const api={
   state:{get:async()=>({value:'default',version:1})},
   session:{id:async()=>'engine',messages:async({last}={})=>last?state.rows.slice(-last):state.rows.map(({uuid,...row})=>row)},
   clock:{every(_ms,cb){state.poll=cb;return ()=>{state.poll=null}}},
   tool:{list:async()=>['list_sessions','get_session'].map(k=>({mcp:true,name:'mcp__ccd_session_mgmt__'+k})),check:async()=>({decision:'allow'})},
   mcp:{call:async(_group,op)=>({content:[],structuredContent:op==='get_session'?seed:[
     seed,{...seed,cwd:'/work/lab-copy',title:'private sibling'},{...seed,isRemote:true,title:'remote'},
     {...seed,worktreePath:'/work/a',title:'checkout'},{...seed,isArchived:true,title:'archived'}
   ]})},
   http:{fetch:async(url,o)=>{
     const op=url.split('/').at(-1),v=JSON.parse(o.body)
     posts.push({op,...v})
     if(op==='ask'&&state.choice){
       const choice=v.review?.received?'received':v.review?.token?state.choice.choice:'wait'
       return {ok:true,text:JSON.stringify({...state.choice,choice,token:reviewToken})}
     }
     return {ok:true,text:JSON.stringify(op==='poll'?state.response:{})}
   }},
   prompt:{submit:async arg=>{state.args=arg;return {text:arg.text}}}
 }
 const compiled=source.replace('__TAPIT_SETTINGS__',JSON.stringify(settings))
 const mod=sourceModule||await import('data:text/javascript;base64,'+Buffer.from(compiled+'\n// '+Math.random()).toString('base64'))
 mod.register((name,...args)=>{
   hooks[name]=args.at(-1)
   if(args.length>1)state.filters[name]=args[0]
   return {catch(fn){hooks[name+'.catch']=fn}}
 })
 if(!start)return {hooks,posts,api,state}
 if(settings.discoverProjects){
   api.session.root=async()=>seed.cwd
   const post=api.http.fetch
   api.http.fetch=async(url,o)=>{
     const reply=await post(url,o)
     if(url.endsWith('/desktop/projects'))reply.text=JSON.stringify({projects:settings.projects,bindings:{[id]:settings.local}})
     return reply
   }
 }else{
   await hooks['session.start'](api,{cwd:'/work/lab-copy'},identity)
   assert.equal(state.poll,undefined)
 }
 await hooks['session.start'](api,{cwd:seed.cwd},identity)
 await state.poll()
 assert.deepEqual(posts.find(x=>x.op==='index').rows,[{id,project:settings.local,title:settings.redact?'':'seed'}])
 return {hooks,posts,api,state,async send(cmd){state.response={id,sid:'engine',key:'key',...cmd};await state.poll();state.response={};return posts.findLast(x=>x.op==='ack')}}
}
test('the source graph and the embedded module agree on hooks, binding and stream packets',async()=>{
 const settings={...cfg,userPlugin:true,desktopModes:true,commandRoot:seed.cwd}
 const installed=await fixture(settings)
 const slot='__TAPIT_SETTINGS__'
 assert.equal(Object.hasOwn(globalThis,slot),false)
 Object.defineProperty(globalThis,slot,{value:structuredClone(settings),configurable:true})
 let module
 try{module=await import('./src/hooks.mjs')}finally{delete globalThis[slot]}
 const modules=await fixture(settings,true,module)
 for(const {hooks,api} of [modules,installed]){
   api.session.root=async()=>seed.cwd
   const turnId='module'
   await hooks['turn.start'](api,{turnId,text:'sample'},identity)
   async function* step(){yield {kind:'text',text:'answer'}}
   for await(const _ of hooks['turn.step'](api,{turnId},step)){}
   await hooks['turn.complete'](api,{turnId,answer:'answer'},identity)
 }
 assert.deepEqual(Object.keys(modules.hooks),Object.keys(installed.hooks))
 assert.deepEqual(modules.state.filters,installed.state.filters)
 assert.deepEqual(modules.posts,installed.posts)
})
const general={id:'@general',path:'/work/private-general-directory'}

async function spareFixture(overrides={}) {
 const f=await fixture({userPlugin:true,...overrides},false)
 const cwd='/Users/fixture/.claude/spares/engine-a'
 f.api.session.root=async()=>cwd
 await f.hooks['session.start'](f.api,{cwd},identity)
 assert.equal(f.state.poll,undefined)
 assert.equal(f.posts.length,0)
 f.api.session.root=async()=>seed.cwd
 const turn={turnId:'first',text:'isolated first turn'}
 return {...f,begin:(args={})=>f.hooks['turn.start'](f.api,{...turn,...args},identity)}
}

test('a prewarmed Desktop engine binds its assigned project before the first native request',async()=>{
 const f=await spareFixture()
 await f.begin({agentId:'subagent'})
 assert.equal(f.posts.length,0)
 await f.begin()
 const first=f.posts.find(x=>x.op==='poll')
 assert.equal(first.id,id)
 assert.equal(first.sid,'engine')
 assert.equal(first.project,'p')
 assert.equal(first.turn.tid,'first')
 assert.equal(first.turn.state,'running')
 assert.equal(first.turn.remote,false)
 assert.ok(!JSON.stringify(f.posts).includes('spares'))
 assert.equal(typeof f.state.poll,'function')
 assert.equal(f.state.args,null)
})

test('spare binding rejects unmapped, ambiguous, inactive or changing targets',async()=>{
 for(const trial of ['unlisted','still spare','not local','wrong project','worktree','archived','remote','moved','another engine','policy','project plugin']){
   const f=await spareFixture({userPlugin:trial!=='project plugin'})
   const row={...seed}
   if(trial==='unlisted')f.api.session.root=async()=>'/work/lab-copy'
   if(trial==='still spare')f.api.session.root=async()=>'/Users/fixture/.claude/spares/engine-b'
   if(trial==='not local')row.sessionId='bad'
   if(trial==='wrong project')row.cwd='/work/lab-copy'
   if(trial==='worktree')row.worktreePath=seed.cwd
   if(trial==='archived')row.isArchived=true
   if(trial==='remote')row.isRemote=true
   if(trial==='policy')f.api.tool.check=async()=>({decision:'ask'})
   f.api.mcp.call=async()=>{
     if(trial==='moved')f.api.session.root=async()=>'/elsewhere'
     if(trial==='another engine')f.api.session.id=async()=>'other'
     return {structuredContent:row}
   }
   await f.begin()
   assert.equal(f.posts.length,0,trial)
   assert.equal(f.state.poll,undefined,trial)
 }
})

test('an in-flight spare lookup cannot bind over a newer session.start',async()=>{
 const f=await spareFixture()
 let release,enter
 const entered=new Promise(r=>{enter=r})
 f.api.mcp.call=async()=>{enter();return new Promise(r=>{release=r})}
 const old=f.begin()
 await entered
 await f.hooks['session.start'](f.api,{cwd:'/another/project'},identity)
 release({structuredContent:seed})
 await old
 assert.equal(f.posts.length,0)
 assert.equal(f.state.poll,undefined)
})

test('optional project discovery registers only the assigned Desktop folder, never the spare',async()=>{
 for(const recognized of [true,false]){
   const f=await spareFixture({discoverProjects:true,projects:[]})
   const fetch=f.api.http.fetch
   f.api.http.fetch=async(url,opts)=>{
     const response=await fetch(url,opts)
     if(url.endsWith('/desktop/projects'))response.text=JSON.stringify({projects:recognized?cfg.projects:[]})
     return response
   }
   await f.begin()
   assert.equal(f.posts[0].op,'projects')
   assert.equal(f.posts[0].path,seed.cwd)
   assert.equal(f.posts.some(p=>p.op==='poll'),recognized)
   assert.ok(!JSON.stringify(f.posts).includes('spares'))
 }
})

test('a resumed worktree needs a verified Desktop binding and keeps the live root',async()=>{
 const listed=seed.cwd+'/.claude/worktrees/original',root=seed.cwd+'/.claude/worktrees/resumed'
 for(const scenario of ['engine','desktop','third','foreign sid','unverified','changed']){
   const f=await fixture({userPlugin:true,discoverProjects:true,projects:[]},false)
   const {api,hooks,state,posts}=f
   const row={...seed,cwd:listed,worktreePath:listed,originCwd:seed.cwd,cliSessionId:scenario==='foreign sid'?'other':'engine'}
   api.session.root=async()=>root
   api.mcp.call=async(_g,op)=>({structuredContent:op==='get_session'?row:[row]})
   let valid=scenario!=='unverified'
   const fetch=api.http.fetch
   api.http.fetch=async(url,opts)=>{
     const res=await fetch(url,opts)
     if(url.endsWith('/desktop/projects')){
       if(scenario==='changed')api.session.id=async()=>'other'
       res.text=JSON.stringify({projects:cfg.projects,bindings:valid?{[id]:'p'}:{}})
     }
     return res
   }
   await hooks['session.start'](api,{cwd:scenario==='desktop'?listed:scenario==='third'?'/another':root},identity)
   await state.poll()
   await state.poll()
   const live=()=>posts.filter(p=>p.op==='poll'&&p.self)
   if(!['engine','desktop'].includes(scenario)){
     assert.equal(live().length,0,scenario)
     assert.ok(!posts.some(p=>p.op==='index'),scenario)
     continue
   }
   assert.equal(posts.find(p=>p.op==='projects').desktopRows[0].cwd,listed)
   assert.equal(live().at(-1).path,root)
   assert.equal(live().at(-1).id,id)
   valid=false
   for(let i=0;i<16;i++)await state.poll()
   const before=live().length
   await state.poll()
   assert.equal(live().length,before)
   valid=true
   await state.poll()
   assert.equal(live().length,before+1)
 }
})

test('Desktop refusal is distinct from an uncertain result and releases the pending prompt',async()=>{
 for(const op of ['continue','send']){
   for(const kind of ['drop','malformed','conflicting','lost']){
     const {api,hooks,posts,send}=await fixture()
     await hooks['turn.start'](api,{turnId:'first',text:'first'},identity)
     await hooks['turn.complete'](api,{turnId:'first',isAborted:true},identity)
     let attempts=0
     api.prompt.submit=async()=>{
       attempts++
       if(kind==='lost')throw Error('fixture-private')
       if(kind==='malformed')return {}
       return {drop:'fixture-private',...(kind==='conflicting'?{text:'next'}:{})}
     }
     const ack=await send({op,key:'try',tid:'first',text:'next'})
     assert.equal(ack.ok,false)
     assert.equal(ack.notSubmitted,kind==='drop'?true:undefined)
     assert.ok(!JSON.stringify(posts).includes('fixture-private'))
     assert.equal(attempts,1)
     api.prompt.submit=async arg=>{attempts++;return {text:arg.text}}
     assert.equal((await send({op:'send',key:'another',text:'fresh'})).ok,true)
     assert.equal(attempts,2)
   }
 }
})
const childID='local_11121314-1516-1718-191a-1b1c1d1e1f20'
async function treeFixture() {
 const f=await fixture({stopAll:true}),stops=[],aborts=[]
 const {api,hooks}=f
 api.session.root=api.session.cwd=async()=>seed.cwd
 const list=await api.tool.list()
 api.tool.list=async()=>[...list,{name:'TaskStop',mcp:false}]
 api.tool.call=async({tool,task_id})=>{
   assert.equal(tool,'TaskStop')
   stops.push(task_id)
   return {result:{task_id,task_type:task_id==='agent-one'?'local_agent':'local_bash'}}
 }
 api.turn={abort:async({turnId})=>aborts.push(turnId)}
 api.agent={list:async()=>['agent-one','older'].map(id=>({id,kind:'local_agent',cwd:seed.cwd,startTime:123,taskStatus:'running'}))}
 await hooks['turn.start'](api,{turnId:'t',text:'one'},identity)
 async function record(tool,id,agentId,plugin='engine'){
   const result=tool==='Bash'?{backgroundTaskId:id}:{agentId:id,isAsync:true}
   const next=Object.assign(async()=>({result,ref:'native'}),{origin:{plugin}})
   await hooks['tool.run'](api,{tool,tool_use_id:'call-'+id,agentId},next)
 }
 return {...f,record,stops,aborts}
}
test('stop all targets only native tasks observed under the current main turn and same workspace',async()=>{
 const {hooks,api,send,record,stops,aborts}=await treeFixture()
 await record('Bash','other-turn')
 await hooks['turn.start'](api,{turnId:'t2',text:'next'},identity)
 await record('Bash','main-shell')
 await record('Agent','agent-one')
 await record('Bash','child-shell','agent-one')
 await record('Bash','prior-agent-job','older')
 await record('Bash','plugin-job',undefined,'unrelated')
 api.session.cwd=async()=>'/other'
 await record('Bash','other-workspace')
 api.session.cwd=async()=>seed.cwd
 assert.equal((await send({op:'stopAll',tid:'t'})).ok,false)
 assert.equal((await send({op:'stopAll',tid:'t2',tasks:['untrusted']})).ok,true)
 assert.deepEqual(aborts,['t2'])
 assert.deepEqual(stops,['main-shell','child-shell','agent-one'])
 assert.equal((await send({op:'stopAll',tid:'t2'})).ok,false)
 const notice={origin:{kind:'task-notification'},text:'<task-notification><task-id>agent-one</task-id><tool-use-id>call-agent-one</tool-use-id><output-file>none</output-file><status>killed</status>'}
 const user={...notice,origin:{kind:'user'}}
 assert.equal(hooks['prompt.submit'](api,user,identity),user)
 assert.ok(hooks['prompt.submit'](api,notice,identity).drop)
 assert.equal(hooks['prompt.submit'](api,notice,identity),notice)
})
test('missing TaskStop, native refusal and unconfirmed responses do not claim a tree stop',async()=>{
 for(const scenario of ['missing','wrong','ask','foreign','missing-id']){
   const {api,send,record,aborts,stops}=await treeFixture()
   await record('Agent','agent-one')
   if(scenario==='missing')api.tool.list=async()=>[]
   if(scenario==='wrong')api.tool.call=async()=>({result:{task_id:'different',task_type:'local_agent'}})
   if(scenario==='ask')api.tool.check=async()=>({decision:'ask'})
   if(scenario==='foreign')api.agent.list=async()=>[{id:'agent-one',kind:'local_agent',cwd:'/different'}]
   if(scenario==='missing-id')api.session.id=async()=>'other'
   assert.equal((await send({op:'stopAll',tid:'t'})).ok,false,scenario)
   if(scenario==='missing'||scenario==='missing-id')assert.deepEqual(aborts,[])
   assert.deepEqual(stops,[])
 }
})
test('an opt-in idle default mode can invoke only the native plan entry tool',async()=>{
 for(const scenario of ['regular','old','missing','policy','new-version','busy','plan','moved','deny']){
   const {hooks,state,api,send,posts}=await fixture({permissionSwitch:scenario!=='old'})
   api.session.root=async()=>seed.cwd
   let mode=scenario==='plan'?'plan':'default'
   let version=2
   api.state={get:async()=>({value:mode,version})}
   const tools=await api.tool.list()
   api.tool.list=async()=>scenario==='missing'?tools:[...tools,{name:'EnterPlanMode'}]
   api.tool.check=async({tool})=>({decision:scenario==='policy'&&tool==='EnterPlanMode'?'ask':'allow'})
   const calls=[]
   api.tool.call=async input=>{
     calls.push(input)
     if(scenario==='deny')return {deny:'refused'}
     mode='plan';version++
     return {result:{message:'entered'}}
   }
   if(scenario==='busy')await hooks['turn.start'](api,{turnId:'busy',text:'working'},identity)
   if(scenario==='moved')api.session.root=async()=>'/other'
   await state.poll()
   const offered=posts.findLast(x=>x.op==='poll').mode?.canPlan
   assert.equal(!!offered,['regular','deny','new-version'].includes(scenario),scenario)
   if(scenario==='new-version')version++
   const ack=await send({op:'enterPlan',version:2})
   assert.equal(ack.ok,scenario==='regular',scenario)
   assert.deepEqual(calls,['regular','deny'].includes(scenario)?[{tool:'EnterPlanMode'}]:[])
   if(scenario==='regular'){
     await state.poll()
     assert.deepEqual(posts.findLast(x=>x.op==='poll').mode,{value:'plan',version:3})
     assert.equal((await send({op:'enterPlan',version:3})).ok,false)
   }
 }
})
test('an explicitly registered command root never adds a prompt or changes a policy',async()=>{
 const {api,hooks,posts,state}=await fixture({commandRoot:seed.cwd,writeRoot:''})
 api.session.root=api.session.cwd=async()=>seed.cwd
 await hooks['turn.start'](api,{turnId:'t',text:'terminal'},identity)
 state.choice={sid:'engine',tid:'t',call:'bash',choice:'deny'}
 for(const input of [{command:'echo test'},{command:'echo x && pwd'},{command:'echo x',run_in_background:true}]){
  const e={tool:'Bash',tool_use_id:'bash',input}
  await hooks['tool.call'](api,e,async()=>{
   for(const result of [{decision:'ask'},{decision:'allow'},{decision:'deny'},{decision:'ask',ceiling:true}]){
    const next=Object.assign(async()=>result,{origin:{plugin:'engine'}})
    assert.equal(await hooks['tool.check'](api,e,next),result)
    next.error={kind:'timeout'}
    assert.equal(await hooks['tool.check.catch'](api,e,next),result)
   }
  })
 }
 assert.ok(!posts.some(p=>p.op==='ask'||p.op==='native-stage'))
})
async function pausedBridge(chunks){
 const f=await fixture()
 const {hooks,api,posts}=f
 api.session.root=async()=>seed.cwd
 const old=api.http.fetch
 let release
 const hold=new Promise(r=>release=r)
 let delayed=false
 api.http.fetch=async(url,opts)=>{
   const result=old(url,opts)
   if(!delayed&&url.endsWith('/delta')){
     delayed=true
     if(await hold)throw Error('lost reply')
   }
   return result
 }
 const seen=[]
 const step=async(turnId,frames)=>{
   await hooks['turn.start'](api,{turnId,text:'ask'},identity)
   async function* next(){yield* frames;return {answer:'host answer'}}
   const stream=hooks['turn.step'](api,{turnId},next)
   for(;;){
     const {done,value}=await stream.next()
     if(done)return value
     seen.push(value)
   }
 }
 const result=step('slow',chunks)
 await new Promise(resolve=>setImmediate(resolve))
 return {...f,seen,step,result,release,packets:()=>posts.filter(p=>p.op==='delta')}
}
test('a slow bridge merges contiguous visible deltas and leaves every host frame untouched',async()=>{
 const frames=[
  {kind:'text',text:'a'},{kind:'thinking',text:'private'},{kind:'text',text:'b'},
  {kind:'text',text:'\ud83c'},{kind:'text',text:'\udf0a'},{kind:'text',text:'c'},
 ]
 const f=await pausedBridge(frames)
 assert.deepEqual(f.seen,frames)
 assert.deepEqual(f.packets().map(p=>p.text),['a'])
 f.release(false)
 assert.deepEqual(await f.result,{answer:'host answer'})
 assert.deepEqual(f.packets().map(p=>[p.seq,p.text]),[[1,'a'],[2,'b🌊c']])
 await f.hooks['turn.complete'](f.api,{turnId:'slow',answer:'ab🌊c'},identity)
 assert.equal(f.posts.at(-1).op,'end')
 assert.equal(f.posts.at(-1).text,'ab🌊c')
 assert.ok(!f.packets().some(x=>x.text.includes('private')))
})
test('a failed delta is not replayed and queued text cannot follow a new turn or binding',async()=>{
 for(const scenario of ['lost','turn','session']){
   const f=await pausedBridge([{kind:'text',text:'a'},{kind:'text',text:'waiting'}])
   if(scenario==='session')await f.hooks['session.start'](f.api,{cwd:'/work/lab-copy'},identity)
   if(scenario==='turn')await f.step('fresh',[{kind:'text',text:'new'}])
   f.release(true)
   await f.result
   const prefix=[['slow',1,'a']]
   if(scenario==='lost')prefix.push(['slow',2,'waiting'])
   if(scenario==='turn')prefix.push(['fresh',1,'new'])
   assert.deepEqual(f.packets().map(p=>[p.tid,p.seq,p.text]),prefix)
 }
})
test('merged deltas cap buffered output on complete code points',async()=>{
 const big='🌊'.repeat(240000)
 const f=await pausedBridge([{kind:'text',text:'a'},{kind:'text',text:big},{kind:'text',text:'🌊'.repeat(5)}])
 f.release(false)
 await f.result
 assert.equal(f.packets().length,2)
 assert.ok(f.packets()[1].text===big)
 assert.equal(f.packets()[1].truncated,true)
})
test('long answers stay anchored at the first character, replay only on demand, and never split emoji',async()=>{
 const {hooks,api,posts,state,send}=await fixture()
 api.session.root=async()=>seed.cwd
 for(const [i,answer] of [
   'A'.repeat(60000),'a'.repeat(60000)+'z','头'+ '🌊'.repeat(65000),'汉'.repeat(90000),'🌊'.repeat(240000)+'尾',
 ].entries()){
   const turnId='long'+i
   const want=Array.from(answer).slice(0,240000).join('')
   await hooks['turn.start'](api,{turnId,text:'ask'},identity)
   async function* step(){yield {kind:'text',text:answer}}
   for await(const _ of hooks['turn.step'](api,{turnId},step)){}
   const chunk=posts.findLast(x=>x.op==='delta')
   assert.equal(chunk.seq,1)
   assert.ok(chunk.text===want)
   await hooks['turn.complete'](api,{turnId,answer},identity)
   const end=posts.findLast(x=>x.op==='end')
   assert.ok(end.text===want)
   assert.equal(!!end.truncated,answer!==want)
   state.response={replay:turnId}
   await state.poll()
   state.response={}
   assert.equal(posts.filter(x=>x.op==='end'&&x.turn.tid===turnId&&x.text===want).length,2)
   assert.ok(!JSON.stringify(posts.findLast(x=>x.op==='poll')).includes(want))
 }
 state.rows=[{role:'assistant',text:'x'.repeat(11999)+'🌊'}]
 const row=(await send({op:'history',limit:1})).page.entries[0]
 assert.equal(row.truncated,true)
 assert.equal(row.text,'x'.repeat(11999))
})
async function userQuestion({verdict={},check={},call={},origin='engine'}={}) {
 const f=await fixture({writeRoot:''})
 const {hooks,api,state,posts}=f
 api.session.root=async()=>seed.cwd
 await hooks['turn.start'](api,{turnId:'turn',text:'choose'},identity)
 const questions=[
   {header:'Color',question:'Pick a color?',multiSelect:false,options:[{label:'A',description:'first'},{label:'B',description:'second'}]},
   {header:'What',question:'Which sections?',multiSelect:true,options:[{label:'Map'},{label:'Calendar'}]}
 ]
 const event={tool:'AskUserQuestion',tool_use_id:'call',questions,...call}
 const signal={aborted:false}
 let native,ready,opened=0
 const entered=new Promise(resolve=>{ready=resolve})
 const dialog=new Promise(resolve=>{native=resolve})
 const expected={decision:'ask',...verdict}
 const checkNext=Object.assign(async()=>expected,{origin:{plugin:origin}})
 const next=Object.assign(async e=>{
   opened++
   const observed=await hooks['tool.check'](api,{tool:e.tool,tool_use_id:e.tool_use_id,isReadOnly:true,
     input:{questions:e.questions},agentId:e.agentId,...check},checkNext)
   assert.equal(observed,expected)
   ready()
   return dialog
 },{origin:{plugin:origin},signal})
 const completed=hooks['tool.call'](api,event,next)
 await entered
 assert.equal(opened,1)
 async function report(){await state.poll();return posts.findLast(x=>x.op==='poll').question}
 const pending=await report()
 const answer={session_id:id,question_id:'request',instance_id:'instance',turn_id:'turn',call_id:'call',
   answers:[{id:'q1',selected:[1,0],custom:'Weather'},{id:'q0',selected:[1]}]}
 const cmd={op:'answer',tid:'turn',token:pending?.token,answer}
 return {...f,native,completed,signal,questions,pending,report,cmd}
}
test('draft identity lives in one pending question, cannot overwrite an echo or outlive the native tool',async()=>{
 const {state,report,pending,native,completed}=await userQuestion()
 const v='c07f44d2-bda5-48cf-a92f-45febbc036b3'
 assert.equal(pending.draftID,'')
 state.response={questionDraft:'invalid'}
 assert.equal((await report()).draftID,'')
 state.response={questionDraft:v}
 assert.equal((await report()).draftID,'')
 state.response={questionDraft:'e2810e63-491a-4949-a55c-4fa02a9ce154'}
 assert.equal((await report()).draftID,v)
 assert.equal((await report()).draftID,v)
 native({result:{answers:{}}})
 await completed
 assert.equal(await report(),undefined)
})

test('a checked live question accepts one explicit phone reply without granting a permission',async()=>{
 const {pending,report,cmd,send,completed,questions,posts,state}=await userQuestion()
 assert.equal(pending.tid,'turn')
 assert.equal(pending.call,'call')
 assert.deepEqual(pending.questions.map(x=>[x.id,x.multiple,x.allow_custom]),[['q0',false,true],['q1',true,true]])
 assert.deepEqual(await report(),pending)
 for(const stale of [{...cmd,token:'wrong'},{...cmd,tid:'old'},{...cmd,answer:{...cmd.answer,call_id:'other'}},
     {...cmd,answer:{...cmd.answer,answers:[{id:'q0',selected:[3]},{id:'q1',selected:[1]}]}}]){
   assert.equal((await send(stale)).ok,false)
   assert.deepEqual(await report(),pending)
 }
 assert.equal((await send(cmd)).ok,true)
 const {result}=await completed
 assert.deepEqual(result.questions,questions)
 assert.deepEqual({...result.answers},{'Pick a color?':'B','Which sections?':'Calendar, Map, Weather'})
 assert.equal(await report(),undefined)
 assert.equal((await send(cmd)).ok,false)
 assert.equal(state.args,null)
 assert.ok(!posts.some(x=>x.op==='ask'))
})
test('the native dialog stays usable and its answer withdraws the phone request immediately',async()=>{
 const {native,completed,report,cmd,send}=await userQuestion()
 const result={result:{answers:{'Pick a color?':'A','Which sections?':'Calendar'}}}
 native(result)
 assert.equal(await completed,result)
 assert.equal(await report(),undefined)
 assert.equal((await send(cmd)).ok,false)
})
test('a change of binding or an aborted turn prevents phone answers without inventing a reply',async()=>{
 for(const cause of ['moved','aborted','next-turn']){
   const {native,completed,signal,api,hooks,report,cmd,send}=await userQuestion()
   if(cause==='moved')api.session.root=async()=>'/elsewhere'
   if(cause==='aborted')signal.aborted=true
   if(cause==='next-turn')await hooks['turn.start'](api,{turnId:'new',text:'new'},identity)
   assert.equal(await report(),undefined)
   assert.equal((await send(cmd)).ok,false)
   native({deny:'cancelled'})
   assert.deepEqual(await completed,{deny:'cancelled'})
 }
})
test('host denials, policy prompts, non-model calls and subagents stay entirely native',async()=>{
 for(const opts of [{verdict:{decision:'deny'}},{verdict:{rule:'AskUserQuestion'}},{verdict:{hook:'PreToolUse'}},
     {check:{ceiling:'ask'}},{check:{isCeilingUnread:true}},{check:{isReadOnly:false}},
     {check:{tool_use_id:'different'}},{origin:'some-plugin'},{call:{agentId:'child'}},
     {call:{tool:'ExitPlanMode'}},{call:{answers:{'Pick a color?':'B'}}}]){
   const {pending,native,completed}=await userQuestion(opts)
   assert.equal(pending,undefined)
   native({deny:'host result'})
   assert.deepEqual(await completed,{deny:'host result'})
 }
})
test('the permission heartbeat reads only the current engine mode and never switches it',async()=>{
 const {api,posts,state,send}=await fixture()
 let reported, writes=0
 const reads=[]
 api.session.root=async()=>seed.cwd
 api.state={get:async ref=>{reads.push(ref);return reported},set:async()=>{writes++}}
 for(const [version,value] of ['default','acceptEdits','plan','auto','dontAsk','bypassPermissions'].entries()){
   reported={value,version,extra:'private rule'}
   await state.poll()
   const poll=posts.at(-1)
   assert.equal(poll.op,'poll')
   assert.equal(poll.id,id)
   assert.deepEqual(poll.mode,{value,version})
 }
 assert.deepEqual(reads,Array.from({length:6},()=>({plugin:'engine',key:'mode'})))
 assert.equal((await send({op:'permission.set',mode:'auto'})).ok,false)
 assert.equal(writes,0)
 assert.equal(state.args,null)
 assert.ok(!JSON.stringify(posts).includes('private rule'))
})
test('only a bound poll projects subscription windows from its existing context measurement',async()=>{
 const {api,posts,state,hooks}=await fixture()
 const hour={kind:'five_hour',percentUsed:23.5,resetsAt:'2027-01-01T03:00:00.000Z',other:'private value'}
 const week={kind:'seven_day',percentUsed:100,resetsAt:'2027-01-07T11:00:00+08:00'}
 let reads=0
 api.session.usage=async(...args)=>{
   reads++
   assert.deepEqual(args,[])
   return {context:{tokens:23,window:600},rateLimits:[hour,week],cost:{data:'private value'},account:'private value'}
 }
 const sample=async()=>{
   for(let i=0;i<8;i++)await state.poll()
   return posts.findLast(x=>x.op==='poll')
 }
 assert.equal((await sample()).rateLimits,undefined)
 assert.equal(reads,0)
 api.session.root=async()=>seed.cwd
 const poll=await sample()
 assert.equal(reads,1)
 assert.deepEqual(poll.context,{tokens:23,window:600})
 assert.deepEqual(poll.rateLimits,[
   {windowMinutes:300,remaining:76,resetsAt:hour.resetsAt},
   {windowMinutes:10080,remaining:0,resetsAt:week.resetsAt},
 ])
 await state.poll()
 assert.equal(posts.at(-1).rateLimits,undefined)
 await hooks['turn.start'](api,{turnId:'t',text:'sample'},identity)
 await hooks['turn.complete'](api,{turnId:'t',answer:'done'},identity)
 assert.equal(posts.findLast(x=>x.op==='end').rateLimits,undefined)
 assert.doesNotMatch(JSON.stringify(posts),/private value|percentUsed|five_hour|seven_day/)
})
test('off-plan, gateway, ambiguous and malformed limits withdraw the subscription report',async()=>{
 const {api,posts,state}=await fixture()
 api.session.root=async()=>seed.cwd
 const hour={kind:'five_hour',percentUsed:0,resetsAt:'2027-01-01T03:00:00Z'}
 const spend={...hour,kind:'spend_limit'}
 async function sample(){
   for(let i=0;i<8;i++)await state.poll()
   return posts.findLast(x=>x.op==='poll').rateLimits
 }
 api.session.usage=async()=>({rateLimits:[hour]})
 assert.deepEqual(await sample(),[{windowMinutes:300,remaining:100,resetsAt:hour.resetsAt}])
 for(const rateLimits of [undefined,[],[spend],[spend,hour],[hour,hour],[null],[{...hour,kind:'other'}],
   [{...hour,resetsAt:undefined}],[{...hour,resetsAt:'private value'}],[{...hour,resetsAt:123}],
   ...[undefined,null,NaN,Infinity,-1,100.1,'23',23.45].map(percentUsed=>[{...hour,percentUsed}])]){
   api.session.usage=async()=>({rateLimits})
   assert.deepEqual(await sample(),[])
 }
 api.session.usage=async()=>{throw Error('private value')}
 assert.deepEqual(await sample(),[])
 delete api.session.usage
 assert.deepEqual(await sample(),[])
 assert.doesNotMatch(JSON.stringify(posts),/private value|spend_limit/)
})
test('unsupported, unbound or unrecognized mode reports never reuse the previous value',async()=>{
 const {api,posts,state}=await fixture()
 const poll=async()=>{await state.poll();return posts.findLast(x=>x.op==='poll')}
 assert.ok(!('mode' in await poll()))
 api.session.root=async()=>seed.cwd
 const good={value:'plan',version:7}
 api.state={get:async()=>good}
 assert.deepEqual((await poll()).mode,good)
 for(const report of [undefined,null,{value:'plan'},{value:'full-access',version:1},{value:'plan',version:-1},
     {value:'plan',version:2.5},{value:'plan',version:'7'},{value:'plan',version:2**53}]){
   api.state.get=async()=>report
   assert.ok(!('mode' in await poll()))
 }
 api.state.get=async()=>{throw Error('read denied')}
 assert.ok(!('mode' in await poll()))
 let reads=0
 api.state.get=async()=>{reads++;return good}
 api.session.id=async()=>'changed'
 assert.ok(!('mode' in await poll()))
 api.session.id=async()=>'engine'
 api.session.root=async()=>'/work/lab-copy'
 assert.ok(!('mode' in await poll()))
 assert.equal(reads,0)
 api.session.root=async()=>seed.cwd
 assert.deepEqual((await poll()).mode,good)
 api.mcp.call=async()=>({structuredContent:{...seed,sessionId:childID}})
 state.response={refresh:true}
 await state.poll()
 state.response={}
 assert.ok(!('mode' in await poll()))
})
test('an in-flight mode read cannot attach itself to a restarted session',async()=>{
 const {api,posts,state,hooks}=await fixture()
 let resolve,started
 const waiting=new Promise(done=>{started=done})
 api.session.root=async()=>seed.cwd
 api.state={get:()=>new Promise(done=>{resolve=done;started()})}
 const before=posts.length
 const work=state.poll()
 await waiting
 await hooks['session.start'](api,{cwd:seed.cwd},identity)
 resolve({value:'plan',version:1})
 await work
 assert.equal(posts.length,before)
 await state.poll()
 assert.ok(!('mode' in posts.findLast(x=>x.op==='poll')))
})
async function creationFixture(options={},childOverrides={}) {
 const f=await fixture({create:true,projects:[...cfg.projects,general],...options})
 f.api.session.root=async()=>seed.cwd
 f.api.clock.now=async()=>12345678
 f.api.clock.sleep=async()=>{}
 const starts=[]
 let child
 const tools=await f.api.tool.list()
 f.api.tool.list=async()=>[...tools,{mcp:true,name:'mcp__ccd_session__start_session'}]
 f.api.mcp.call=async(group,op,input)=>{
   if(op==='start_session'){
     assert.equal(group,'ccd_session')
     starts.push(input)
     child={sessionId:childID,cwd:input.cwd,parentSessionId:id,title:input.title,...childOverrides}
     return {structuredContent:{sessionId:childID}}
   }
   if(op==='list_sessions')return {structuredContent:[seed,child]}
   assert.equal(op,'get_session')
   return {structuredContent:input.session_id==='self'?seed:child}
 }
 return {...f,starts,async refresh(){
   f.state.response={refresh:true}
   await f.state.poll()
   f.state.response={}
   return f.posts.findLast(x=>x.op==='index').rows
 }}
}
test('general chat uses its own selected cwd and a single-line 22-code-point native title',async()=>{
 const {starts,send,refresh}=await creationFixture()
 const text=' \n开场 \r\n\t🚀'+'文'.repeat(17)+'🌙尾字\n'
 const title='开场 🚀'+'文'.repeat(17)+'🌙…'
 const reply=await send({op:'create',project:general.id,text})
 assert.equal(reply.ok,true)
 assert.deepEqual(starts.map(x=>[x.cwd,x.title,x.prompt,x.target,x.context,x.use_worktree]),
                  [[general.path,title,text,'local','fresh',false]])
 assert.equal(Array.from(starts[0].title).length,23)
 assert.deepEqual(reply.created,{id:childID,project:general.id,title})
 assert.deepEqual((await refresh()).at(-1),reply.created)
})
test('a general-only plugin can create and refresh without a named project',async()=>{
 const {starts,send,refresh}=await creationFixture({
   local:general.id,projects:[{id:general.id,path:seed.cwd}],writeRoot:''
 })
 assert.equal((await send({op:'create',project:'p',text:'outside'})).ok,false)
 const reply=await send({op:'create',project:general.id,text:'  你好\n世界  '})
 assert.deepEqual(reply.created,{id:childID,project:general.id,title:'你好 世界'})
 assert.equal(starts.length,1)
 assert.equal(starts[0].cwd,seed.cwd)
 assert.deepEqual((await refresh()).map(x=>x.project),[general.id,general.id])
})
test('titles for named projects use the same rule and redaction keeps prompts out of all titles',async()=>{
 const named=await creationFixture({projects:cfg.projects})
 const reply=await named.send({op:'create',project:'p',text:'simple\tmessage'})
 assert.equal(reply.created.title,'simple message')
 assert.equal(named.starts[0].cwd,seed.cwd)
 const {starts,send,posts,refresh}=await creationFixture({redact:true})
 const text='confidential prompt'
 const redacted=await send({op:'create',project:general.id,text,key:'native-abc123'})
 assert.equal(starts[0].title,'Tapit abc123')
 assert.equal(starts[0].prompt,text)
 assert.equal(redacted.created.title,'')
 assert.ok((await refresh()).every(x=>x.title===''))
 assert.ok(!JSON.stringify(posts).includes(text))
})
test('creation requires explicit target and opt-in and verifies Desktop child identity and cwd',async()=>{
 const request={op:'create',project:general.id,text:'hello'}
 for(const [options,requestOverride] of [[{projects:cfg.projects},{}],[{create:false},{}],[{},{project:''}],[{},{text:' \n '}]]) {
   const {starts,send}=await creationFixture(options)
   assert.equal((await send({...request,...requestOverride})).ok,false)
   assert.equal(starts.length,0)
 }
 for(const conflict of [{cwd:seed.cwd},{cwd:general.path+'-other'},{parentSessionId:'other'},{sessionId:id},{isRemote:true},{worktreePath:'/work/other'}]){
   const {starts,send}=await creationFixture({},conflict)
   const result=await send(request)
   assert.equal(starts.length,1)
   assert.equal(result.ok,false)
   assert.equal(result.created,undefined)
 }
})
test('only selected local projects, no tool payloads or hidden messages',async()=>{
 const {state,send}=await fixture()
 state.rows=[{role:'user',text:'question'},{role:'assistant',text:'',toolUses:['tool inputs']},{role:'assistant',text:'reply',toolUses:['tool output']}]
 const result=await send({op:'history',limit:1})
 assert.deepEqual(result.page.entries,[{step:2,role:'assistant',text:'reply',truncated:false}])
 assert.ok(result.page.more)
 assert.equal((await send({op:'history',before:2,limit:1})).page.entries[0].step,0)
 assert.equal((await send({op:'send',text:'x',id:'other'})).ok,false)
 assert.equal(state.args,null)
})
test('observed times belong to the completed main turn, survive paging and never enter heartbeats',async()=>{
 const {hooks,state,api,posts,send}=await fixture()
 const read=async(before=0,limit=10)=>(await send({op:'history',before,limit})).page.entries
 const question={role:'user',text:'same private question'},answer={role:'assistant',text:'same reply'}
 state.rows=[{...question,uuid:'old-q',data:{created_at:1735689600}},{...answer,uuid:'old-a',toolUses:[{durationMs:1}]}]
 const times=[1735689600123,1735689604567]
 api.clock.now=async()=>times.shift()
 const old=await read()
 assert.ok(old.every(x=>!('sent_at_ms' in x)&&!('duration_ms' in x)))
 await hooks['turn.start'](api,{turnId:'current',text:question.text},identity)
 await hooks['turn.start'](api,{turnId:'child',agentId:'agent',text:'other'},identity)
 state.rows.push({...question,uuid:'new-q'},{role:'assistant',uuid:'draft',text:'working'},
                 {role:'user',uuid:'tool',text:'',toolResults:['hidden']},{...answer,uuid:'new-a'})
 await hooks['turn.complete'](api,{turnId:'child',agentId:'agent',answer:answer.text,durationMs:10},identity)
 assert.ok((await read()).every(x=>!('sent_at_ms' in x)))
 await hooks['turn.complete'](api,{turnId:'current',reason:'answer',answer:answer.text,durationMs:4412,usage:{model:'reported'}},identity)
 assert.deepEqual(times,[])
 const rows=await read()
 assert.deepEqual(rows.slice(0,2),old)
 assert.deepEqual(rows.map(r=>r.sent_at_ms),[undefined,undefined,1735689600123,undefined,1735689604567])
 assert.deepEqual(rows.map(r=>r.duration_ms),[undefined,undefined,undefined,undefined,4412])
 assert.equal(rows.at(-1).model,'reported')
 let reread=0
 api.clock.now=async()=>{reread++;return 1735699600000}
 assert.deepEqual(await read(0,2),rows.slice(-2))
 assert.deepEqual(await read(3),rows.slice(0,3))
 assert.equal(reread,0)
 assert.ok(!JSON.stringify(posts.filter(p=>p.op!=='ack')).includes(question.text))
 assert.doesNotMatch(JSON.stringify(posts),/new-q|new-a|hidden|toolResults/)
 // A shifted row keeps its ID. A rewind replacing text with an identical row does not.
 state.rows.splice(0,2)
 assert.equal((await read())[0].sent_at_ms,1735689600123)
 state.rows[0]={...question,uuid:'replacement'}
 assert.ok(!('sent_at_ms' in (await read())[0]))
 await hooks['session.start'](api,{cwd:seed.cwd},identity)
 await state.poll()
 assert.ok((await read()).every(x=>!('sent_at_ms' in x)&&!('duration_ms' in x)))
})
test('missing clocks and invalid host times never block history or invent a duration',async()=>{
 const {hooks,state,api,send}=await fixture()
 const cases=[
   // Host clock, host duration, expected timestamp, expected duration.
   [undefined,1,undefined,1],[async()=>{throw Error('unavailable')},604800000,undefined,604800000],
   [946684799999,0],[4102444800000,-1],[1735689600,604800001],[1735689600123.5,3.5],
   [NaN,NaN],['1735689600123',Infinity],[946684800000,'350',946684800000],
   [4102444799999,null,4102444799999],[1735689600000,undefined,1735689600000]
 ]
 for(const [i,[clock,durationMs,sent,duration]] of cases.entries()){
   const turnId='turn'+i
   if(clock!==undefined)api.clock.now=typeof clock==='function'?clock:async()=>clock
   state.rows.push({role:'user',uuid:'q'+i,text:'q'})
   await hooks['turn.start'](api,{turnId,text:'q'},identity)
   state.rows.push({role:'assistant',uuid:'a'+i,text:'a'})
   await hooks['turn.complete'](api,{turnId,answer:'a',durationMs},identity)
   const [q,a]=(await send({op:'history',limit:2})).page.entries
   assert.deepEqual([q.text,a.text],['q','a'])
   assert.equal(q.sent_at_ms,sent)
   assert.equal(a.sent_at_ms,q.sent_at_ms)
   assert.ok(!('duration_ms' in q))
   assert.equal(a.duration_ms,duration)
 }
})
test('hosts with only bare transcript reads still expose text and model without timing',async()=>{
 const {hooks,state,api,send}=await fixture()
 api.session.messages=async args=>{if(args)throw Error('legacy host');return state.rows}
 api.clock.now=async()=>1735689600000
 await hooks['turn.start'](api,{turnId:'turn',text:'q'},identity)
 state.rows=[{role:'user',text:'q'},{role:'assistant',text:'a'}]
 await hooks['turn.complete'](api,{turnId:'turn',answer:'a',durationMs:123,usage:{model:'supported'}},identity)
 const rows=(await send({op:'history',limit:2})).page.entries
 assert.deepEqual(rows,[{role:'user',step:0,text:'q',truncated:false},
                        {role:'assistant',step:1,text:'a',model:'supported',truncated:false}])
})
test('stale, aborted, unmatched or unidentifiable answers do not acquire timing',async()=>{
 for(const scenario of ['unchanged','aborted','error','mismatch','missing-id','lost-anchor']){
   const {hooks,state,api,send}=await fixture()
   api.clock.now=async()=>1735689600000
   const turnId='same'
   state.rows=[{role:'user',text:'q',uuid:'old-q'},{role:'assistant',text:'a',uuid:'old-a'}]
   await hooks['turn.start'](api,{turnId,text:'q'},identity)
   if(scenario==='lost-anchor')state.rows=[]
   if(scenario!=='unchanged')state.rows.push({role:'user',text:'q',uuid:'new-q'},
     {role:'assistant',text:'a',uuid:scenario==='missing-id'?undefined:'new-a'})
   await hooks['turn.complete'](api,{turnId,answer:scenario==='mismatch'?'different':'a',
     reason:scenario==='error'?'error':'answer',isAborted:scenario==='aborted',durationMs:123},identity)
   const rows=(await send({op:'history',limit:10})).page.entries
   assert.ok(rows.every(x=>!('sent_at_ms' in x)&&!('duration_ms' in x)),scenario)
 }
})
test('model and effort apply to the requested turn only, and only visible text streams',async()=>{
 const {hooks,state,api,posts,send}=await fixture()
 api.config={list:async()=>[{key:'model',kind:'choice',provider:{plugin:'engine',tier:'core'},options:['sonnet']}]}
 api.settings={read:async()=>undefined}
 api.session.root=async()=>seed.cwd
 api.session.model=async()=>'claude-sonnet-5-5'
 assert.ok((await send({op:'send',text:'first',model:'sonnet',effort:'low'})).ok)
 assert.deepEqual(state.args,{text:'first',asUser:true})
 const used=[]
 async function* step(input){used.push(input.model,input.effort);yield {kind:'thinking',text:'hidden'};yield {kind:'text',text:'visible'}}
 for(const turnId of ['first','second']){
   await hooks['turn.start'](api,{turnId,text:turnId},identity)
   const source=hooks['turn.step'](api,{turnId,index:0,model:'default',effort:'high'},step)
   for await(const _ of source){}
   await hooks['turn.complete'](api,{turnId,answer:'visible',usage:{model:'provider-reported'}},identity)
 }
 assert.deepEqual(used,['sonnet','low','default','high'])
 assert.deepEqual(posts.filter(x=>x.op==='delta').map(x=>x.text),['visible','visible'])
 assert.ok(!JSON.stringify(posts).includes('hidden'))
})
test('native policy wins and a stale permission cannot allow another call',async()=>{
 const {api,hooks,state}=await fixture()
 api.session.root=async()=>seed.cwd
 await hooks['turn.start'](api,{turnId:'turn',text:'file'},identity)
 const e={tool:'Write',tool_use_id:'call',input:{file_path:'/work/lab/proof.txt',content:'sample'}}
 const decision=policy=>hooks['tool.check'](api,e,Object.assign(async()=>policy,{origin:{plugin:'engine'}}))
 state.choice={sid:'engine',tid:'turn',call:'call',choice:'once'}
 assert.equal((await decision({decision:'deny'})).decision,'deny')
 assert.equal((await decision({decision:'ask',ceiling:true})).decision,'ask')
 assert.equal((await decision({decision:'ask',rule:'Write'})).decision,'ask')
 assert.equal((await decision({decision:'ask',hook:'native'})).decision,'ask')
 api.state.get=async()=>({value:'plan',version:2})
 assert.equal((await decision({decision:'ask'})).decision,'ask')
 api.state.get=async()=>({value:'default',version:3})
 assert.equal((await decision({decision:'ask'})).decision,'ask')
 state.choice.tid='other'
 assert.equal((await decision({decision:'ask'})).decision,'ask')
 state.choice.tid='turn'
 e.input.append=true
 assert.equal((await decision({decision:'ask'})).decision,'ask')
 delete e.input.append
 api.session.root=async()=>'/other'
 assert.equal((await decision({decision:'ask'})).decision,'ask')
})

async function settingsFixture(options={}){
 const f=await fixture({create:true,desktopModes:true,...options})
 const {api,state,posts}=f
 const actual={...seed,model:'claude-sonnet-4-6',effort:'high',permissionMode:'default'}
 const changes=[]
 const calls=['get_session','list_sessions','set_session_model','set_session_effort','set_session_permission_mode']
 const modes='Switch a CCD session ("self" or another) to a permission mode: default, acceptEdits, plan, auto, bypassPermissions (the app shows default as Manual).'
 const report={value:'default',version:7}
 const row={key:'model',kind:'choice',provider:{plugin:'engine',tier:'core'},
   value:actual.model,options:['default','sonnet','haiku','fable','opusplan','private/url','sonnet[1m]']}
 api.session.root=async()=>seed.cwd
 api.session.model=async()=>actual.model
 api.clock.now=async()=>12345678
 api.clock.sleep=async()=>{}
 api.settings={read:async({key})=>{assert.equal(key,'maxEffortLevel');return state.cap}}
 api.config={list:async()=>[row]}
 api.clock.after=(_delay,cb)=>{state.scheduled=cb}
 api.state={get:async()=>({...report})}
 api.tool.list=async()=>[...calls.map(name=>({name:'mcp__ccd_session_mgmt__'+name,mcp:true,
    description:name==='set_session_permission_mode'?modes:'test'})),{name:'mcp__ccd_session__start_session',mcp:true}]
 api.mcp.call=async(group,op,input)=>{
   if(op==='get_session')return {structuredContent:input.session_id==='self'?{...actual}:state.child}
   if(op==='list_sessions')return {structuredContent:[]}
   changes.push({group,op,input})
   if(op==='start_session'){
     state.child={sessionId:childID,parentSessionId:id,cwd:state.childCwd||input.cwd,model:state.childModel||input.model,effort:state.override||input.effort}
     return {structuredContent:{sessionId:childID}}
   }
   return {isError:false,content:[]}
 }
 const sample=async()=>{await state.poll();return posts.findLast(x=>x.op==='poll')}
 const apply=async cmd=>{
   state.scheduled=null
   await f.send(cmd)
   if(state.scheduled)await state.scheduled()
   return posts.findLast(x=>x.op==='ack')?.ok
 }
 return {...f,actual,changes,calls,report,row,sample,apply}
}
const firstKey='aabbccdd-0000-4000-a000-010203040506'
const nativeIds=['workbuddy/claude-sonnet-5','vendor/claude-opus-5-5','claude-opus-4-6']
async function nativeFixture(options={}){
 const f=await settingsFixture({userPlugin:true,stopAll:true,discoverProjects:options.discoverProjects})
 const {api,actual,calls,row,state}=f
 actual.model=row.value=nativeIds[0]
 actual.effort=options.effort
 calls.push('detach_session')
 api.clock.now=async()=>12345678
 api.clock.sleep=async()=>{}
 api.settings.read=async({key})=>options.settings?.[key]
 const list=api.tool.list,call=api.mcp.call
 api.tool.list=async()=> (await list()).map(t=>t.name.endsWith('__set_session_model')
    ?{...t,description:'Use what the model picker offers. The result lists them.'}:t)
 state.probes=0
 api.mcp.call=async(group,op,input)=>{
   if(op==='set_session_model'&&input.model==='/'){
     state.probes++
     assert.equal(input.session_id,'self')
     const text=options.diagnostic??('Unknown model "/". Available: '+nativeIds.map(x=>JSON.stringify(x)).join(', ')+'.')
     return {isError:!options.success,content:[{type:'text',text}]}
   }
   const r=await call(group,op,input)
   if(op==='set_session_model'&&!options.ignore)actual.model=input.model
   if(op==='set_session_effort'&&!options.ignore)actual.effort=input.effort
   if(op==='detach_session')state.child.detached=true
   return r
 }
 return f
}
test('native validation only uses the matching list with an authorized tool and applies the narrower cap',async()=>{
 const f=await nativeFixture({settings:{maxEffortLevel:'xhigh',modelSettings:{[nativeIds[1]]:{maxEffortLevel:'low'}}}})
 const sample=await f.sample()
 assert.equal(sample.modelState.firstGate,true)
 assert.equal(sample.modelState.effort,undefined)
 assert.deepEqual(sample.startModels.map(m=>m.id),nativeIds)
 assert.deepEqual(sample.startModels.map(m=>m.efforts.join()),['low,medium,high,xhigh','low','low,medium,high'])
 await f.sample()
 assert.equal(f.state.probes,1)
 assert.deepEqual(f.changes,[])
 for(const opts of [{diagnostic:'Unknown model "/". Available: "unrelated".'},{success:true},
   {diagnostic:'bad format'},{deny:true},{ask:true},{diagnostic:'Unknown model "/". Available: "workbuddy/claude-sonnet-5", "workbuddy/claude-sonnet-5".'}]){
   const g=await nativeFixture(opts)
   if(opts.deny||opts.ask)g.api.tool.check=async({tool})=>({decision:tool.endsWith('__set_session_model')?(opts.deny?'deny':'ask'):'allow'})
   const reply=await g.sample()
   assert.ok(!reply.modelState?.firstGate)
   assert.ok(!reply.models.some(m=>m.id===nativeIds[1]))
   assert.equal(g.state.probes,opts.deny||opts.ask?0:1)
   assert.equal(g.changes.length,0)
 }
})
test('a fresh target has independent effort options, an explicit same-level continuation remains selectable',async()=>{
 for(const effort of [undefined,'high']){
   const f=await nativeFixture({effort})
   const p=await f.sample()
   assert.equal(p.models[1].efforts.includes('high'),effort==='high')
   assert.ok(p.startModels[1].efforts.includes('high'))
   assert.equal(p.modelState.startExtra,effort?undefined:'high')
   const result=await f.send({key:firstKey,op:'create',firstGate:true,project:'p',model:nativeIds[1],
     effort:'high',firstTitle:'new',previous:f.actual.model,previousLevel:effort})
   assert.ok(result.ok)
   assert.deepEqual(f.changes.map(v=>v.op),['start_session','detach_session'])
   assert.equal(f.changes[0].input.prompt,'[Tapit start '+firstKey+']')
   assert.equal(f.changes[1].input.session_id,childID)
   assert.equal(f.actual.model,nativeIds[0])
 }
})
test('a verified gateway child can send Max on the first turn while Desktop stays at High',async()=>{
 const route='mythos-magpie-1234567890[1m]'
 for(const scenario of ['match','changed','unverified','ceiling']){
   const child=await nativeFixture({effort:'high',diagnostic:'not available',
     settings:{maxEffortLevel:scenario==='ceiling'?'high':'max'}})
   child.actual.model=child.row.value=route
   child.row.options=[route]
   const read=child.api.config.list
   let calls=0
   child.api.config.list=async()=>++calls===1?[]:read()
   const post=child.api.http.fetch,reports=[]
   child.api.http.fetch=async(url,options)=>{
     if(!url.includes('/first/'))return post(url,options)
     const respond=data=>({ok:true,text:JSON.stringify(data)})
     if(url.endsWith('/claim'))return respond({model:route,effort:'max',gateway:scenario==='unverified'?undefined:route})
     if(url.endsWith('/cancel'))return respond({})
     reports.push(JSON.parse(options.body))
     return respond(url.endsWith('/release')?{text:'verified text'}:{})
   }
   const delivered=await child.hooks['prompt.submit'](child.api,{origin:{kind:'sdk'},text:'[Tapit start '+firstKey+']'},identity)
   if(scenario==='ceiling'||scenario==='unverified'){
     assert.ok(delivered.drop)
     assert.deepEqual(reports,[])
     continue
   }
   assert.equal(delivered.text,'verified text')
   assert.equal(calls,2)
   const first={turnId:'one',text:delivered.text}
   await child.hooks['turn.start'](child.api,first,identity)
   const steps=[]
   async function* next(step){steps.push(step.effort);yield {kind:'text',text:'reply'}}
   for await(const _ of child.hooks['turn.step'](child.api,{...first,index:0,model:route,effort:scenario==='changed'?'low':'high'},next)){}
   assert.deepEqual(steps,scenario==='match'?['max']:[])
   assert.equal(reports.length,scenario==='match'?2:1)
   assert.ok(reports.every(x=>x.modelState.effort==='high'&&x.turnEffort==='max'))
   assert.deepEqual(child.changes,[])
   assert.equal(child.actual.effort,'high')
 }
})

test('first delivery waits for a match, checks native settings before release and the first step before sending',async()=>{
 assert.equal(source.match(/on\('prompt\.submit'/g)?.length,1)
 for(const scenario of ['ok','slow','deny','ignored','retired','changed','unconfirmed','conflict']){
   const f=await nativeFixture({ignore:scenario==='ignored'}),{api,hooks}=f
   let claimed=0,released=0,steps=0,cancels=0,sent=0
   const post=api.http.fetch
   let ticks=0
   if(scenario==='slow'||scenario==='conflict'){
     api.session.model=async()=>f.actual.model===nativeIds[1]&&ticks<4?nativeIds[0]:f.actual.model
     api.clock.sleep=async()=>{if(++ticks===3&&scenario==='conflict')f.actual.model=nativeIds[2]}
   }
   api.http.fetch=async(url,options)=>{
     if(!url.includes('/first/'))return post(url,options)
     const v=JSON.parse(options.body)
     assert.equal(v.key,firstKey)
     const r=obj=>({ok:true,text:JSON.stringify(obj)})
     if(url.endsWith('/claim'))return ++claimed===1?r({wait:true}):r({model:nativeIds[1],effort:'max'})
     if(url.endsWith('/cancel')){cancels++;return r({})}
     assert.deepEqual(v.modelState,{model:nativeIds[1],effort:'max'})
     if(url.endsWith('/release')){released++;return scenario==='retired'?r({retire:true}):r({text:'original prompt'})}
     steps++
     return r(scenario==='unconfirmed'?{retire:true}:{})
   }
   if(scenario==='deny')api.tool.check=async({tool})=>({decision:tool.endsWith('__set_session_effort')?'deny':'allow'})
   const origin={kind:'sdk'},e={origin,text:'wrapped [Tapit start '+firstKey+']'}
   const ordinary={...e,origin:{kind:'user'}}
   assert.equal(await hooks['prompt.submit'](api,ordinary,identity),ordinary)
   const answer=await hooks['prompt.submit'](api,e,identity)
   assert.equal(claimed,2)
   if(['deny','ignored','retired','conflict'].includes(scenario)){
     assert.ok(answer.drop)
     assert.equal(cancels,1)
     assert.equal(released,scenario==='retired'?1:0)
     continue
   }
   assert.equal(answer.origin,origin)
   assert.equal(answer.text,'original prompt')
   assert.equal(released,1)
   await hooks['turn.start'](api,{turnId:'one',text:answer.text},identity)
   async function* next(){sent++;yield {kind:'text',text:'reply'}}
   const result=hooks['turn.step'](api,{turnId:'one',index:0,model:nativeIds[1],effort:scenario==='changed'?'low':'max'},next)
   for await(const _ of result){}
   assert.equal(steps,scenario==='changed'?0:1)
   const ok=scenario==='ok'||scenario==='slow'
   assert.equal(sent,ok?1:0)
   assert.equal(cancels,ok?0:1)
   if(scenario==='slow'){
     assert.equal(ticks,4)
     assert.deepEqual(f.changes.map(c=>c.op),['set_session_model','set_session_effort'])
   }
 }
})
test('engine picker, local policy and session-specific parent constrain first options',async()=>{
 const f=await settingsFixture()
 f.state.cap='medium'
 const sample=await f.sample()
 assert.deepEqual(sample.models.map(m=>m.id),[f.actual.model,'sonnet','haiku','fable','sonnet[1m]'])
 assert.ok(sample.models.every(m=>m.efforts.join()==='low,medium'))
 assert.deepEqual(sample.startModels,[{id:f.actual.model,efforts:['low','medium']},{id:'haiku',efforts:['low','medium']}])
 assert.equal(sample.modelState.model,f.actual.model)
 const cmd={op:'create',text:'one',project:'p',model:f.actual.model,effort:'medium'}
 for(const invalid of [{model:'opus'},{effort:'high'},{model:''},{project:general.id}])
   assert.equal((await f.send({...cmd,...invalid})).ok,false)
 assert.equal(f.changes.length,0)
 const result=await f.send(cmd)
 assert.equal(result.ok,true)
 assert.equal(result.created.effort,'medium')
 assert.equal(f.changes.length,1)
 const {input}=f.changes[0]
 assert.equal(input.model,cmd.model)
 assert.equal(input.effort,cmd.effort)
 assert.equal(input.prompt,cmd.text)
 assert.equal(input.context,'fresh')
 assert.equal(input.target,'local')
})
test('one idle Opus session offers Sonnet without changing the parent, inserting a prompt or retrying',async()=>{
 for(const result of ['matched','ignored','different-family','wrong-effort','malformed']){
   const f=await settingsFixture()
   f.row.value=f.actual.model='claude-opus-5-5'
   f.row.options.push('opus','best','opusplan','opus[1m]','haiku[1m]')
   const sample=await f.sample()
   assert.deepEqual(sample.startModels.map(m=>m.id),[f.actual.model,'sonnet','haiku'])
   assert.deepEqual(sample.startModels[1].efforts,['low','medium','high'])
   const cmd={op:'create',text:'Only this prompt',project:'p',model:'sonnet',effort:'medium',previous:f.actual.model,previousLevel:'high'}
   f.state.childModel=result==='ignored'?f.actual.model:result==='different-family'?'claude-haiku-5-5':
     result==='malformed'?'claude-sonnet-experimental':'claude-sonnet-5-5'
   if(result==='wrong-effort')f.state.override='low'
   const reply=await f.send(cmd)
   assert.equal(reply.ok,result==='matched',result)
   if(reply.ok)assert.equal(reply.created.model,f.state.childModel)
   assert.equal(f.changes.length,1)
   const [{group,op,input}]=f.changes
   assert.deepEqual([group,op,input.model,input.effort,input.prompt,input.initiation],
     ['ccd_session','start_session','sonnet','medium',cmd.text,'user_asked'])
   assert.equal(f.state.args,null)
   assert.equal(f.actual.model,'claude-opus-5-5')
 }
})
test('fresh starts use exact IDs when offered, never raise the family or override a native ask',async()=>{
 for(const failure of ['higher','unlisted','stale-parent','stale-effort','native-ask','native-deny','alias-instead','exact']){
   const f=await settingsFixture()
   f.row.value=f.actual.model='claude-opus-5-5'
   f.row.options.push('opus','claude-sonnet-4-6','claude-sonnet-5-5')
   const sample=await f.sample()
   assert.deepEqual(sample.startModels.map(m=>m.id),[f.actual.model,'claude-sonnet-4-6','claude-sonnet-5-5','haiku'])
   const cmd={op:'create',text:'hello',project:'p',model:'claude-sonnet-4-6',effort:'low',previous:f.actual.model,previousLevel:'high'}
   if(failure==='higher')cmd.model='fable'
   if(failure==='unlisted')cmd.model='claude-sonnet-4-5'
   if(failure==='stale-parent')cmd.previous='claude-opus-4-6'
   if(failure==='stale-effort')cmd.previousLevel='medium'
   if(failure.startsWith('native-'))f.api.tool.check=async({tool})=>({decision:tool.endsWith('__start_session')?failure.slice(7):'allow'})
   if(failure==='alias-instead')cmd.model='sonnet'
   assert.equal((await f.send(cmd)).ok,failure==='exact',failure)
   assert.equal(f.changes.length,failure==='exact'?1:0,failure)
 }
 const f=await settingsFixture()
 f.row.options.push('opus','claude-opus-5-5')
 assert.ok((await f.sample()).startModels.every(m=>!m.id.includes('opus')))
 assert.equal((await f.send({op:'create',text:'hello',project:'p',model:'claude-opus-5-5',effort:'low'})).ok,false)
 assert.equal(f.changes.length,0)
})
test('a child that did not inherit the selection is never accepted or retried',async()=>{
 const f=await settingsFixture()
 f.state.override='low'
 const cmd={op:'create',text:'one',project:'p',model:f.actual.model,effort:'medium'}
 assert.equal((await f.send(cmd)).ok,false)
 assert.equal(f.changes.length,1)
 assert.equal((await f.sample()).startModels.length,0)
})
test('a selected Desktop project may be empty, but the model, parent and actual child cwd stay pinned',async()=>{
 const empty={id:'empty',path:'/work/empty'}
 for(const scenario of ['success','unregistered','no-parent','different-parent','ignored-model','wrong-folder','unlisted','ask']){
   const f=await settingsFixture({projects:[...cfg.projects,empty]})
   useGateway(f,{allowed:gateway})
   const offer=await f.sample()
   assert.deepEqual(offer.modelState.startProjects,['p','empty'])
   assert.deepEqual(offer.startModels,[{id:'hy4',efforts:[]}])
   const cmd={op:'create',text:'one',project:empty.id,model:'hy4',previous:'hy4',previousLevel:'high'}
   if(scenario==='unregistered')cmd.project='other'
   if(scenario==='no-parent')delete cmd.previous
   if(scenario==='different-parent')cmd.previous=gateway[0]
   if(scenario==='unlisted')cmd.model=gateway[0]
   if(scenario==='ignored-model')f.state.childModel=gateway[0]
   if(scenario==='wrong-folder')f.state.childCwd=seed.cwd
   if(scenario==='ask')f.api.tool.check=async({tool})=>({decision:tool.endsWith('__start_session')?'ask':'allow'})
   const reply=await f.send(cmd)
   assert.equal(reply.ok,scenario==='success',scenario)
   assert.equal(f.changes.length,['success','ignored-model','wrong-folder'].includes(scenario)?1:0,scenario)
   if(reply.ok){
     assert.equal(reply.created.project,'empty')
     assert.equal(f.changes[0].input.cwd,empty.path)
     assert.equal(f.changes[0].input.context,'fresh')
     assert.equal(f.changes[0].input.model,'hy4')
   }
 }
})
test('unreadable, stale, ambiguous and locked settings never imply extra options',async()=>{
 for(const cause of ['locked','wrong-owner','no-provider','invalid','disagreement','ask','ceiling']){
   const f=await settingsFixture()
   if(cause==='locked')f.row.isLocked=true
   if(cause==='wrong-owner')f.row.provider.plugin='other'
   if(cause==='no-provider')delete f.row.provider
   if(cause==='invalid')f.state.cap='invalid'
   if(cause==='disagreement')f.api.session.model=async()=>'claude-sonnet-5-5'
   if(cause==='ask'||cause==='ceiling')f.api.tool.check=async({tool})=>tool.includes('set_session_')?
     (cause==='ask'?{decision:'ask'}:{decision:'allow',ceiling:true}):{decision:'allow'}
   const sample=await f.sample()
   assert.ok(!sample.modelState?.writable,cause)
   if(['locked','wrong-owner','no-provider','invalid','disagreement'].includes(cause))assert.equal(sample.startModels.length,0,cause)
   if(cause==='ask'||cause==='ceiling')assert.ok(!sample.mode.desktop)
   assert.equal(f.changes.length,0)
 }
})
test('a permitted model or effort change is independent of the other setting tool',async()=>{
 const f=await settingsFixture({create:false})
 f.calls.splice(f.calls.indexOf('set_session_effort'),1)
 assert.equal((await f.sample()).modelState.writable,true)
 const cmd={op:'desktopModel',previous:f.actual.model,previousLevel:'high'}
 assert.equal(await f.apply({...cmd,model:f.actual.model,effort:'low'}),false)
 assert.equal(await f.apply({...cmd,model:'haiku'}),true)
 assert.deepEqual(f.changes.map(r=>r.op),['set_session_model'])
 const g=await settingsFixture({create:false})
 g.row.options=[g.actual.model]
 g.calls.splice(g.calls.indexOf('set_session_model'),1)
 const sample=await g.sample()
 assert.equal(sample.models.length,1)
 assert.equal(sample.modelState.writable,true)
 assert.equal(await g.apply({...cmd,model:g.actual.model,effort:'low'}),true)
 assert.deepEqual(g.changes.map(r=>r.op),['set_session_effort'])
})
test('Desktop readback keeps verified effort even when setting changes need approval',async()=>{
 for(const verdict of ['ask','deny']){
   const f=await settingsFixture({create:false})
   useGateway(f,{model:'hy4',allowed:['hy4','gateway/second']})
   f.api.tool.check=async({tool})=>({decision:tool.includes('__set_session_')?verdict:'allow'})
   const sample=await f.sample()
   assert.deepEqual(sample.modelState,{model:'hy4',effort:'high',writable:false})
   assert.deepEqual(sample.models.find(m=>m.id==='hy4').efforts,[])
   assert.deepEqual(f.changes,[])
 }
})

test('partial or conflicting Desktop data cannot supply an unverified effort',async()=>{
 for(const cause of ['no-effort','unknown-effort','no-desktop-model','conflict','no-read']){
   const f=await settingsFixture({create:false})
   const model=f.actual.model
   f.api.session.model=async()=>model
   if(cause==='no-effort')delete f.actual.effort
   if(cause==='unknown-effort')f.actual.effort='other'
   if(cause==='no-desktop-model')delete f.actual.model
   if(cause==='conflict')f.actual.model='claude-opus-4-6'
   if(cause==='no-read')f.api.tool.check=async({tool})=>({decision:tool.endsWith('__get_session')?'ask':'allow'})
   const sample=await f.sample()
   const expected=['conflict','no-read'].includes(cause)?undefined:{model,writable:false}
   assert.deepEqual(sample.modelState,expected,cause)
   assert.deepEqual(f.changes,[])
 }
})

test('only one explicitly approved setting is sent, always to self',async()=>{
 const f=await settingsFixture()
 const sample=await f.sample()
 assert.equal(sample.modelState.writable,true)
 assert.deepEqual(sample.mode.desktop,['plan','acceptEdits','auto','bypassPermissions'])
 const model={op:'desktopModel',model:'haiku',previous:f.actual.model,previousLevel:'high'}
 assert.equal(await f.apply({...model,effort:'low'}),false)
 assert.equal(await f.apply({...model,previousLevel:'low'}),false)
 assert.equal(await f.apply({op:'desktopMode',mode:'auto',version:6}),false)
 assert.equal(f.changes.length,0)
 assert.equal(await f.apply(model),true)
 assert.equal(await f.apply({...model,model:f.actual.model,effort:'low'}),true)
 assert.equal(await f.apply({op:'desktopMode',mode:'acceptEdits',version:7}),true)
 assert.deepEqual(f.changes.map(({op,input})=>[op,input]),[
   ['set_session_model',{session_id:'self',model:'haiku'}],
   ['set_session_effort',{session_id:'self',effort:'low'}],
   ['set_session_permission_mode',{session_id:'self',mode:'acceptEdits'}],
 ])
})
test('Desktop reads, default starts and detach never resolve a generic ask or an unknown ceiling',async()=>{
 for(const blocked of ['get_session','list_sessions','start_session','detach_session']){
  for(const verdict of [{decision:'ask'},{decision:'deny'},{decision:'allow',ceiling:true},{decision:'allow',isCeilingUnread:true},{}]){
   const f=await settingsFixture()
   f.calls.push('detach_session')
   const invoke=f.api.mcp.call
   let checked=0,dispatched=0
   f.api.tool.check=async({tool})=>{
    if(!tool.endsWith('__'+blocked))return {decision:'allow'}
    checked++
    return verdict
   }
   f.api.mcp.call=async(group,op,input)=>{
    if(op===blocked)dispatched++
    return invoke(group,op,input)
   }
   if(blocked==='list_sessions'){
    f.state.response={refresh:true}
    await f.sample()
   }else{
    const r=await f.send({op:'create',project:'p',text:'one'})
    if(blocked==='detach_session'){
     assert.equal(r.ok,true)
     for(let i=0;i<5&&!checked;i++)await f.sample()
    }else assert.equal(r.ok,false)
   }
   assert.ok(checked,blocked)
   assert.equal(dispatched,0,blocked)
  }
 }
})
test('acknowledge creation, then detach a verified running child once, before its first reply',async()=>{
 for(const scenario of ['ask','absent','lost','success','unreadable','rebound','moved']){
   const f=await settingsFixture()
   if(scenario!=='absent')f.calls.push('detach_session')
   let checked=0,calls=0,reads=0
   const invoke=f.api.mcp.call
   f.api.tool.check=async({tool})=>{
     if(!tool.endsWith('__detach_session'))return {decision:'allow'}
     checked++
     return {decision:scenario==='ask'?'ask':'allow'}
   }
   f.api.mcp.call=async(group,op,input)=>{
     if(op==='detach_session'){
       calls++
       assert.equal(input.session_id,childID)
       assert.equal(f.posts.findLast(x=>x.op==='ack')?.created?.id,childID)
       assert.equal(f.state.child.isRunning,true)
       if(scenario==='lost')throw Error('transport unavailable')
     }
     if(op==='get_session'&&input.session_id===childID){
       f.state.child.isRunning=true
       if(++reads>1){
         if(scenario==='unreadable')throw Error('missing')
         if(scenario==='rebound')await f.hooks['session.start'](f.api,{cwd:seed.cwd},identity)
         if(scenario==='moved')f.state.child.parentSessionId='another'
       }
     }
     return invoke(group,op,input)
   }
   assert.ok((await f.send({op:'create',project:'p',text:'one'})).ok)
   assert.equal(checked,['ask','lost','success'].includes(scenario)?1:0,scenario)
   assert.equal(calls,['lost','success'].includes(scenario)?1:0,scenario)
   for(let i=0;i<5;i++)await f.sample()
   f.state.child.isRunning=false
   let last
   for(let i=0;i<21;i++)last=await f.sample()
   assert.equal(checked,['ask','lost','success'].includes(scenario)?1:0,scenario)
   assert.equal(calls,['lost','success'].includes(scenario)?1:0,scenario)
   assert.deepEqual(last.createTargets,['p'],scenario)
   assert.equal(f.changes.filter(x=>x.op==='start_session').length,1)
 }
})
test('a setting offered before a new ask is rechecked before dispatch',async()=>{
 for(const [op,change] of [
   ['set_session_permission_mode',{op:'desktopMode',mode:'acceptEdits',version:7}],
   ['set_session_model',{op:'desktopModel',model:'haiku'}],
   ['set_session_effort',{op:'desktopModel',model:'claude-sonnet-4-6',effort:'low'}],
 ]){
   const f=await settingsFixture()
   const sample=await f.sample()
   assert.equal(sample.modelState.writable,true)
   assert.ok(sample.mode.desktop.includes('acceptEdits'))
   f.api.tool.check=async({tool})=>({decision:tool.endsWith('__'+op)?'ask':'allow'})
   assert.equal(await f.apply({...change,previous:f.actual.model,previousLevel:'high'}),false,op)
   assert.equal(f.changes.length,0,op)
 }
})
async function beginPrompt(f,turnId){
 const {state,hooks,api}=f
 state.response={reviewPrompts:true}
 await state.poll()
 const meta={cwd:seed.cwd,prompt_id:'req',session_id:'engine',permission_mode:'default'}
 const native=fn=>Object.assign(fn,{origin:{plugin:'engine'}})
 await hooks['classic.UserPromptSubmit'](api,meta,native(async()=>({})))
 await hooks['turn.start'](api,{turnId,text:'request'},identity)
 return async(e,opts={})=>{
   let reply
   await hooks['tool.call'](api,e,native(async()=>{
     await hooks['classic.PreToolUse'](api,e,native(async()=>({})))
     const ask={decision:'ask'}
     assert.equal(await hooks['tool.check'](api,e,native(async()=>ask)),ask)
     const next=Object.assign(native(async()=>({})),opts)
     reply=await hooks['classic.PermissionRequest'](api,{...meta,tool_name:e.tool,tool_input:{...e.input}},next)
     return {ref:'native'}
   }))
   return reply?.decision?.behavior
 }
}
test('review survives 30 polls and refuses an aborted callback or changed input',async()=>{
 for(const cause of ['once','aborted','changed','mode']){
   const f=await fixture({editRoot:seed.cwd,writeRoot:''}),{hooks,api}=f
   api.session.root=async()=>seed.cwd
   const request=await beginPrompt(f,'t')
   const input={file_path:seed.cwd+'/demo.go',old_string:'x',new_string:'y',replace_all:false}
   const signal={aborted:false}
   let asks=0
   const fallback=api.http.fetch
   api.http.fetch=async(url,options)=>{
     if(!url.endsWith('/ask'))return fallback(url,options)
     const body=JSON.parse(options.body)
     assert.ok(body.hostManaged&&body.edit&&body.old==='x'&&body.content==='y')
     asks++
     if(asks===34&&cause==='aborted')signal.aborted=true
     if(asks===34&&cause==='changed')input.new_string='different'
     if(asks===34&&cause==='mode')api.state.get=async()=>({value:'plan',version:2})
     const choice=body.review.received?'received':asks<34?'wait':'once'
     return {ok:true,text:JSON.stringify({sid:'engine',tid:'t',call:'edit',choice,token:reviewToken})}
   }
   const check=()=>request({tool:'Edit',tool_use_id:'edit',input},{signal})
   input.replace_all=true
   assert.equal(await check(),undefined)
   input.replace_all=false
   assert.equal(await check(),cause==='once'?'allow':undefined)
   assert.equal(asks,cause==='once'?35:34)
 }
})

const gateway=['deepseek-v4.1-flash-ioa','magpie-cursor/grok4.7','hy4']
function useGateway(f,{model='hy4',allowed,picker,custom,cap}={}){
 f.actual.model=f.row.value=model
 f.api.settings={read:async({key})=>{
   if(key==='modelPicker')return picker
   if(key==='availableModels')return allowed
   if(key==='maxEffortLevel')return cap
   throw Error('no other settings')
 }}
 f.api.env={get:async key=>{
   if(key!=='ANTHROPIC_CUSTOM_MODEL_OPTION')throw Error('no other environment variables')
   return custom
 }}
}

test('the custom picker honors replacement, policy and capability hints without leaking config',async()=>{
 const f=await settingsFixture()
 const unsafe=['https://private.invalid/v1','user@host','host.invalid/path','private/url',
   '/etc/hosts','../../model','x/./y','test?credential=value','api-key-demo','sk-not-a-real-value',
   'session-token','AKIA0000000000000000','deploy\n','foo\u202e','A'.repeat(32),'localhost/abc']
 const options=[...gateway,...unsafe].map(model=>({model,label:'hidden label',description:'do not disclose'}))
 options[0].behavesAs='claude-sonnet-4-6'
 useGateway(f,{picker:{replaceBuiltInOptions:true,options},custom:'env-only',cap:'high'})
 const sample=await f.sample()
 assert.deepEqual(sample.models.map(m=>m.id).sort(),[...gateway].sort())
 assert.deepEqual(sample.models.find(m=>m.id===gateway[0]).efforts,['low','medium','high'])
 assert.deepEqual(sample.models.find(m=>m.id===gateway[1]).efforts,[])
 assert.deepEqual(sample.startModels,[{id:'hy4',efforts:[]}])
 assert.ok(sample.modelState.writable)
 assert.ok(!/hidden label|do not disclose|behavesAs|private\.invalid|credential|env-only/.test(JSON.stringify(f.posts)))
 for(const id of [...unsafe,'env-only','opus']){
   assert.equal((await f.send({op:'send',model:id,text:'unauthorized'})).ok,false)
 }
 assert.equal(f.state.args,null)
})

test('numeric context variants keep their distinct Desktop routes and policy checks',async()=>{
 const f=await settingsFixture()
 const ids=['team/grok-4.7@500k[1m]','team/grok-4.7@256k','team/model+fast']
 const rejected=['name@example.com','model@host','vendor/model@500k/extra','secret@500k','team/model@500k?key=x']
 useGateway(f,{model:ids[0],picker:{replaceBuiltInOptions:true,options:[...ids,...rejected].map(model=>({model}))}})
 assert.deepEqual((await f.sample()).models.map(m=>m.id),ids)
 for(const model of [...rejected,'team/grok-4.7@500k','team/grok-4.7@128k']){
   assert.equal((await f.send({op:'send',model,text:'test'})).ok,false)
 }
 assert.equal(f.state.args,null)
})

test('third party extended context IDs survive the picker including rows beyond 32', async()=>{
 const f=await settingsFixture()
 const ids=Array.from({length:46},(_,n)=>'gateway/route-'+n+'[1m]')
 const rejects=['gateway/route[2m]','default[1m]','gateway/secret[1m]','gateway/route[1m][1m]','localhost/test[1m]']
 useGateway(f,{model:ids[0],picker:{replaceBuiltInOptions:true, options:[...ids,...rejects].map(model=>({model}))}})
 const sample=await f.sample()
 assert.deepEqual(sample.models.map(m=>m.id),ids)
 assert.deepEqual(sample.startModels.map(m=>m.id),[ids[0]])
 for(const model of rejects)assert.equal((await f.send({op:'send',model,text:'x'})).ok,false)
})

test('availableModels-only, host current model, and a single custom option remain selectable',async()=>{
 for(const source of ['allowed','active','custom']){
   const f=await settingsFixture()
   f.row.options=['default']
   useGateway(f,{allowed:source==='allowed'?gateway:undefined,custom:source==='custom'?gateway[1]:undefined})
   if(source==='active')f.row.value='default'
   const sample=await f.sample()
   assert.equal(sample.modelState.model,'hy4')
   const ids=sample.models.map(m=>m.id)
   assert.deepEqual(ids.sort(),(source==='allowed'?[...gateway]:source==='active'?['hy4']:['hy4',gateway[1]]).sort())
   assert.equal((await f.send({op:'send',model:'hy4',effort:'low',text:'no invented effort'})).ok,false)
   assert.equal((await f.send({op:'send',model:ids[0],text:'request'})).ok,true)
 }
 const f=await settingsFixture()
 useGateway(f,{picker:{options:gateway.map(model=>({model}))},allowed:['hy4']})
 f.row.options=['default']
 assert.deepEqual((await f.sample()).models,[{id:'hy4',efforts:[]}])
 assert.equal((await f.send({op:'send',model:gateway[1],text:'outside policy'})).ok,false)
})

test('a full Desktop catalog keeps exact Bedrock IDs and enforces the project list',async()=>{
 const route='bedrock/us.anthropic.claude-opus-5'
 const variant='bedrock/eu.anthropic.claude-sonnet-4-6[1m]'
 const bad=['bedrock/example.com/claude-opus-5',route+'/test',route+'.example',
   'bedrock/user.anthropic.claude-opus-5',route+'?key=id',route+'[1m][1m]',
   'host.invalid/claude-opus-5','a/b/sonnet','gateway/private/sonnet','gateway/team/file',
   'gateway/../opus','gateway/secret-key/haiku']
 const ids=[...Array.from({length:125},(_,i)=>'vendor/item-'+i),'gateway/group/sonnet',variant,route]
 const picker={replaceBuiltInOptions:true,options:[...bad,...ids,route,'vendor/overflow'].map(model=>({model}))}
 const f=await settingsFixture()
 useGateway(f,{model:ids[0],picker})
 const {models}=await f.sample()
 assert.deepEqual(models.map(x=>x.id),[...ids,'vendor/overflow'])
 assert.deepEqual(models.at(-1).efforts,[])
 assert.equal((await f.send({op:'send',model:route,text:'one'})).ok,true)
 const g=await settingsFixture()
 useGateway(g,{model:ids[0],picker,allowed:[ids[0],variant]})
 assert.deepEqual((await g.sample()).models.map(x=>x.id),[ids[0],variant])
 assert.equal((await g.send({op:'send',model:route,text:'outside project list'})).ok,false)
})

const gatewayOrigin='https://models.example'
const deployed='workbuddy/claude-sonnet-5',bedrock='bedrock/us.anthropic.claude-opus-5'
async function publicPicker({origin=gatewayOrigin,base=gatewayOrigin,picker,allowed,status=200,body}={}){
 const f=await settingsFixture({modelOrigin:origin})
 useGateway(f,{model:deployed,picker,allowed})
 const requests=[],reads=[],timers=[]
 let now=1700000000000
 f.api.clock.now=async()=>now
 f.api.clock.after=(_ms,fn)=>timers.push(fn)
 f.api.env.get=async key=>{
   reads.push(key)
   if(key==='ANTHROPIC_BASE_URL')return base
   if(key==='ANTHROPIC_CUSTOM_MODEL_OPTION')return
   throw Error('unexpected environment read')
 }
 const rpc=f.api.http.fetch
 f.api.http.fetch=async(url,options)=>{
   if(options.socketPath)return rpc(url,options)
   requests.push({url,options})
   return {status,text:body??JSON.stringify({data:[{id:deployed},{id:bedrock,display_name:'hidden',
     capabilities:{effort:{high:{supported:true}}}},{id:bedrock},{id:'hy4'},
     {id:'vendor/grok4.7'},{id:'gateway/group/sonnet'},{id:'https://bad.invalid'},{id:'private/claude-sonnet-5'}]})}
 }
 async function cycle(){
   let report
   for(let i=0;i<9;i++)report=await f.sample()
   return report
 }
 const local=await cycle()
 return {f,local,cycle,requests,reads,timers,expire(){now+=300001}}
}

test('public picker pins the exact host and refreshes off the poll without sending credentials',async()=>{
 const {f,local,cycle,timers,requests,reads,expire}=await publicPicker({base:gatewayOrigin+'/'})
 assert.ok(local.models.some(x=>x.id==='sonnet'))
 assert.equal(timers.length,1)
 assert.equal(requests.length,0)
 await timers.shift()()
 const report=await cycle()
 assert.deepEqual(report.models,[{id:deployed,efforts:[]},{id:bedrock,efforts:[]}])
 assert.deepEqual(requests,[{url:gatewayOrigin+'/v1/models?limit=1000',options:{method:'GET',redirect:'manual',timeoutMs:2600}}])
 assert.ok(reads.every(key=>['ANTHROPIC_BASE_URL','ANTHROPIC_CUSTOM_MODEL_OPTION'].includes(key)))
 assert.equal(timers.length,0)
 assert.ok(!/models\.example|hidden|bad\.invalid|capabilities/.test(JSON.stringify(f.posts)))
 assert.deepEqual(report.startModels.map(m=>m.id),[deployed])
 expire()
 const stale=await cycle()
 assert.equal(timers.length,1)
 assert.ok(!stale.models.some(x=>x.id===bedrock))
 f.api.session.root=async()=>'/work/other'
 await timers.shift()()
 assert.equal(requests.length,1)
})

test('model discovery stays off outside an explicit matching Desktop scope and respects local policy',async()=>{
 for(const input of [{origin:''},{base:'https://models.example.invalid'},{base:'https://models.example/root'},
   {base:'https://user@models.example'},{allowed:[deployed]},{picker:{replaceBuiltInOptions:true,options:[{model:deployed}]}}]){
   const {local,timers,requests,reads}=await publicPicker(input)
   assert.equal(timers.length,0)
   assert.equal(requests.length,0)
   if(!input.base)assert.ok(!reads.includes('ANTHROPIC_BASE_URL'))
   assert.ok(!local.models.some(m=>m.id===bedrock))
 }
})

test('unavailable, protected, partial and unrelated catalogs leave the original options intact',async()=>{
 for(const input of [{status:401},{status:302},{status:503},{body:'not json'},
   {body:JSON.stringify({data:[{id:deployed},{id:bedrock}],has_more:true})},
   {body:JSON.stringify({data:[{id:bedrock}]})}]){
   const {local,cycle,timers,requests}=await publicPicker(input)
   await timers.shift()()
   assert.deepEqual((await cycle()).models,local.models)
   assert.equal(timers.length,0)
   assert.equal(requests.length,1)
 }
})

test('an engine row cannot add unrelated built-in models to a custom-only picker',async()=>{
 const f=await settingsFixture()
 f.row.options=['default','haiku','opus','best','opusplan','sonnet','sonnet[1m]']
 useGateway(f,{allowed:['hy4',gateway[1]]})
 assert.deepEqual((await f.sample()).models.map(m=>m.id),['hy4',gateway[1]])
 assert.equal((await f.send({op:'send',model:'sonnet',text:'outside policy'})).ok,false)
 const s=await settingsFixture()
 s.row.options=['default','opus','haiku','sonnet','best']
 useGateway(s,{model:'claude-opus-5-5',allowed:['claude-opus-5-5','sonnet',gateway[0]]})
 const sample=await s.sample()
 assert.deepEqual(sample.models.map(m=>m.id),['claude-opus-5-5','opus','sonnet',gateway[0]])
 assert.deepEqual(sample.startModels.map(m=>m.id),['claude-opus-5-5','sonnet'])
})

test('custom selection uses a single native command and no guessed family on first turn',async()=>{
 const f=await settingsFixture()
 useGateway(f,{picker:{replaceBuiltInOptions:true,options:gateway.map(model=>({model,behavesAs:'claude-sonnet-4-6'}))}})
 const sample=await f.sample()
 assert.deepEqual(sample.startModels,[{id:'hy4',efforts:['low','medium','high']}])
 assert.equal((await f.send({op:'create',text:'wrong parent',model:gateway[0],project:'p'})).ok,false)
 assert.equal(await f.apply({op:'desktopModel',model:gateway[1],previous:'hy4',previousLevel:'high'}),true)
 assert.deepEqual(f.changes,[{group:'ccd_session_mgmt',op:'set_session_model',input:{session_id:'self',model:gateway[1]}}])
 const reply=await f.send({op:'create',text:'new',model:'hy4',project:'p'})
 assert.equal(reply.created.model,'hy4')
 assert.equal(f.changes.length,2)
 assert.equal(f.changes[1].input.effort,undefined)
})

test('history preserves safe provider IDs and strips provider URLs before crossing the socket',async()=>{
 for(const id of [...gateway,'https://private.invalid/secret','user@provider','password-123']){
   const f=await settingsFixture()
   const {api,hooks,state,posts}=f
   useGateway(f,{model:id,allowed:[id]})
   await f.sample()
   await hooks['turn.start'](api,{turnId:'t',text:'query'},identity)
   state.rows=[{role:'assistant',text:'response',uuid:'a'}]
   await hooks['turn.complete'](api,{turnId:'t',answer:'response',usage:{model:id}},identity)
   const page=(await f.send({op:'history',limit:2})).page
   assert.equal(page.entries[0].model,gateway.includes(id)?id:'')
   if(!gateway.includes(id))assert.ok(!JSON.stringify(posts).includes(id))
 }
})

test('a review requires a well-formed initial wait, constant token and exact terminal receipt',async()=>{
 for(const cause of ['immediate','no-token','bad-token','missing-after','wrong-after','unconfirmed','wrong-receipt']){
   const f=await fixture(),{api,hooks}=f
   api.session.root=async()=>seed.cwd
   const request=await beginPrompt(f,'write')
   let calls=0
   const fallback=api.http.fetch
   api.http.fetch=async(url,o)=>{
     if(!url.endsWith('/ask'))return fallback(url,o)
     calls++
     const body=JSON.parse(o.body)
     const reply={sid:'engine',tid:'write',call:'review',token:reviewToken,choice:'wait'}
     if(calls===1){
       assert.deepEqual(body.review,{})
       if(cause==='immediate')reply.choice='once'
       if(cause==='no-token')delete reply.token
       if(cause==='bad-token')reply.token='a'.repeat(36)+'.'+'b'.repeat(64)
     }else if(calls===2){
       assert.deepEqual(body.review,{token:reviewToken})
       reply.choice='once'
       if(cause==='missing-after')delete reply.token
       if(cause==='wrong-after')reply.token=reviewToken.replace('a','b')
     }else{
       assert.deepEqual(body.review,{token:reviewToken,received:'once'})
       reply.choice=cause==='unconfirmed'?'once':'received'
       if(cause==='wrong-receipt')reply.token=reviewToken.replace('a','b')
     }
     return {ok:true,text:JSON.stringify(reply)}
   }
   const e={tool:'Write',tool_use_id:'review',input:{file_path:'/work/lab/test.txt',content:'safe'}}
   assert.equal(await request(e),undefined,cause)
   assert.equal(calls,['immediate','no-token','bad-token'].includes(cause)?1:cause.endsWith('-after')?2:3)
 }
})
test('approval recovery needs a fresh bound heartbeat and never repeats a terminal choice',async()=>{
 for(const scenario of ['lost','orderly','deadline','changed-mode','refused','receipt-lost','deny']){
   const f=await fixture(),{api,state,hooks}=f
   api.session.root=async()=>seed.cwd
   const request=await beginPrompt(f,'write')
   const key=reviewToken
   const answer={call:'review',tid:'write',sid:'engine',token:key}
   const origin={origin:{plugin:'engine'},budget:{remainingMs:scenario==='deadline'?50:40000}}
   const fallback=api.http.fetch
   let asks=0,pulses=0,receipts=0
   api.clock.sleep=async()=>{
     pulses++
     if(scenario==='changed-mode')api.state.get=async()=>({value:'plan',version:2})
     await state.poll()
   }
   api.http.fetch=async(url,o)=>{
     if(!url.endsWith('/ask'))return fallback(url,o)
     const v=JSON.parse(o.body)
     const succeed=choice=>({ok:true,text:JSON.stringify({...answer,choice})})
     asks++
     if(asks===1){assert.deepEqual(v.review,{});return succeed('wait')}
     assert.equal(v.review.token,key)
     if(asks===2){
       if(scenario==='orderly')return succeed('retry')
       if(scenario==='refused')return {ok:false,status:409}
       throw Error('listener restarted')
     }
     if(asks===3)return succeed(scenario==='deny'?'deny':'once')
     receipts++
     assert.equal(v.review.received,scenario==='deny'?'deny':'once')
     if(scenario==='receipt-lost')throw Error('response missing')
     return succeed('received')
   }
   const e={tool:'Write',tool_use_id:'review',input:{file_path:seed.cwd+'/test.txt',content:'safe'}}
   const outcome=await request(e,origin)
   assert.equal(outcome,['lost','orderly'].includes(scenario)?'allow':scenario==='deny'?'deny':undefined,scenario)
   assert.equal(pulses,['deadline','refused'].includes(scenario)?0:1)
   assert.equal(receipts,['deadline','refused','changed-mode'].includes(scenario)?0:1)
   assert.equal(asks,receipts?4:2)
 }
})
test('a lost question acknowledgement cannot reopen a resolved dialog',async()=>{
 const {api,cmd,send,completed,report}=await userQuestion()
 const fallback=api.http.fetch
 api.http.fetch=async(url,o)=>{
   if(url.endsWith('/ack'))throw Error('listener gone after answer')
   return fallback(url,o)
 }
 await send(cmd)
 assert.equal((await completed).result.answers['Pick a color?'],'B')
 api.http.fetch=fallback
 assert.equal(await report(),undefined)
 assert.equal((await send(cmd)).ok,false)
})

test('approval observation leaves unrelated tools to the native dispatcher',async()=>{
 const plain=await fixture({writeRoot:undefined})
 assert.deepEqual(plain.state.filters['tool.call'].tool,['AskUserQuestion'])
 assert.equal(plain.hooks['classic.PostToolBatch'],undefined)
 const optedIn=await fixture({commandRoot:seed.cwd,editRoot:seed.cwd})
 assert.deepEqual(optedIn.state.filters['tool.call'].tool,['AskUserQuestion','Write','Edit','Bash'])
})

test('a tool check timeout cannot manufacture an expired permission prompt or a Continue action',async()=>{
 for(const remote of [false,true]){
  const f=await nativeReviewFixture()
  if(remote)assert.ok((await f.send({op:'send',text:'prompt'})).ok)
  await f.start()
  for(const tool of [f.write,f.edit,f.bash]){
   await f.call(tool,async()=>{
    const next=Object.assign(f.native(async()=>f.ask),{error:{kind:'timeout'}})
    assert.equal(await f.hooks['tool.check.catch'](f.api,tool,next),f.ask)
    return {ref:'native',isError:true}
   })
  }
  await f.hooks['turn.complete'](f.api,{turnId:'round',answer:'Tapit approval expired.'},identity)
  assert.equal(f.count('end').at(-1).turn.approvalExpired,undefined)
  assert.equal(f.count('ask').length,0)
  assert.equal((await f.send({op:'continue',tid:'round'})).ok,false)
 }
})
test('a scoped CLI request only asks, subject to its own engine rules and directory', async()=>{
 const spec={...cfg,commandRoot:seed.cwd,launch:{session:'engine',instance:'worker'}}
 const hooks={},posts=[]
 const sourceText=source.replace('__TAPIT_SETTINGS__',JSON.stringify(spec))
 const mod=await import('data:text/javascript;base64,'+Buffer.from(sourceText).toString('base64'))
 mod.register((name,...args)=>{hooks[name]=args.at(-1);return {catch(fn){hooks[name+'.catch']=fn}}})
 let mode='default',cwd=seed.cwd,cap='high',callback,ack=true
 const selection={key:'model',kind:'choice',provider:{plugin:'engine',tier:'core'},value:'gateway/test',options:[]}
 const api={
   session:{id:async()=>'engine',root:async()=>seed.cwd,cwd:async()=>cwd,messages:async()=>[],model:async()=>'gateway/test'},
   clock:{every(ms,fn){callback=fn;return ()=>{}}},
   state:{get:async()=>({version:2,value:mode})},
   settings:{read:async({key})=>({maxEffortLevel:cap,modelPicker:{replaceBuiltInOptions:true,options:[{model:'gateway/test'}]}}[key])},
   config:{list:async()=>[selection]},
   http:{fetch:async(url,opts)=>{
     const op=url.split('/').at(-1),data=JSON.parse(opts.body)
     posts.push({op,...data})
     return {ok:true,text:JSON.stringify(op==='cli-check'&&ack?{call:data.call,...(data.key==='scope'?{scope:true}:{})}:{})}
   }}
 }
 await hooks['session.start'](api,{cwd:seed.cwd},identity)
 await callback()
 assert.deepEqual(posts.find(p=>p.op==='poll').models,[{id:'gateway/test',efforts:['low','medium','high']}])
 await hooks['turn.start'](api,{turnId:'t',text:'one'},identity)
 const input={command:'echo hello',timeout:1000}
 const ev={tool:'Bash',tool_use_id:'one',input}
 const run=async(e=ev,decision='ask',extra={})=>(await hooks['tool.check'](api,e,Object.assign(async()=>({decision,...extra}),{origin:{plugin:'engine'}}))).decision
 assert.equal(await run(),'ask')
 assert.deepEqual(posts.at(-1).cliInput,input)
 assert.equal(await run({...ev,input:{...input,display_hint:'private metadata'}}),'ask')
 assert.deepEqual(posts.at(-1).cliInput,input)
 const file={tool:'Write',tool_use_id:'file',input:{file_path:seed.cwd+'/new.txt',content:'sample'}}
 assert.equal(await run({...file,input:{...file.input,append:false,annotation:true}}),'ask')
 assert.deepEqual(posts.at(-1).cliInput,file.input)
 assert.equal(await run({...file,input:{...file.input,append:true}}),'deny')
 assert.equal(await run({...ev,input:{...input,COMMAND:'also'}}),'deny')
 for(const row of [{...ev,agentId:'sub'},{...ev,input:{...input,run_in_background:true}},{...ev,input:{...input,dangerouslyDisableSandbox:true}},
    {...ev,input:{command:'echo hi && echo hi'}},{...ev,tool:'Write',input:{file_path:'/work/other/a.txt',content:'sample'}}]){
    assert.equal(await run(row),'deny')
 }
 assert.equal(await run(ev,'allow'),'allow')
 assert.equal(posts.at(-1).key,'scope')
 assert.equal(await run(ev,'ask',{ceiling:true}),'deny')
 assert.equal(await run(ev,'deny'),'deny')
 cwd='/work/other'
 assert.equal(await run(),'deny')
 cwd=seed.cwd
 mode='plan'
 assert.equal(await run(),'ask')
 mode='dontAsk'
 assert.equal(await run(),'deny')
 assert.equal(posts.filter(p=>p.op==='cli-check').length,5)
 mode='default';ack=false
 assert.equal(await run(),'deny')
 assert.equal(hooks['tool.check.catch'](api,ev,{}).decision,'deny')
 assert.ok(!posts.some(p=>p.op==='ask'||p.op==='index'))
})

test('creation diagnostics communicate the class of check, never the rule or inputs',async()=>{
 for(const [check,reason] of [
   [{decision:'ask',rule:'private rule',reason:'private details'},'rule_ask'],
   [{decision:'ask'},'ask'],[{decision:'deny'},'denied'],
   [{decision:'allow',ceiling:'ask'},'restricted'],[{decision:'allow',isCeilingUnread:true},'restricted'],
   [{decision:'unknown'},'unknown'],[undefined,'no_tool'],
 ]){
   const f=await settingsFixture()
   if(!check){
     const list=f.api.tool.list
     f.api.tool.list=async()=> (await list()).filter(x=>!x.name.endsWith('__start_session'))
   }
   f.api.tool.check=async({tool})=>tool.endsWith('__start_session')?check:{decision:'allow'}
   const report=await f.sample()
   assert.deepEqual(report.createTargets,[])
   assert.deepEqual(report.creationNotes,{p:reason})
   assert.doesNotMatch(JSON.stringify(report),/private rule|private details/)
   assert.equal(f.changes.length,0)
 }
})

const newTool='mcp__ccd_session__start_session'
const engineAsk={rule:newTool,behavior:'ask',source:'engine'}
const operatorGrant={rule:newTool,behavior:'allow',source:'user'}
async function grantFixture(extra={}){
 const f=await settingsFixture({projects:[...cfg.projects,{id:'b',path:'/work/B'}],...extra})
 f.calls.push('detach_session')
 f.ruleState={rules:[engineAsk,operatorGrant]}
 f.check={decision:'ask',rule:newTool}
 f.api.tool.check=async({tool})=>tool===newTool?f.check:{decision:'allow'}
 f.api.state.get=async({key})=>key==='rules'?{value:f.ruleState}:{...f.report}
 return f
}
test('only an operator grant and built-in rule advertise a direct, scoped Desktop start',async()=>{
 for(const source of ['local','user']){
   const f=await grantFixture()
   f.ruleState.rules[1]={...operatorGrant,source}
   const report=await f.sample()
   assert.deepEqual(report.createTargets,['p','b'])
   assert.equal(f.changes.length,0)
   assert.ok(!JSON.stringify(report).includes(newTool))
   const reply=await f.send({op:'create',project:'b',text:'hello'})
   assert.equal(reply.ok,true)
   assert.deepEqual(f.changes.map(x=>x.op),['start_session','detach_session'])
   const {input}=f.changes[0]
   assert.deepEqual([input.target,input.context,input.cwd,input.prompt,input.wake_when_done],['local','fresh','/work/B','hello',false])
   assert.equal(f.state.args,null)
 }
})
test('a Desktop start never borrows permission from a project, a wildcard, an unknown or a conflicting rule',async()=>{
 for(const rules of [undefined,[],[engineAsk],[operatorGrant],[engineAsk,null,operatorGrant],
   [engineAsk,{...operatorGrant,source:'project'}],[engineAsk,{...operatorGrant,rule:'mcp__ccd_session__*'}],
   ...[newTool,'mcp__ccd_session','mcp__ccd_session__*','mcp__*','*'].flatMap(rule=>
    ['ask','deny'].map(behavior=>[engineAsk,operatorGrant,{rule,behavior,source:'user'}]))]){
   const f=await grantFixture()
   f.ruleState={rules}
   assert.deepEqual((await f.sample()).createTargets,[])
   assert.equal((await f.send({op:'create',project:'p',text:'hello'})).ok,false)
   assert.equal(f.changes.length,0)
 }
})
test('policy changes between projection and dispatch cancel a direct start without retries',async()=>{
 for(const update of [{decision:'deny'},{rule:undefined},{rule:'other'},{plugin:'reviewer'},{hook:'PreToolUse'},
   {setting:'managed'},{ceiling:'deny'},{ceiling:'ask'},{isCeilingUnread:true},'remove','unreadable','plan','dontAsk']){
   const f=await grantFixture()
   assert.deepEqual((await f.sample()).createTargets,['p','b'])
   if(update==='remove')f.ruleState.rules=[engineAsk]
   else if(update==='unreadable')f.ruleState=undefined
   else if(typeof update==='string')f.report.value=update
   else Object.assign(f.check,update)
   assert.equal((await f.send({op:'create',project:'p',text:'hello'})).ok,false)
   if(update==='remove'){
     for(let i=0;i<8;i++)await f.sample()
     assert.deepEqual((await f.sample()).createTargets,[])
   }
   assert.equal(f.changes.length,0)
 }
})
test('a native refusal is final even with both grants',async()=>{
 const f=await grantFixture()
 const invoke=f.api.mcp.call
 let starts=0
 f.api.mcp.call=async(s,op,args)=>{
   if(op==='start_session'){starts++;return {isError:true,content:[]}}
   return invoke(s,op,args)
 }
 assert.equal((await f.send({op:'create',project:'p',text:'hello'})).ok,false)
 for(let i=0;i<10;i++)await f.sample()
 assert.equal(starts,1)
 assert.equal(f.changes.length,0)
 assert.equal(f.state.args,null)
})

test('Desktop creation publishes only explicitly allowed destinations and does not call start_session to probe them',async()=>{
 const f=await settingsFixture({projects:[...cfg.projects,{id:'b',path:'/work/B'}]})
 const seen=new Set()
 f.api.tool.check=async({tool,input})=>{
   if(tool==='mcp__ccd_session__start_session'){
     seen.add(input.cwd)
     return {decision:input.cwd===seed.cwd?'allow':'ask'}
   }
   return {decision:'allow'}
 }
 const sample=await f.sample()
 assert.deepEqual([...seen],[seed.cwd,'/work/B'])
 assert.deepEqual(sample.createTargets,['p'])
 assert.deepEqual(sample.modelState.startProjects,['p'])
 assert.equal(f.changes.length,0)
 f.report.version++
 f.api.tool.check=async({tool})=>({decision:tool.endsWith('__start_session')?'ask':'allow'})
 for(let i=0;i<9;i++)await f.sample()
 const next=await f.sample()
 assert.deepEqual(next.createTargets,[])
 assert.deepEqual(next.startModels,[])
 assert.equal(f.changes.length,0)
})

// The classic permission callback does not include a tool_use_id. Exercise
// both the native first-answer race and hosts which omit some classic events.
async function classicReview({submit=true,pre=true,enabled=true,answer='once',pause}={}) {
 const {api,hooks,state}=await fixture()
 api.session.root=async()=>seed.cwd
 state.response={reviewPrompts:enabled}
 await state.poll()
 const native=fn=>Object.assign(fn|| (async()=>({})),{origin:{plugin:'engine'}})
 const common={cwd:seed.cwd,session_id:'engine',permission_mode:'default',prompt_id:'submitted'}
 const tool={tool:'Write',tool_use_id:'original',input:{file_path:seed.cwd+'/test.txt',content:'safe'}}
 const evt={...common,tool_name:tool.tool,tool_input:{...tool.input}}
 const requests=[],fallback=api.http.fetch
 const token=reviewToken
 api.http.fetch=async(url,opts)=>{
   const op=url.split('/').at(-1)
   if(!['ask','review-close'].includes(op))return fallback(url,opts)
   const v=JSON.parse(opts.body)
   requests.push({op,...v})
   if(op==='review-close')return {ok:true,text:'{}'}
   if(v.review?.token&&!v.review?.received&&pause)await pause()
   const choice=v.review?.received?'received':v.review?.token?answer:'wait'
   return {ok:true,text:JSON.stringify({choice,token,tid:v.tid,sid:v.sid,call:v.call})}
 }
 if(submit)await hooks['classic.UserPromptSubmit'](api,common,native())
 await hooks['turn.start'](api,{turnId:'turn',text:'request'},identity)
 const call=fn=>hooks['tool.call'](api,tool,native(fn))
 const check=async(policy={decision:'ask'})=>{
   if(pre)await hooks['classic.PreToolUse'](api,{tool:tool.tool,tool_use_id:tool.tool_use_id,...tool.input},native())
   return hooks['tool.check'](api,tool,native(async()=>policy))
 }
 const prompt=(extra={},next=native())=>hooks['classic.PermissionRequest'](api,{...evt,...extra},next)
 return {api,hooks,tool,requests,native,call,check,prompt}
}

test('classic review binds one permission prompt to the checked tool and prompt identity',async()=>{
 for(const answer of ['once','deny']){
   const f=await classicReview({answer})
   await f.call(async()=>{
     assert.equal((await f.check()).decision,'ask')
     assert.equal(f.requests.length,0)
     for(const invalid of [{prompt_id:'later'},{prompt_id:undefined},{session_id:'foreign'},
       {agent_id:'child'},{permission_mode:'plan'},{cwd:'/other'},{tool_name:'Edit'},
       {tool_input:{...f.tool.input,content:'changed'}},{tool_input:{...f.tool.input,append:true}},
       {tool_input:{...f.tool.input,File_path:'another'}}]){
       assert.deepEqual(await f.prompt(invalid),{})
     }
     const prior={decision:{behavior:'deny'}}
     assert.equal(await f.prompt({},f.native(async()=>prior)),prior)
     assert.equal(f.requests.length,0)
     assert.equal((await f.prompt({tool_input:{...f.tool.input,extra:true,append:false}})).decision.behavior,answer==='once'?'allow':'deny')
     assert.deepEqual(await f.prompt(),{})
   })
   assert.equal(f.requests.length,3)
   assert.ok(f.requests.every(x=>x.op==='ask'&&x.call==='original'&&x.tid==='turn'))
   assert.equal(f.requests.at(-1).review.received,answer)
 }
})

test('a missing PermissionRequest or unreliable correlation leaves the decision with Desktop',async()=>{
 for(const settings of [{submit:false,pre:false},{submit:false},{pre:false},{enabled:false}]){
   const f=await classicReview({...settings,answer:'deny'})
   await f.call(async()=>{
     assert.equal((await f.check()).decision,'ask')
     assert.equal(f.requests.length,0)
     assert.deepEqual(await f.prompt(),{})
   })
 }
 for(const policy of [{decision:'deny'},{decision:'ask',rule:'Write'},{decision:'ask',hook:'PreToolUse'},
   {decision:'ask',ceiling:true},{decision:'ask',plugin:'other'}]){
   const f=await classicReview()
   await f.call(async()=>{
     assert.equal(await f.check(policy),policy)
     assert.deepEqual(await f.prompt(),{})
   })
   assert.equal(f.requests.length,0)
 }
 const f=await classicReview()
 await f.call(async()=>assert.equal((await f.check()).decision,'ask'))
 // A host can run PreToolUse and never send PermissionRequest.
 assert.deepEqual(await f.prompt(),{})
 assert.equal(f.requests.length,0)
})

test('classic review cancels the exact card if the native host decides first',async()=>{
 let started,release
 const wait=new Promise(resolve=>started=resolve)
 const f=await classicReview({pause:()=>new Promise(resolve=>{release=resolve;started()})})
 let pending
 await f.call(async()=>{
   assert.equal((await f.check()).decision,'ask')
   pending=f.prompt()
   await wait
   return {result:{}}
 })
 const close=f.requests.at(-1)
 assert.equal(close.op,'review-close')
 assert.equal(close.call,'original')
 assert.equal(close.review.token,f.requests[1].review.token)
 release()
 assert.deepEqual(await pending,{})
 assert.ok(!f.requests.some(x=>x.review?.received))
})

test('classic review ignores a delayed callback after a second identical tool starts',async()=>{
 const f=await classicReview()
 await f.call(async()=>{
   await f.check()
   let release
   const old=f.prompt({},f.native(()=>new Promise(resolve=>release=resolve)))
   await f.hooks['tool.call'](f.api,{...f.tool,tool_use_id:'second'},f.native(async()=>({result:{}})))
   release({})
   assert.deepEqual(await old,{})
 })
 assert.equal(f.requests.length,0)
})


// The native command owns the waiting dialog. This Mod never returns an
// approval from tool.check and keeps only IDs in the engine's in-memory state.
async function nativeReviewFixture(record=null,extra={}) {
 const f=await fixture({userPlugin:true,commandRoot:seed.cwd,editRoot:seed.cwd,...extra})
 const {api,hooks,posts,state}=f
 const host={record,mode:{value:'default',version:2},status:'idle',staged:true}
 const native=fn=>Object.assign(fn|| (async()=>({})),{origin:{plugin:'engine'}})
 api.session.root=api.session.cwd=async()=>seed.cwd
 api.session.info=async()=>({state:{status:host.status,waitingFor:host.waitingFor}})
 const read=api.state.get
 api.state.get=async key=>key.plugin==='tapit-cc'?{value:host.record}:key.key==='mode'?host.mode:read(key)
 api.state.set=async(...args)=>{
   host.writeArgs=args
   host.record=args[1]
 }
 const fetch=api.http.fetch
 api.http.fetch=async(url,opts)=>{
   const result=await fetch(url,opts)
   if(url.endsWith('/native-stage')){
     if(host.block)await host.block()
     if(host.lost)throw Error('offline')
     return {ok:true,text:JSON.stringify({staged:host.staged})}
   }
   if(url.endsWith('/poll')&&!JSON.parse(opts.body).id)return {ok:true,text:'{}'}
   if(url.endsWith('/poll')&&host.offline)throw Error('offline')
   return result
 }
 state.response={nativeReviews:true,reviewPrompts:true}
 if(record){
   host.status='waiting';host.waitingFor='permission prompt'
   await hooks['session.start'](api,{cwd:seed.cwd},identity)
   await state.poll()
 }
 const pulse=async()=>{await state.poll();return posts.findLast(x=>x.op==='poll')}
 await pulse()
 const start=(turnId='round')=>hooks['turn.start'](api,{turnId,text:'prompt'},identity)
 const write={tool:'Write',tool_use_id:'w1',input:{file_path:seed.cwd+'/one.txt',content:'text'}}
 const edit={tool:'Edit',tool_use_id:'e1',input:{file_path:seed.cwd+'/file.go',old_string:'old',new_string:'new',replace_all:false}}
 const bash={tool:'Bash',tool_use_id:'b1',input:{command:'echo sample',description:'example'}}
 const ask={decision:'ask'}
 const call=(tool,fn)=>hooks['tool.call'](api,tool,native(fn))
 const check=(tool,result=ask)=>hooks['tool.check'](api,tool,native(async()=>result))
 const count=op=>posts.filter(p=>p.op===op)
 return {...f,host,native,pulse,start,ask,call,check,count,write,edit,bash}
}
async function scopeFixture(extra={},offer={}) {
 const f=await nativeReviewFixture(null,{
   projects:[{id:'p',path:seed.cwd,scopeIdentity:'fixture-folder'}],
   sessionReadRoot:'/scope/read',sessionWriteRoot:'/scope/write',
   sessionApprovals:true,persistentApprovals:true,outsideSandbox:true,webFetchApprovals:true,...extra
 })
 f.state.response={nativeReviews:true,nativeScopes:true,...offer}
 await f.pulse()
 await f.start()
 const read={tool:'Read',tool_use_id:'r1',input:{file_path:'/scope/read/info.md'}}
 const write={...f.write,input:{...f.write.input,file_path:'/scope/write/new.txt'}}
 const edit={...f.edit,input:{...f.edit.input,file_path:'/scope/write/prior.txt'}}
 const web={tool:'WebFetch',tool_use_id:'web',input:{url:'https://example.test/guide',prompt:'Summarize'}}
 const outside={...f.bash,input:{...f.bash.input,dangerouslyDisableSandbox:true}}
 const run=(e,answer=f.ask)=>f.call(e,()=>f.check(e,answer))
 return {...f,read,write,edit,web,outside,run}
}
test('opted-in native prompts keep tool identity, never decide or keep input in plugin state',async()=>{
 const f=await scopeFixture()
 const tools=f.state.filters['tool.call'].tool
 for(const tool of ['Read','WebFetch'])assert.ok(tools.includes(tool))
 for(const hook of ['tool.call','tool.check'])assert.ok(!f.state.filters[hook].tool.includes('SandboxNetworkAccess'))
 for(const [e,fields] of [
   [f.read,{read:true,path:f.read.input.file_path,content:''}],
   [f.write,{path:f.write.input.file_path,content:'text'}],
   [f.edit,{edit:true,path:f.edit.input.file_path,old:'old',content:'new'}],
   [f.web,{webFetch:true,path:f.web.input.url,content:f.web.input.prompt}],
   [f.outside,{command:true,outsideSandbox:true,path:seed.cwd,content:f.bash.input.command}],
   [{...f.bash,tool_use_id:'plain'},{command:true,path:seed.cwd,content:f.bash.input.command}],
 ]){
   await f.call(e,async()=>{
     assert.equal(await f.check(e),f.ask)
     assert.deepEqual(f.count('native-stage').at(-1),{op:'native-stage',project:'p',sid:'engine',
       id,tid:'round',call:e.tool_use_id,...fields})
     assert.deepEqual(f.host.record,{sid:'engine',id,project:'p',tid:'round',call:e.tool_use_id,version:2})
     const pulse=await f.pulse()
     assert.equal(pulse.nativePending,true)
     assert.equal(pulse.pendingCall,e.tool_use_id)
   })
   assert.equal(f.host.record,null)
 }
 assert.equal(f.count('ask').length,0)
 assert.equal(f.count('native-close').length,6)
})
test('native scoped requests require negotiated support, explicit project, each flag and a plain host ask',async()=>{
 for(const kind of ['no-flag','no-scope','unselected','ceiling','rule','hook','plugin','setting','deny','plan','changed']){
   const f=await scopeFixture(kind==='no-flag'?{webFetchApprovals:false,sessionReadRoot:'',
     outsideSandbox:false,sessionWriteRoot:''}:kind==='unselected'?{projects:cfg.projects}:{},
     kind==='no-scope'?{nativeScopes:false}:{})
   if(kind==='plan')f.host.mode.value='plan'
   if(kind==='changed')f.api.session.id=async()=>'different'
   if(kind==='no-flag')for(const name of ['tool.check','tool.call']){
     for(const tool of ['Read','WebFetch'])assert.ok(!f.state.filters[name].tool.includes(tool))
   }
   const decision=kind==='deny'?{decision:'deny'}:
     ['ceiling','rule','hook','plugin','setting'].includes(kind)?{decision:'ask',[kind]:'native'}:f.ask
   for(const e of [f.read,f.web,f.edit,f.write,f.outside])assert.equal(await f.run(e,decision),decision,kind)
   assert.equal(f.count('native-stage').length,0,kind)
   assert.equal(f.count('ask').length,0,kind)
 }
})
test('live directory offers preserve the engine decision and never require pre-selected file roots',async()=>{
 const config={dynamicDirectories:true,projects:[{id:'p',path:seed.cwd}],
   sessionReadRoot:'',sessionWriteRoot:'',writeRoot:'',editRoot:''}
 const f=await scopeFixture(config)
 for(const e of [f.read,f.write,f.edit]){
   const path='/new/location/one/'+e.tool+'.go'
   const request={...e,input:{...e.input,file_path:path}}
   const before=f.count('native-stage').length
   assert.equal(await f.run(request),f.ask)
   assert.equal(f.count('native-stage').length,before+1)
   assert.equal(f.count('native-stage').at(-1).path,path)
 }
 assert.equal(f.count('ask').length,0)
 const pinned=await scopeFixture({...config,sessionReadRoot:'/scope/read'})
 const request={...pinned.read,input:{file_path:'/elsewhere/location/one.txt'}}
 assert.equal(await pinned.run(request),pinned.ask)
 assert.equal(pinned.count('native-stage').length,0)
})
test('directory scopes are direct text children, never siblings, source or hidden names',async()=>{
 const f=await scopeFixture()
 for(const [e,root] of [[f.read,'read'],[f.write,'write'],[f.edit,'write']]){
   for(const leaf of ['../info.txt','child/item.txt','.env','secret.txt','keys.md','file.go','input.md/../x.md','note.md\n']){
     assert.equal(await f.run({...e,input:{...e.input,file_path:'/scope/'+root+'/'+leaf}}),f.ask)
   }
   assert.equal(await f.run({...e,input:{...e.input,file_path:'/scope/'+root+'2/x.txt'}}),f.ask)
   assert.equal(await f.run({...e,input:{...e.input,File_path:e.input.file_path}}),f.ask)
 }
 assert.equal(await f.run({...f.edit,input:{...f.edit.input,replace_all:true}}),f.ask)
 assert.equal(await f.run({...f.outside,input:{...f.outside.input,run_in_background:true}}),f.ask)
 assert.equal(f.count('native-stage').length,0)
 assert.equal(f.count('ask').length,0)
})
test('WebFetch binds an exact safe URL and prompt, ignores repeated and ambiguous input',async()=>{
 const f=await scopeFixture()
 const web=(input,call='test')=>({...f.web,tool_use_id:call,input:{...f.web.input,...input}})
 for(const url of ['ftp://example.test','https://person@example.test/','http://127.0.0.1/',
   'https://example.test:8443/','https://EXAMPLE.test/','https://a..test/','https://xn--foo.test/',
   'https://example.test/?a=1','https://example.test/#a','https://example.test/%2F','https://example.test/../b',
   'https://example.test/'+'a'.repeat(2049)])assert.equal(await f.run(web({url})),f.ask)
 for(const input of [{prompt:''},{prompt:'a'.repeat(4097)},{URL:'other'}])assert.equal(await f.run(web(input)),f.ask)
 assert.equal(f.count('native-stage').length,0)
 for(const e of [f.web,web({},'same'),web({url:'https://example.test/other'},'other'),
                 web({prompt:'Different question'},'new')])assert.equal(await f.run(e),f.ask)
 assert.deepEqual(f.count('native-stage').map(x=>x.call),['web','other','new'])
 assert.equal(f.count('ask').length,0)
})
test('all Desktop modes preserve host decisions without re-evaluating command or file rules',async()=>{
 for(const mode of ['default','auto','plan','acceptEdits','dontAsk','bypassPermissions']){
  const f=await scopeFixture({sessionWriteRoot:seed.cwd})
  f.host.mode={value:mode,version:7}
  for(const tool of [f.read,f.web,f.edit,f.write,f.bash,f.outside]){
   for(const origin of [{},{rule:'Bash(echo sample)'},{rule:'Bash(*)'},{hook:'external'},
     {setting:'policy'},{plugin:'other'},{ceiling:true},{isCeilingUnread:true}]){
    for(const decision of ['allow','deny']){
     const policy={decision,...origin}
     assert.equal(await f.run(tool,policy),policy)
    }
   }
  }
  assert.equal(f.count('ask').length,0)
  assert.equal(f.count('native-stage').length,0)
  assert.equal(f.count('native-persistent').length,0)
  assert.equal(f.host.writeArgs,undefined)
 }
})
test('an allow does not mask the next genuine ask for the same command',async()=>{
 const f=await scopeFixture()
 const native={decision:'allow',rule:'Bash(echo sample)'}
 assert.equal(await f.run(f.bash,native),native)
 assert.equal(await f.run({...f.bash,tool_use_id:'new'}),f.ask)
 assert.equal(f.count('native-stage').length,1)
 assert.equal(f.count('ask').length,0)
 assert.equal(await f.run({...f.outside,tool_use_id:'outside'}),f.ask)
 assert.equal(f.count('native-stage').at(-1).outsideSandbox,true)
})
test('a phone-originated task never rejects a native ask if correlation is lost',async()=>{
 for(const cause of ['detached','busy','offline','aborted','superseded']){
  const f=await nativeReviewFixture()
  assert.ok((await f.send({op:'send',text:'prompt'})).ok)
  await f.start()
  if(cause==='detached')f.api.session.root=async()=>'/another'
  if(cause==='offline')f.api.http.fetch=async()=>{throw Error('offline')}
  if(cause==='busy')f.api.state.get=async()=>{throw Error('unavailable')}
  await f.call(f.bash,async()=>{
   const next=Object.assign(f.native(async()=>f.ask),{signal:{aborted:cause==='aborted'}})
   const tool=cause==='superseded'?{...f.bash,tool_use_id:'new'}:f.bash
   assert.equal(await f.hooks['tool.check'](f.api,tool,next),f.ask)
  })
  assert.equal(f.count('ask').length,0)
 }
})
test('scope opt-ins never register a sandbox network decision or emit a review for it',async()=>{
 const f=await scopeFixture()
 const network={tool:'SandboxNetworkAccess',tool_use_id:'network',input:{hostname:'example.test'}}
 for(const decision of [{decision:'deny'},{decision:'ask'},{decision:'allow'}]){
   assert.equal(await f.run(network,decision),decision)
   assert.equal(f.count('native-stage').length,0)
   assert.equal(f.count('ask').length,0)
 }
})

test('native Manual approval stages Write, Edit and Bash only and never answers for the phone',async()=>{
 const f=await nativeReviewFixture()
 await f.start()
 for(const e of [f.write,f.edit,f.bash]){
   await f.call(e,async()=>{
     assert.equal(await f.check(e),f.ask)
     const stage=f.count('native-stage').at(-1)
     assert.equal(stage.call,e.tool_use_id)
     assert.equal(stage.tid,'round')
     assert.equal(stage.content,e.input.command||e.input.content||e.input.new_string)
     assert.equal(stage.path,e.input.file_path||seed.cwd)
     assert.equal(!!stage.command,e===f.bash)
     assert.equal(!!stage.edit,e===f.edit)
     assert.equal(stage.old,e.input.old_string)
     assert.deepEqual(f.host.writeArgs,[{plugin:'tapit-cc',key:'nativeReviewIDs'},
       {sid:'engine',id,project:'p',tid:'round',call:e.tool_use_id,version:2}])
     const h=await f.pulse()
     assert.equal(h.pendingCall,e.tool_use_id)
     assert.equal(h.turn.tid,'round')
     assert.equal(h.nativePending,true)
     assert.equal(h.nativeIdle,undefined)
     assert.deepEqual(await f.hooks['classic.PermissionRequest'](f.api,
       {tool_name:e.tool,tool_input:e.input,session_id:'engine',cwd:seed.cwd,permission_mode:'default'},f.native()),{})
     return {ref:'ok'}
   })
   assert.equal(f.host.record,null)
   assert.deepEqual(f.count('native-close').at(-1),
     {op:'native-close',sid:'engine',id,project:'p',tid:'round',call:e.tool_use_id})
   assert.equal((await f.pulse()).nativePending,undefined)
 }
 assert.equal(f.count('native-stage').length,3)
 assert.equal(f.count('native-close').length,3)
 assert.equal(f.count('ask').length,0)
})
test('additional host annotations do not escape into a native approval or affect its identity',async()=>{
 const f=await scopeFixture()
 for(const tool of [f.read,f.web,f.write,f.edit,f.bash]){
   const future={previewNote:'not part of the decision',version:5}
   const e={...tool,future,input:{...tool.input,future}}
   await f.call(e,async()=>{
     assert.equal(await f.check(e),f.ask)
     assert.equal(f.count('native-stage').at(-1).call,e.tool_use_id)
     assert.equal((await f.pulse()).nativePending,true)
   })
 }
 assert.equal(f.count('native-stage').length,5)
 assert.ok(!JSON.stringify(f.posts).includes('not part of the decision'))
})
test('case collisions and unsupported variants still cannot be represented as ordinary prompts',async()=>{
 const f=await scopeFixture()
 for(const [tool,change] of [[f.read,{offset:0}],[f.read,{limit:1}],[f.read,{pages:'1'}],
    [f.read,{Pages:'1'}],[f.edit,{replace_all:null}],[f.edit,{REPLACE_ALL:true}],
    [f.write,{append:true}],[f.write,{Content:'OTHER'}],[f.bash,{Timeout:10}],
    [f.bash,{description:1}],[f.bash,{extraPermission:true}],[f.web,{Prompt:'another'}]]){
   assert.equal(await f.run({...tool,input:{...tool.input,...change}}),f.ask)
 }
 assert.equal(f.count('native-stage').length,0)
 assert.equal(f.count('ask').length,0)
})
test('a known operation cannot be changed between classic preflight and permission reply',async()=>{
 const f=await classicReview()
 await f.call(async()=>{
   assert.equal((await f.check()).decision,'ask')
   f.tool.input.content='later'
   assert.deepEqual(await f.prompt({tool_input:{...f.tool.input}}),{})
   assert.equal(f.requests.length,0)
 })
})
test('native lost or refused registration and policy changes leave only the host decision',async()=>{
 for(const kind of ['lost','refused','changed','refused-by-host','setting','ceiling','child','moved','new-mode']){
   const f=await nativeReviewFixture()
   await f.start()
   const e=kind==='child'?{...f.write,agentId:'child'}:f.write
   const result=kind==='refused-by-host'?{decision:'deny'}:
     ['setting','ceiling'].includes(kind)?{decision:'ask',[kind]:true}:f.ask
   f.host.lost=kind==='lost'
   f.host.staged=kind!=='refused'
   if(kind==='moved')f.api.session.root=async()=>'/away'
   await f.call(e,async()=>{
     assert.equal(await f.check(e,result),result,kind)
     if(kind==='changed')f.host.mode.version=3
     if(kind==='new-mode')f.host.mode.value='plan'
     assert.equal((await f.pulse()).nativePending,undefined,kind)
     assert.equal(f.host.record,null,kind)
   })
   assert.equal(f.count('ask').length,0,kind)
   assert.equal(f.count('native-stage').length,['lost','refused','changed','new-mode'].includes(kind)?1:0,kind)
 }
})
test('native duplicate and overlapping calls are left to the desktop, including a late first reply',async()=>{
 const f=await nativeReviewFixture()
 await f.start()
 await f.call(f.write,()=>f.check(f.write))
 const second={...f.write,tool_use_id:'w2'}
 await f.call(second,()=>f.check(second))
 assert.equal(f.count('native-stage').length,1)
 let entered,release
 const wait=new Promise(r=>entered=r)
 f.host.block=()=>new Promise(r=>{release=r;entered()})
 const first=f.call(f.bash,()=>f.check(f.bash))
 await wait
 await f.call(f.edit,()=>f.check(f.edit))
 release()
 await first
 assert.equal(f.count('native-stage').length,2)
 assert.equal(f.count('native-close').length,2)
 assert.equal((await f.pulse()).nativePending,undefined)
 assert.equal(f.host.record,null)
 assert.equal(f.count('ask').length,0)
})
test('native reattachment requires a live matching engine, exact mode and an actual permission wait',async()=>{
 const ids={sid:'engine',id,project:'p',tid:'round',call:'w1',version:2}
 for(const kind of ['same','foreign-session','foreign-desktop','project','mode','ended','other-wait']){
   const record=kind==='foreign-session'?{...ids,sid:'new'}:kind==='foreign-desktop'?{...ids,id:childID}:
     kind==='project'?{...ids,project:'other'}:kind==='mode'?{...ids,version:1}:ids
   const f=await nativeReviewFixture(record)
   if(kind==='ended')f.host.status='busy'
   if(kind==='other-wait')f.host.waitingFor='user response'
   const heartbeat=await f.pulse()
   if(kind==='same'){
     assert.equal(f.count('poll').findLast(x=>x.id&&!x.nativePending),undefined)
     assert.equal(heartbeat.pendingCall,ids.call)
     assert.deepEqual(heartbeat.turn,{tid:'round',state:'running'})
     f.host.offline=true
     await f.pulse()
     f.host.offline=false
     assert.equal((await f.pulse()).nativePending,true)
   }else assert.equal(heartbeat.nativePending,undefined,kind)
   assert.equal(f.count('native-stage').length,0)
   assert.equal(f.count('ask').length,0)
   await f.hooks['turn.complete'](f.api,{turnId:'round',isAborted:true},identity)
   assert.equal(f.count('end').length,['foreign-session','foreign-desktop','project'].includes(kind)?0:1,kind)
   if(f.count('end').length)assert.equal(f.count('end')[0].turn.state,'cancelled')
   assert.equal((await f.pulse()).nativePending,undefined)
 }
})
test('a transient native read can recover only with fresh bound mode and wait evidence',async()=>{
 const ids={sid:'engine',id,project:'p',tid:'round',call:'w1',version:2}
 for(const resource of ['mode','info'])for(const retry of ['same','changed','error']){
   const f=await nativeReviewFixture(ids)
   const target=resource==='mode'?f.api.state:f.api.session
   const method=resource==='mode'?'get':'info'
   const original=target[method]
   let reads=0
   target[method]=async(...args)=>{
     if(method==='get'&&args[0].key!=='mode')return original(...args)
     if(++reads===1||retry==='error')throw Error('not ready')
     if(retry==='changed')return resource==='mode'?{version:3,value:'default'}:{state:{status:'idle'}}
     return original(...args)
   }
   const pulse=await f.pulse()
   assert.equal(!!pulse.nativePending,retry==='same',resource+retry)
   assert.equal(f.count('native-close').length,retry==='same'?0:1)
   assert.equal(f.count('native-stage').length,0)
 }
})
test('desktop wait is opt-in, works without tool roots and sends only a fresh boolean',async()=>{
 const f=await nativeReviewFixture(null,{commandRoot:'',writeRoot:'',editRoot:''})
 let state={status:'waiting',waitingFor:'permission prompt',target:'private.invalid',text:'do not copy'},reads=0
 f.api.session.info=async()=>{reads++;if(!state)throw Error('unavailable');return {state}}
 await f.start()
 assert.equal((await f.pulse()).desktopWait,undefined)
 f.state.response={desktopWait:true}
 assert.equal((await f.pulse()).desktopWait,undefined)
 assert.equal(reads,0)
 const h=await f.pulse()
 assert.equal(h.desktopWait,true)
 assert.equal(h.turn.tid,'round')
 assert.ok(!/private\.invalid|do not copy|permission prompt/.test(JSON.stringify(h)))
 for(state of [{status:'busy'},{status:'idle'},{status:'waiting',waitingFor:'question'},
     {status:'waiting'},null])assert.equal((await f.pulse()).desktopWait,undefined)
 state={status:'waiting',waitingFor:'permission prompt'}
 assert.equal((await f.pulse()).desktopWait,true)
 f.state.response={}
 await f.pulse()
 assert.equal((await f.pulse()).desktopWait,undefined)
 assert.equal(f.count('native-stage').length,0)
 assert.equal(f.count('ask').length,0)
})
test('desktop wait never crosses a turn, session or workspace change during the async read',async()=>{
 for(const change of ['turn','end','engine','root','session']){
   const f=await nativeReviewFixture()
   f.state.response={desktopWait:true}
   await f.start()
   await f.pulse()
   let begin,finish
   const entered=new Promise(r=>begin=r)
   f.api.session.info=()=>new Promise(r=>{finish=r;begin()})
   const pending=f.pulse()
   await entered
   if(change==='turn')await f.start('next')
   if(change==='end')await f.hooks['turn.complete'](f.api,{turnId:'round',answer:'done'},identity)
   if(change==='engine')f.api.session.id=async()=>'other-engine'
   if(change==='root')f.api.session.root=async()=>'/other'
   if(change==='session')await f.hooks['session.start'](f.api,{cwd:'/other'},identity)
   finish({state:{status:'waiting',waitingFor:'permission prompt'}})
   await pending
   assert.ok(f.count('poll').every(x=>x.desktopWait===undefined),change)
 }
})
test('a native call can outlive an actionable card, while an active question suppresses a desktop hint',async()=>{
 const f=await nativeReviewFixture()
 f.state.response={nativeReviews:true,desktopWait:true}
 await f.start()
 await f.pulse()
 f.host.status='waiting';f.host.waitingFor='permission prompt'
 await f.call(f.bash,async()=>{
   assert.equal(await f.check(f.bash),f.ask)
   const h=await f.pulse()
   assert.equal(h.nativePending,true)
   assert.equal(h.desktopWait,true)
   assert.equal(h.pendingCall,f.bash.tool_use_id)
   assert.equal(f.count('ask').length,0)
 })
 const q=await userQuestion()
 q.api.session.info=async()=>({state:{status:'waiting',waitingFor:'permission prompt'}})
 q.state.response={desktopWait:true}
 await q.report()
 assert.ok(await q.report())
 assert.equal(q.posts.findLast(x=>x.op==='poll').desktopWait,undefined)
 q.native({result:{answers:{}}})
 await q.completed
})
test('fresh engine reports idle without inventing a terminal turn or restoring an old card',async()=>{
 const f=await nativeReviewFixture()
 assert.equal((await f.pulse()).nativeIdle,true)
 assert.equal(f.count('end').length,0)
 assert.equal(f.count('ask').length,0)
 await f.start()
 assert.equal((await f.pulse()).nativeIdle,undefined)
})
test('an idle observation racing turn.start cannot clear the new active turn',async()=>{
 const f=await nativeReviewFixture()
 let entered,release
 const reading=new Promise(resolve=>entered=resolve)
 f.api.session.info=()=>new Promise(resolve=>{release=resolve;entered()})
 const polling=f.pulse()
 await reading
 await f.start('new')
 release({state:{status:'idle'}})
 await polling
 assert.ok(f.count('poll').every(x=>!x.nativeIdle))
 const turn=await f.pulse()
 assert.equal(turn.turn.tid,'new')
 assert.equal(turn.nativeIdle,undefined)
})

// The native Plan dialog owns the decision. The Mod reports independent
// absence evidence while it is pending and never sends plan contents.
async function exitPlanFixture(options={}) {
 const f=await settingsFixture({create:false,userPlugin:true,...options})
 const {actual,api,report,state,posts,hooks}=f
 actual.permissionMode=report.value='plan'
 const calls=[],events=[],io=[],jobs=[]
 const oldList=api.tool.list,oldFetch=api.http.fetch
 const root='/private/fixture/.claude',folder=root+'/plans',file=folder+'/private-plan.md'
 const s={tool:{name:'ExitPlanMode',inputSchema:{type:'object'}},
   check:{decision:'ask',reason:'Exit plan mode?'},arm:{armed:true},
   answer:{deny:'declined'},rows:[],home:'/private/fixture'}
 const dir=path=>({kind:'dir',isLink:false,realPath:path})
 const missing=()=>{throw Error('stat failed: ENOENT')}
 api.tool.list=async()=>[...await oldList(),...(s.tool?[s.tool]:[])]
 api.tool.check=async({tool})=>tool==='ExitPlanMode'?s.check:{decision:'allow'}
 api.tool.call=async input=>{calls.push(input);return s.answer}
 api.settings.read=async({key})=>key==='plansDirectory'?s.override:undefined
 api.env={get:async key=>key==='HOME'?s.home:key==='CLAUDE_CONFIG_DIR'?s.root:undefined}
 api.fs={
   stat:async(path,opt)=>{io.push(['stat',path,opt]);return s.stat?s.stat(path):dir(path)},
   list:async path=>{io.push(['list',path]);return s.rows}
 }
 api.clock.after=(delay,cb)=>{jobs.push({delay,cb})}
 api.http.fetch=async(url,opts)=>{
   if(!url.startsWith('http://localhost/plan/'))return oldFetch(url,opts)
   const op=url.slice('http://localhost/'.length)
   events.push({op,...JSON.parse(opts.body)})
   return {ok:true,text:JSON.stringify(op==='plan/arm'?await (s.onArm?s.onArm():s.arm):{})}
 }
 const note=(detail={},changes={})=>{
   const event={type:'plan_mode',origin:{kind:'engine'},detail:{planFilePath:file,hasPlan:false,...detail},...changes}
   assert.equal(hooks['prompt.attachment'](api,event,identity),event)
 }
 const request=cmd=>f.send({op:'exitPlan',version:7,key:firstKey,...cmd})
 const dispatch=()=>jobs.shift()?.cb()
 const mode=async()=>{
   const start=posts.length
   await state.poll()
   return posts.slice(start).find(x=>x.op==='poll')?.mode
 }
 const open=async()=>{
   let notify,finish
   const started=new Promise(resolve=>notify=resolve)
   s.answer=new Promise(resolve=>finish=resolve)
   await request()
   const call=api.tool.call
   api.tool.call=input=>{notify();return call(input)}
   const task=dispatch()
   assert.ok(task)
   await Promise.race([started,task])
   assert.equal(calls.length,1,'native dialog did not open')
   return async(answer={deny:'declined'})=>{finish(answer);await task}
 }
 return {...f,s,calls,events,io,jobs,root,folder,file,dir,missing,note,request,dispatch,mode,open}
}

test('Plan exit offers only an idle, verified native Desktop dialog',async()=>{
 const f=await exitPlanFixture()
 assert.deepEqual(await f.mode(),{value:'plan',version:7,canExit:true})
 assert.deepEqual(f.io,[])
 assert.deepEqual(f.calls,[])
 for(const settings of [{userPlugin:false},{desktopModes:false}]){
   const g=await exitPlanFixture(settings)
   assert.equal((await g.mode())?.canExit,undefined)
   assert.equal(g.hooks['prompt.attachment'],undefined)
   await g.request()
   assert.deepEqual(g.jobs,[])
 }
 for(const patch of [{decision:'deny'},{decision:'allow'},{reason:'other'},{rule:'ExitPlanMode'},
     {setting:'policy'},{hook:'PreToolUse'},{plugin:'other'},{ceiling:true},{isCeilingUnread:true}]){
   const g=await exitPlanFixture()
   Object.assign(g.s.check,patch)
   assert.equal((await g.mode())?.canExit,undefined)
   await g.request()
   await g.dispatch()
   assert.deepEqual(g.calls,[])
   assert.ok(!g.events.some(e=>e.op==='plan/arm'))
 }
 for(const patch of [null,{mcp:true},{plugin:'other'},{inputSchema:{required:['plan']}}]){
   f.s.tool=patch&&{name:'ExitPlanMode',...patch}
   assert.equal((await f.mode())?.canExit,undefined)
 }
})

test('Plan exit reuses only a short-lived, idle menu hint, never the check for a real dialog',async()=>{
 const f=await exitPlanFixture()
 let now=1735689600123,checks=0
 f.api.clock.now=async()=>now
 const check=f.api.tool.check
 f.api.tool.check=async v=>{
   if(v.tool==='ExitPlanMode')checks++
   return check(v)
 }
 for(let i=0;i<3;i++)assert.equal((await f.mode()).canExit,true)
 assert.equal(checks,1)
 now+=1000
 assert.equal((await f.mode()).canExit,true)
 assert.equal(checks,2)
 f.report.version++
 assert.equal((await f.mode()).canExit,true)
 assert.equal(checks,3)
 f.note()
 assert.equal((await f.mode()).canExit,true)
 assert.equal(checks,4)
 f.s.check={decision:'deny'}
 await f.request({version:f.report.version})
 await f.dispatch()
 assert.ok(checks>=5)
 assert.deepEqual(f.calls,[])
 assert.deepEqual(f.events,[{op:'plan/done',sid:'engine',id,project:'p',key:firstKey,ok:false}])
 assert.equal((await f.mode()).canExit,undefined)
})
test('Plan exit waits for a separate dispatch and bridge arm, reads the host mode after completion',async()=>{
 for(const outcome of ['declined','error','success']){
   const f=await exitPlanFixture()
   const scope={sid:'engine',id,project:'p',key:firstKey}
   await f.request()
   assert.equal(f.jobs.length,1)
   assert.ok(f.jobs[0].delay>0)
   assert.equal(f.events.length,0)
   assert.equal(f.calls.length,0)
   f.s.answer=outcome==='success'?{result:{message:'private-result'}}:
     outcome==='error'?{isError:true}:{deny:'declined'}
   await f.dispatch()
   assert.deepEqual(f.calls,[{tool:'ExitPlanMode'}])
   assert.deepEqual(f.events,[{op:'plan/arm',...scope},{op:'plan/done',...scope,ok:outcome==='success'}])
   const snapshot=await f.mode()
   assert.equal(snapshot.value,'plan')
   assert.equal(snapshot.exitKey,undefined)
   if(outcome==='success'){
     f.actual.permissionMode=f.report.value='acceptEdits'
     f.report.version++
     const observed=await f.mode()
     assert.equal(observed.value,'acceptEdits')
     assert.equal(observed.version,8)
     assert.equal(observed.exitKey,undefined)
   }
   assert.deepEqual(f.changes,[])
   assert.equal(f.state.args,null)
   assert.ok(!f.posts.some(e=>e.op==='ack'))
 }
})

test('Plan exit rechecks the session, version, policy and arm before calling the native tool',async()=>{
 for(const scenario of ['wrong-id','wrong-engine','old-version','moved','busy','archived','row-mode',
     'arm-refused','arm-missing','arm-failed','arm-race','version-race','policy-race','engine-race','empty-key','bad-key','wrong-version-key']){
   const f=await exitPlanFixture()
   const command={'wrong-id':{id:childID},'wrong-engine':{sid:'other'},'old-version':{version:6},'empty-key':{key:''},
     'bad-key':{key:firstKey.toUpperCase()},'wrong-version-key':{key:firstKey.replace('4000','1000')}}
   await f.request(command[scenario])
   if(command[scenario])assert.equal((await f.mode())?.exitKey,undefined,scenario)
   if(scenario==='moved')f.api.session.root=async()=>'/other'
   if(scenario==='busy')f.actual.isRunning=true
   if(scenario==='archived')f.actual.isArchived=true
   if(scenario==='row-mode')f.actual.permissionMode='default'
   f.s.onArm=async()=>{
     if(scenario==='arm-refused')return {armed:false}
     if(scenario==='arm-missing')return {}
     if(scenario==='arm-failed')throw Error('socket unavailable')
     if(scenario==='arm-race')await f.hooks['turn.start'](f.api,{turnId:'busy',text:'new'},identity)
     if(scenario==='version-race')f.report.version++
     if(scenario==='policy-race')f.s.check={decision:'deny'}
     if(scenario==='engine-race')f.api.state.get=async()=>{f.api.session.id=async()=>'other';return f.report}
     return {armed:true}
   }
   await f.dispatch()
   assert.deepEqual(f.calls,[],scenario)
   assert.ok(!f.events.some(e=>e.ok),scenario)
   assert.deepEqual(f.changes,[],scenario)
 }
})

test('Plan exit keeps polling but blocks overlapping commands and the generic mode setter',async()=>{
 const f=await exitPlanFixture()
 const finish=await f.open()
 assert.deepEqual(await f.mode(),{value:'plan',version:7,exitKey:firstKey,noPlan:true})
 for(const cmd of [{op:'send',text:'later'},{op:'create',project:'p',text:'later'},
     {op:'desktopMode',mode:'auto',version:7},{op:'enterPlan',version:7}]){
   assert.equal((await f.send(cmd)).ok,false)
 }
 await f.request({key:'11111111-2222-4333-8444-555555555555'})
 assert.equal(f.calls.length,1)
 assert.equal(f.jobs.length,0)
 assert.equal(f.state.args,null)
 f.report.version++
 assert.equal((await f.mode()).exitKey,undefined)
 await finish()
 // Even outside a pending dialog a stale desktopMode must not skip native review.
 await f.send({op:'desktopMode',mode:'acceptEdits',version:8})
 await f.dispatch()
 assert.deepEqual(f.changes,[])
})

test('Plan exit distinguishes empty storage from failed or redirected lookups',async()=>{
 const f=await exitPlanFixture()
 const finish=await f.open()
 const {s,root,folder,dir,missing}=f
 const check=async expected=>assert.equal((await f.mode()).noPlan,expected)
 s.stat=p=>p===folder?missing():dir(p)
 await check(true)
 s.stat=null
 await check(true)
 for(const rows of [[{name:'private-marker'}],null,{},['']]){
   s.rows=rows
   await check(false)
 }
 s.rows=[]
 for(const val of ['alternate','',null,42]){
   s.override=val
   await check(false)
 }
 s.override=undefined
 s.root='relative'
 await check(false)
 s.root=root
 s.home=undefined
 await check(true)
 for(const target of [folder,root]){
   for(const item of [{isLink:true},{realPath:'/other'},{kind:'file'}]){
     s.stat=p=>p===target?{...dir(p),...item}:dir(p)
     await check(false)
   }
   s.stat=p=>{if(p===target)throw Error('stat failed: EACCES');return dir(p)}
   await check(false)
 }
 s.stat=null
 f.api.fs.list=async()=>{throw Error('denied')}
 await check(false)
 assert.ok(f.io.filter(([op])=>op==='stat').every(([,path,opt])=>opt?.resolve&&[root,folder].includes(path)))
 assert.doesNotMatch(JSON.stringify([f.posts,f.events]),/private-marker|private\/fixture/)
 await finish()
})

test('Plan exit uses a current main-loop reminder only as a file locator',async()=>{
 const f=await exitPlanFixture()
 const finish=await f.open()
 const {s,file,dir,missing}=f
 s.rows=[{name:'unrelated'}]
 s.stat=p=>p===file?missing():dir(p)
 for(const patch of [{agentId:'child'},{origin:{kind:'plugin'}}]){
   f.note({},patch)
   assert.equal((await f.mode()).noPlan,false)
 }
 f.note()
 assert.equal((await f.mode()).noPlan,true)
 for(const item of [{kind:'file',size:0},{kind:'dir'},{kind:'other',isLink:true},null]){
   s.stat=p=>p===file?item:dir(p)
   assert.equal((await f.mode()).noPlan,false)
 }
 s.stat=p=>p===file?missing():dir(p)
 for(const detail of [{hasPlan:true},{hasPlan:undefined},{planFilePath:'relative.md'},{planFilePath:'/tmp/invalid'}]){
   f.note(detail)
   assert.equal((await f.mode()).noPlan,false)
 }
 f.note({},{type:'plan_mode_reentry'})
 assert.equal((await f.mode()).noPlan,false)
 f.note()
 f.note({},{type:'plan_mode_exit'})
 assert.equal((await f.mode()).noPlan,false)
 assert.doesNotMatch(JSON.stringify([f.posts,f.events]),/private-plan|unrelated/)
 await finish()
})

test('Plan exit drops evidence changed while the final metadata read is pending',async()=>{
 for(const scenario of ['reminder','session','new-turn']){
   const f=await exitPlanFixture()
   const finish=await f.open()
   let roots=0
   f.s.stat=async path=>{
     if(path===f.root&&++roots===2){
       if(scenario==='reminder')f.note({hasPlan:true})
       if(scenario==='session')f.api.session.id=async()=>'other'
       if(scenario==='new-turn')await f.hooks['turn.start'](f.api,{turnId:'new',text:'new'},identity)
     }
     return f.dir(path)
   }
   const evidence=await f.mode()
   assert.ok(roots>=2)
   assert.notEqual(evidence?.noPlan,true,scenario)
   await finish()
 }
})

test('Plan exit retires queued work and late host replies across a new session.start',async()=>{
 for(const alreadyOpen of [true,false]){
   const f=await exitPlanFixture()
   const finish=alreadyOpen?await f.open():null
   if(!alreadyOpen)await f.request()
   f.api.session.id=async()=>'replacement'
   await f.hooks['session.start'](f.api,{cwd:seed.cwd},identity)
   await f.state.poll()
   if(finish)await finish({result:{message:'old'}})
   else await f.dispatch()
   assert.equal(f.calls.length,alreadyOpen?1:0)
   assert.ok(!f.events.some(e=>e.op==='plan/done'))
   const fresh=await f.mode()
   assert.equal(fresh.exitKey,undefined)
   assert.equal(fresh.noPlan,undefined)
 }
})

// A native command can return before Desktop admits the turn. Drive each
// callback separately to check that no user content is sent twice.
async function effortFixture(level='high',options={}){
 const f=await nativeFixture(options)
 const {api,hooks,actual,posts,state}=f
 const from=level==='high'?0:1,model=nativeIds[1-from]
 actual.model=f.row.value=nativeIds[from]
 const name='tapit-cc:effort-'+level,marker='TAPIT-'+firstKey
 const text='  例子 🎯\r\n\t! @ '+String.fromCharCode(96)+' $ARGUMENTS | <> ;  \n'
 const args=marker+' '+text,origin={kind:'plugin',name:'tapit-cc'}
 const cmd={op:'send',text,key:firstKey,model,effort:level}
 const prompt={origin,text:'/'+name+' '+args,command:{name,args:args.trim()}}
 const calls=[],steps=[]
 const entry={source:'plugin',plugin:origin.name,name}
 api.command={list:async()=>[entry],run:async x=>{calls.push(x)}}
 const submit=(e=prompt)=>hooks['prompt.submit'](api,e,identity)
 const append=(door,body,next=identity)=>hooks['session.append'](api,{
   origin,door,uuid:'row-'+door,message:{type:'user',role:'user',isMeta:door==='prompt',content:[{type:'text',text:body}]}
 },next)
 const command='<command-message>'+name+'</command-message>\n<command-name>/'+name+'</command-name>\n<command-args>'+args.trim()+'</command-args>'
 const template='Base directory for this skill: /test/skills/effort-'+level+'\n\n'+marker+'\n'
 async function rows(render=false,save=identity){
   const skill={skill:name,source:'plugin',pluginName:origin.name,text:template,
     frontmatter:{effort:level,'disable-model-invocation':true}}
   const meta=render?(await hooks['skill.prompt'](api,skill,identity)).text:template
   const user=await append('command',command,save)
   const extra=await append('prompt',meta)
   for(const row of [user,extra])state.rows.push({role:'user',uuid:row.uuid,text:row.message.content[0].text})
 }
 const start=(turnId='mobile',body=text)=>hooks['turn.start'](api,{turnId,text:body},identity)
 async function step(change={}){
   async function* invoke(e){steps.push(e);yield {kind:'text',text:'ok'}}
   const request={turnId:'mobile',index:0,model:actual.model,effort:level,...change}
   for await(const _ of hooks['turn.step'](api,request,invoke)){}
 }
 const complete=turnId=>hooks['turn.complete'](api,{turnId,answer:'ok'},identity)
 const acks=()=>posts.filter(x=>x.op==='ack'&&x.key===cmd.key).map(x=>x.ok)
 return {...f,cmd,entry,calls,steps,submit,prompt,rows,start,step,complete,acks,args}
}

test('effort skill pins either inherited level for one cross-model turn and preserves a single original user row',async()=>{
 for(const level of ['high','medium'])for(const render of [true,false]){
   const f=await effortFixture(level),{cmd,state,actual}=f
   const sample=await f.sample()
   assert.ok(sample.models.find(m=>m.id===cmd.model).efforts.includes(level))
   assert.equal(sample.modelState.startExtra,undefined)
   await f.send(cmd)
   assert.deepEqual(f.calls,[{command:f.entry.name,args:f.args}])
   assert.equal(state.args,null)
   assert.equal(await f.submit(),f.prompt)
   assert.ok((await f.submit()).drop)
   await f.rows(render)
   assert.equal(state.rows[0].text,cmd.text)
   assert.ok(!state.rows[1].text.trim())
   await f.start()
   assert.deepEqual(f.acks(),[])
   await f.step()
   await f.step({index:1})
   await state.scheduled()
   assert.deepEqual(f.acks(),[true])
   await f.complete('mobile')
   await f.start('local','next')
   await f.step({turnId:'local'})
   await f.complete('local')
   assert.deepEqual(f.steps.map(e=>[e.model,e.effort]),[[cmd.model,level],[cmd.model,level],[actual.model,level]])
   const history=await f.send({op:'history',limit:10})
   assert.deepEqual(history.page.entries.map(e=>e.text),[cmd.text])
   assert.equal(actual.effort,undefined)
   assert.deepEqual(f.changes,[])
   const wire=JSON.stringify([f.steps,f.posts],(key,value)=>key==='key'?undefined:value)
   for(const hidden of [firstKey,'TAPIT-',f.entry.name,'Base directory for this skill:','row-command','row-prompt'])
     assert.ok(!wire.includes(hidden),hidden)
 }
})

test('effort skill never falls back to a plain prompt when the matching command or selection is unavailable',async()=>{
 for(const why of ['missing','wrong-plugin','built-in','ambiguous','lookup-error','limit','stale-key','run-error']){
   const f=await effortFixture('high',why==='limit'?{settings:{maxEffortLevel:'medium'}}:{})
   const {entry,api,cmd}=f
   const sample=await f.sample()
   if(why==='limit')assert.ok(!sample.models.find(m=>m.id===cmd.model).efforts.includes(cmd.effort))
   else assert.ok(sample.models.find(m=>m.id===cmd.model).efforts.includes(cmd.effort))
   if(why==='missing')api.command.list=async()=>[]
   if(why==='wrong-plugin')api.command.list=async()=>[{...entry,plugin:'another'}]
   if(why==='built-in')api.command.list=async()=>[{...entry,source:'builtin'}]
   if(why==='ambiguous')api.command.list=async()=>[entry,{...entry}]
   if(why==='lookup-error')api.command.list=async()=>{throw Error('unavailable')}
   if(why==='stale-key')cmd.key='invalid'
   if(why==='run-error')api.command.run=async()=>{throw Error('not loaded')}
   await f.send(cmd)
   await f.state.scheduled?.()
   assert.deepEqual(f.acks(),[false],why)
   assert.equal(f.state.args,null)
   assert.deepEqual(f.calls,[])
   assert.deepEqual(f.changes,[])
 }
})

test('effort skill leaves same-model, noncolliding and explicitly configured selections on the usual prompt path',async()=>{
 for(const which of ['same','noncolliding','explicit','different-level']){
   const f=await effortFixture('high',which==='explicit'?{effort:'high'}:{})
   if(which==='same')f.cmd.model=f.actual.model
   if(which==='noncolliding')f.cmd.model=nativeIds[2]
   if(which==='different-level')f.cmd.effort='low'
   await f.send(f.cmd)
   assert.deepEqual(f.acks(),[true],which)
   assert.deepEqual(f.state.args,{text:f.cmd.text,asUser:true})
   assert.deepEqual(f.calls,[])
 }
})

test('effort skill refusal or expiry cannot accept a late command or consume the next desktop message',async()=>{
 for(const blocked of [false,true]){
   const f=await effortFixture()
   await f.send(f.cmd)
   const spoof={...f.prompt,origin:{kind:'user'}}
   assert.equal(await f.submit(spoof),spoof)
   assert.ok((await f.submit({...f.prompt,text:f.prompt.text+'!'})).drop)
   if(blocked)assert.equal(await f.submit(),f.prompt)
   assert.deepEqual(f.acks(),[])
   await f.state.scheduled()
   await f.state.scheduled()
   assert.ok((await f.submit()).drop)
   await f.start('local','desktop')
   await f.step({turnId:'local'})
   assert.deepEqual(f.acks(),[false])
   assert.deepEqual(f.steps.map(e=>e.model),[f.actual.model])
   assert.equal(f.calls.length,1)
 }
})

test('effort skill with unconfirmed input, stale session or mismatched initial step never calls the model',async()=>{
 for(const why of ['changed-uuid','text','effort','index','session']){
   const f=await effortFixture()
   await f.send(f.cmd)
   await f.submit()
   await f.rows(false,why==='changed-uuid'?x=>({...x,uuid:'other'}):identity)
   await f.start('mobile',why==='text'?'changed':f.cmd.text)
   if(why==='session')f.api.session.id=async()=>'other'
   await f.step(why==='index'?{index:1}:why==='effort'?{effort:'low'}:{})
   await f.state.scheduled()
   assert.deepEqual(f.steps,[],why)
   assert.deepEqual(f.acks(),[false],why)
 }
})


test('effort skill that resumes after the deadline cannot reach the original model or expose the command envelope',async()=>{
 for(const beforeAppend of [true,false]){
   const f=await effortFixture()
   await f.send(f.cmd)
   await f.submit()
   if(beforeAppend)await f.state.scheduled()
   await f.rows()
   if(!beforeAppend)await f.state.scheduled()
   const text=f.state.rows[0].text
   assert.equal(text===f.cmd.text,!beforeAppend)
   assert.ok(!f.state.rows[1].text.trim())
   await f.start('mobile',text)
   await f.step()
   await f.complete('mobile')
   await f.state.scheduled()
   assert.deepEqual(f.steps,[])
   assert.deepEqual(f.acks(),[false])
   const history=await f.send({op:'history',limit:10})
   const visible=JSON.stringify([history.page,f.state.rows])
   for(const x of [firstKey,'TAPIT-',f.entry.name,'<command-args>','Base directory for this skill:'])
     assert.ok(!visible.includes(x),x)
   await f.start('local','next')
   await f.step({turnId:'local'})
   assert.deepEqual(f.steps.map(x=>x.model),[f.actual.model])
 }
})

test('effort skill does not retry or send after a lost or retired acknowledgement',async()=>{
 for(const response of [{ok:false},{ok:true,text:'{"retire":true}'}]){
   const f=await effortFixture()
   const fetch=f.api.http.fetch
   f.api.http.fetch=async(url,options)=>{
     const result=await fetch(url,options)
     return url.endsWith('/ack')?response:result
   }
   await f.send(f.cmd)
   await f.submit()
   await f.rows()
   await f.start()
   await f.step()
   await f.step({index:1})
   await f.state.scheduled()
   assert.deepEqual(f.acks(),[true]) // one attempted acknowledgement, no contradictory retry
   assert.deepEqual(f.steps,[])
   assert.equal(f.calls.length,1)
   assert.equal(f.state.args,null)
 }
})

test('an expired skill held by an outside native hook never creates a command row or replays its decision',async()=>{
 const f=await effortFixture()
 await f.send(f.cmd)
 await f.submit()
 const original={prompt:f.prompt.text,session_id:'engine',cwd:seed.cwd}
 const r=await f.hooks['classic.UserPromptSubmit'](f.api,original,async()=>{await f.state.scheduled();return {}})
 assert.match(r.block,/expired/)
 assert.deepEqual(f.acks(),[false])
 assert.equal(f.steps.length,0)
 assert.equal(f.state.rows.length,0)
 const another={...original,prompt:'desktop input'}
 const previous={block:'native rejection'}
 assert.equal(await f.hooks['classic.UserPromptSubmit'](f.api,another,async()=>previous),previous)
})

test('a simultaneous history refresh cannot reject a valid remote native prompt or reuse a stale identity',async()=>{
 for(const outcome of ['same','moved','error','different-engine','different-room']){
   const f=await nativeReviewFixture()
   const accepted=await f.send({op:'send',key:'send',text:'prompt'})
   assert.equal(accepted.ok,true)
   await f.start()
   let entered,release
   const started=new Promise(resolve=>entered=resolve)
   const held=new Promise(resolve=>release=resolve)
   const mcp=f.api.mcp.call
   f.api.mcp.call=async(group,op,args)=>{
     if(op!=='get_session')return mcp(group,op,args)
     entered()
     await held
     if(outcome==='error')throw Error('offline')
     if(outcome==='different-engine')f.api.session.id=async()=>'new-engine'
     const row=outcome==='moved'?{...seed,cwd:'/wrong'}:outcome==='different-room'?{...seed,sessionId:childID}:seed
     return {content:[],structuredContent:row}
   }
   const page=f.send({op:'history',key:'page',limit:5})
   await started
   let decision
   const call=f.call(f.bash,async()=>{
     decision=await f.check(f.bash)
     return {ref:'receipt',isError:true}
   })
   await new Promise(resolve=>setImmediate(resolve))
   assert.equal(f.count('native-stage').length,0)
   release()
   await Promise.all([page,call])
   assert.equal(decision,f.ask,outcome)
   assert.equal(f.count('native-stage').length,outcome==='same'?1:0,outcome)
   assert.equal(f.count('ask').length,0)
 }
})

test('Magpie aliases retain the desktop route and obey native effort ceilings before gateway intersection',async()=>{
 const a='mythos-magpie-1234567890[1m]',b='mythos-magpie-9876543210'
 const diagnostic='Unknown model "/". Available: '+[a,b,'unrelated-route'].map(v=>JSON.stringify(v)).join(', ')+'.'
 const f=await nativeFixture({effort:'high',diagnostic,settings:{maxEffortLevel:'xhigh',modelSettings:{'mythos-magpie-1234567890':{maxEffortLevel:'high'}}}})
 f.actual.model=f.row.value=a
 const sample=await f.sample()
 assert.equal(sample.modelState.firstGate,true)
 assert.equal(sample.modelState.writable,true)
 assert.deepEqual(sample.startModels.map(v=>[v.id,v.efforts.join()]),[[a,'low,medium,high'],[b,'low,medium,high,xhigh'],['unrelated-route','']])
 assert.deepEqual(f.changes,[])
})

test('direct Magpie deployments use verified local levels only for this picker, never as a source of extra IDs',async()=>{
 const active='mythos-magpie-1234567890[1m]',id='workbuddy/claude-opus-5-5[1m]'
 const f=await nativeFixture({effort:'high',diagnostic:'not available',settings:{maxEffortLevel:'xhigh',modelSettings:{[id]:{maxEffortLevel:'high'}}}})
 f.actual.model=f.row.value=active
 f.row.options=[active,id,'vendor/other']
 const before=await f.sample()
 assert.deepEqual(before.models.find(m=>m.id===id).efforts,[])
 f.state.response={gatewayLevels:{[id]:['medium','high','xhigh','max'],'vendor/not-offered':['high']}}
 await f.sample()
 const ready=await f.sample()
 assert.deepEqual(ready.models.map(m=>m.id),f.row.options)
 assert.deepEqual(ready.models.find(m=>m.id===id).efforts,['medium','high'])
 assert.equal(ready.modelState.firstGate,true)
 assert.deepEqual(ready.startModels.map(m=>m.id),[active,id])
 assert.deepEqual(ready.gatewayLevels,[id])
 assert.deepEqual(ready.models.find(m=>m.id==='vendor/other').efforts,[])
 assert.equal((await f.send({op:'send',model:id,effort:'xhigh',text:'too high'})).ok,false)
 f.state.response={}
 await f.sample()
 const expired=await f.sample()
 assert.deepEqual(expired.models.find(m=>m.id===id).efforts,[])
 assert.equal(expired.gatewayLevels,undefined)
 assert.deepEqual(expired.startModels.map(m=>m.id),[active])
})

test('a verified gateway first pick still needs the child picker, local ceiling and matching native readback',async()=>{
 const active='mythos-magpie-1234567890[1m]',route='workbuddy/claude-opus-5-5[1m]'
 for(const scenario of ['match','no-claim','wrong-id','not-offered','restricted','ignored','denied']){
   const f=await nativeFixture({diagnostic:'not available',effort:'low',ignore:scenario==='ignored',
     settings:{maxEffortLevel:scenario==='restricted'?'high':'max'}})
   f.actual.model=f.row.value=active
   f.row.options=scenario==='not-offered'?[active]:[active,route]
   const claim={model:route,effort:'xhigh'}
   if(scenario!=='no-claim')claim.gateway=scenario==='wrong-id'?active:route
   let released=0
   const post=f.api.http.fetch
   f.api.http.fetch=async(url,options)=>{
     if(!url.includes('/first/'))return post(url,options)
     const result=obj=>({ok:true,text:JSON.stringify(obj)})
     if(url.endsWith('/claim'))return result(claim)
     if(url.endsWith('/cancel'))return result({})
     assert.ok(url.endsWith('/release'))
     released++
     assert.deepEqual(JSON.parse(options.body).modelState,{model:route,effort:'xhigh'})
     return result({text:'unique original prompt'})
   }
   if(scenario==='denied')f.api.tool.check=async()=>({decision:'deny'})
   const e={origin:{kind:'sdk'},text:'[Tapit start '+firstKey+']'}
   const answer=await f.hooks['prompt.submit'](f.api,e,identity)
   assert.equal(released,scenario==='match'?1:0,scenario)
   if(scenario==='match')assert.equal(answer.text,'unique original prompt')
   else assert.ok(answer.drop,scenario)
 }
})

test('qualified Magpie Claude IDs survive discovery, first-turn offers and per-message effort selection',async()=>{
 const opus='magpie-1234567890.anthropic.claude-opus-5-5[1m]'
 const sonnet='magpie-2345678901.anthropic.claude-sonnet-5-5'
 const current='mythos-magpie-1234567891[1m]'
 const ids=[current,opus,sonnet,'magpie-3456789012.anthropic.claude-haiku-5-5[1m]']
 const rejected=[opus+'[1m]',opus+'/other',opus.replace('anthropic','other'),sonnet+'.example',sonnet+'?key=test']
 const diagnostic='Unknown model "/". Available: '+[...ids,...rejected].map(v=>JSON.stringify(v)).join(', ')+'.'
 for(const active of [current,opus]){
   const f=await nativeFixture({effort:'high',diagnostic,settings:{modelSettings:{[sonnet]:{maxEffortLevel:'high'}}}})
   f.actual.model=f.row.value=active
   const sample=await f.sample()
   assert.equal(sample.modelState.model,active)
   assert.equal(sample.modelState.firstGate,true)
   assert.equal(f.state.probes,1)
   for(const menu of [sample.models,sample.startModels]){
     assert.deepEqual(menu.map(row=>row.id).sort(),[...ids].sort())
     assert.deepEqual(menu.find(m=>m.id===opus).efforts,['low','medium','high','xhigh','max'])
     assert.deepEqual(menu.find(m=>m.id===sonnet).efforts,['low','medium','high'])
   }
   assert.ok(!(await f.send({op:'send',text:'not offered',model:sonnet,effort:'max'})).ok)
   assert.ok((await f.send({op:'send',text:'accepted',model:opus,effort:'xhigh'})).ok)
   const used=[]
   await f.hooks['turn.start'](f.api,{turnId:'one',text:'accepted'},identity)
   async function* run(step){used.push(step.model,step.effort);yield {kind:'text',text:'ok'}}
   for await(const _ of f.hooks['turn.step'](f.api,{turnId:'one',index:0,model:active,effort:'high'},run)){}
   assert.deepEqual(used,[opus,'xhigh'])
   assert.deepEqual(f.changes,[])
 }
})

test('Desktop bypass keeps the native answer for local and phone prompts with no second Tapit review',async()=>{
 for(const remote of [false,true]){
  const f=await nativeReviewFixture()
  f.host.mode={value:'bypassPermissions',version:3}
  if(remote)assert.ok((await f.send({op:'send',text:'prompt'})).ok)
  await f.start()
  for(const native of [{decision:'allow'},{decision:'ask'},{decision:'deny',reason:'host policy'},{decision:'ask',ceiling:true},{decision:'ask',hook:'policy'}]){
   for(const tool of [f.write,f.edit,f.bash,{...f.bash,input:{command:'echo one && echo two'}},{...f.bash,input:{command:'echo "two words"',run_in_background:true}}]){
    assert.equal(await f.check(tool,native),native)
   }
  }
  assert.equal(f.count('ask').length,0)
  assert.equal(f.count('native-stage').length,0)
 }
})
test('unrepresentable command shapes remain a Desktop decision on phone-originated turns',async()=>{
 const f=await nativeReviewFixture()
 assert.ok((await f.send({op:'send',text:'prompt'})).ok)
 await f.start()
 for(const input of [{command:'echo a && echo b'},{command:'echo "x" | cat'},{command:'echo x',run_in_background:true},{command:'echo x',extraPermission:true}]){
  for(const answer of [{decision:'ask'},{decision:'deny'},{decision:'allow'}])assert.equal(await f.check({...f.bash,input},answer),answer)
 }
 assert.equal(f.count('ask').length,0)
})
test('a running Desktop picker retains its verified Magpie ceilings without issuing a new validation',async()=>{
 const a='mythos-magpie-1234567890[1m]',b='mythos-magpie-9876543210'
 const diagnostic='Unknown model "/". Available: '+[a,b].map(v=>JSON.stringify(v)).join(', ')+'.'
 const f=await nativeFixture({effort:'high',diagnostic,settings:{maxEffortLevel:'high'}})
 f.actual.model=f.row.value=a
 const before=await f.sample()
 await f.hooks['turn.start'](f.api,{text:'x',turnId:'busy'},identity)
 f.api.clock.now=async()=>12345678+360000
 const after=await f.sample()
 assert.deepEqual(after.models,before.models)
 assert.equal(f.state.probes,1)
 assert.equal(after.startModels.length,0)
})

test('only an actual timed-out, unresolved classic prompt can offer a fresh request',async()=>{
 for(const cause of ['timeout','throw','other-session','other-prompt','other-input','aborted','later-tool','no-batch','tool-success']){
   const f=await fixture()
   const {api,hooks,state,posts}=f
   api.session.root=async()=>seed.cwd
   state.response={reviewPrompts:true}
   await state.poll()
   const meta={cwd:seed.cwd,prompt_id:'req',session_id:'engine',permission_mode:'default'}
   const native=fn=>Object.assign(fn,{origin:{plugin:'engine'}})
   await hooks['classic.UserPromptSubmit'](api,meta,native(async()=>({})))
   await hooks['turn.start'](api,{turnId:'t',text:'prompt'},identity)
   const e={tool:'Write',tool_use_id:'w',input:{file_path:seed.cwd+'/test.txt',content:'sample'}}
   const request={...meta,tool_name:e.tool,tool_input:{...e.input}}
   const fetch=api.http.fetch
   let asks=0
   api.http.fetch=async(url,options)=>{
     if(!url.endsWith('/ask'))return fetch(url,options)
     if(++asks===1)return {ok:true,text:JSON.stringify({token:reviewToken,choice:'wait',tid:'t',call:'w',sid:'engine'})}
     const event={...request}
     if(cause==='other-session')event.session_id='another'
     if(cause==='other-prompt')event.prompt_id='another'
     if(cause==='other-input')event.tool_input={...e.input,content:'different'}
     const next=Object.assign(native(async()=>({})),{error:{kind:cause==='throw'?'throw':'timeout'}})
     assert.deepEqual(await hooks['classic.PermissionRequest.catch'](api,event,next),{})
     return {ok:false,status:409}
   }
   await hooks['tool.call'](api,e,native(async()=>{
     await hooks['classic.PreToolUse'](api,e,native(async()=>({})))
     assert.equal((await hooks['tool.check'](api,e,native(async()=>({decision:'ask'})))).decision,'ask')
     assert.equal(asks,0)
     assert.deepEqual(await hooks['classic.PermissionRequest'](api,request,native(async()=>({}))),{})
     return {ref:'native',isError:cause!=='tool-success'}
   }))
   assert.equal(asks,2)
   if(cause!=='no-batch')await hooks['classic.PostToolBatch'](api,{tool_calls:[{tool_name:e.tool,tool_use_id:e.tool_use_id}]},identity)
   if(cause==='later-tool')await hooks['tool.call'](api,{...e,tool_use_id:'next'},native(async()=>({result:{}})))
   await hooks['turn.complete'](api,{turnId:'t',answer:'done',isAborted:cause==='aborted'},identity)
   assert.equal(!!posts.findLast(x=>x.op==='end').turn.approvalExpired,cause==='timeout',cause)
   if(cause==='timeout'){
     const cmd={op:'continue',tid:'t'}
     assert.ok((await f.send(cmd)).ok)
     assert.match(state.args.text,/request fresh approval/)
     assert.ok(!(await f.send(cmd)).ok)
   }
 }
})

// Drive the installed module through both the Desktop parent and the first
// SDK prompt of a separate child. The recorded RPCs contain only test data.
const markerPrompt={origin:{kind:'sdk'},text:'[Tapit start '+firstKey+']'}
test('a native worktree request carries only the marker, is verified before detach and cannot fall back to cwd',async()=>{
 const path='/work/lab/.claude/worktrees/new'
 for(const scenario of ['ok','missing','not linked','same path','moved','changed at verify','no gate','no discovery']){
   const f=await nativeFixture({discoverProjects:scenario!=='no discovery',effort:'high'})
   const {api,state}=f,post=api.http.fetch,call=api.mcp.call
   const start={key:firstKey,op:'create',firstGate:scenario!=='no gate',project:'p',
     worktree:{base:'release/test',revision:'a'.repeat(40)}}
   const sample=await f.sample()
   assert.equal(!!sample.modelState.worktree,scenario!=='no discovery')
   const order=[]
   api.http.fetch=async(url,o)=>{
     const result=await post(url,o)
     if(url.endsWith('/first/worktree')){
       order.push('verify')
       if(scenario==='changed at verify')state.child.cwd=state.child.worktreePath=path+'-other'
       result.text=JSON.stringify({confirmed:scenario!=='not linked'})
     }
     return result
   }
   api.mcp.call=async(group,op,input)=>{
     const r=await call(group,op,input)
     if(op==='start_session'){
       order.push('start')
       const cwd=scenario==='same path'?seed.cwd:path
       Object.assign(state.child,{cwd,originCwd:seed.cwd,worktreePath:scenario==='missing'?undefined:cwd})
     }
     if(op==='detach_session'){
       order.push('detach')
       if(scenario==='moved')state.child.cwd=state.child.worktreePath=path+'-moved'
     }
     return r
   }
   const ack=await f.send(start)
   assert.equal(ack.ok,scenario==='ok',scenario)
   if(['no gate','no discovery'].includes(scenario)){
     assert.deepEqual(order,[])
     continue
   }
   const input=f.changes[0].input
   assert.equal(input.cwd,seed.cwd)
   assert.equal(input.target,'local')
   assert.equal(input.prompt,markerPrompt.text)
   assert.equal(input.title,'Tapit')
   assert.equal(input.source_branch,start.worktree.base)
   assert.equal(input.use_worktree,true)
   assert.equal(input.wake_when_done,false)
   assert.deepEqual(order,['missing','same path'].includes(scenario)?['start']:
     ['not linked','changed at verify'].includes(scenario)?['start','verify']:['start','verify','detach'])
   if(scenario==='ok'){
     assert.equal(ack.created.project,'p')
     assert.equal(ack.created.id,childID)
     assert.deepEqual(f.posts.find(x=>x.op==='worktree').createdCheckout,
       {id:childID,cwd:path,originCwd:seed.cwd,worktreePath:path})
   }
 }
})

test('a worktree child confirms its own isolated checkout before accepting a marker with inherited settings',async()=>{
 const path='/work/lab/.claude/worktrees/new'
 for(const scenario of ['ok','root','attached','moved','rejoined']){
   const f=await nativeFixture({discoverProjects:true,effort:'high'}),{api,hooks}=f
   if(scenario!=='root'){
     Object.assign(f.actual,{cwd:path,worktreePath:path,originCwd:seed.cwd,detached:scenario!=='attached'})
     api.session.root=async()=>path
     await hooks['session.start'](api,{cwd:path},identity)
   }
   const post=api.http.fetch,events=[]
   api.http.fetch=async(url,o)=>{
     if(!url.includes('/first/'))return post(url,o)
     const op=url.split('/').at(-1),packet=JSON.parse(o.body)
     events.push([op,packet.path])
     if(op==='release'&&scenario==='moved')api.session.root=async()=>seed.cwd
     const r=op==='claim'?{worktree:'true'}:op==='release'?{text:'intended worktree request'}:{}
     return {ok:true,text:JSON.stringify(r)}
   }
   const result=await hooks['prompt.submit'](api,markerPrompt,identity)
   if(!['ok','rejoined'].includes(scenario)){
     assert.ok(result.drop,scenario)
     assert.equal(events.some(([op])=>op==='release'),scenario==='moved')
     continue
   }
   assert.equal(result.text,'intended worktree request')
   const first={turnId:'one',text:result.text}
   await hooks['turn.start'](api,first,identity)
   let sent=0
   if(scenario==='rejoined')f.actual.detached=false
   async function* next(){sent++;yield {kind:'text',text:'ok'}}
   for await(const _ of hooks['turn.step'](api,{...first,index:0,model:f.actual.model,effort:'high'},next)){}
   assert.equal(sent,scenario==='rejoined'?0:1)
   assert.deepEqual(events,[['claim',path],['release',path],scenario==='rejoined'?['cancel',undefined]:['step',path]])
   assert.deepEqual(f.changes,[])
 }
})

function gatedStart(f){
 return f.send({key:firstKey,op:'create',firstGate:true,project:'p',model:nativeIds[1],
   effort:'max',firstTitle:'new',previous:f.actual.model,previousLevel:f.actual.effort})
}
async function firstTarget(options={}){
 const f=await nativeFixture({effort:'high'})
 const {api,hooks}=f
 const calls=[],post=api.http.fetch
 let ms=0
 api.clock.now=async()=>12345678+ms
 api.clock.sleep=async n=>{ms+=n;options.sleep?.(ms)}
 api.http.fetch=async(url,o)=>{
   if(!url.includes('/first/'))return post(url,o)
   const op=url.split('/').at(-1),v=JSON.parse(o.body)
   calls.push(op)
   assert.equal(v.key,firstKey)
   const reply=x=>({ok:true,text:JSON.stringify(x)})
   if(op==='claim'){
     if(options.lost)throw Error('claim receipt lost')
     if(ms<(options.wait||0))return reply({wait:true,remainingMs:options.remaining})
     return reply({model:nativeIds[1],effort:'max'})
   }
   if(op==='release')return reply({text:'first synthetic request'})
   return reply({})
 }
 const receive=()=>hooks['prompt.submit'](api,markerPrompt,identity)
 return {...f,receive,calls,elapsed:()=>ms}
}

test('a first SDK marker on a spare binds before submission and reaches only one verified step',async()=>{
 const f=await firstTarget()
 const {api,hooks}=f
 const spare='/home/fixture/.claude/spares/warming'
 api.session.root=async()=>spare
 await hooks['session.start'](api,{cwd:spare},identity)
 assert.equal(f.state.poll,null)
 api.session.root=async()=>f.elapsed()<160?spare:seed.cwd
 const answer=await f.receive()
 assert.equal(answer.text,'first synthetic request')
 assert.equal(typeof f.state.poll,'function')
 assert.deepEqual(f.calls,['claim','release'])
 const first={turnId:'one',text:answer.text}
 await hooks['turn.start'](api,first,identity)
 let sent=0
 async function* next(){sent++;yield {kind:'text',text:'verified reply'}}
 for await(const _ of hooks['turn.step'](api,{...first,index:0,model:nativeIds[1],effort:'max'},next)){}
 assert.equal(sent,1)
 assert.deepEqual(f.calls,['claim','release','step'])
 assert.ok(!JSON.stringify(f.posts).includes('spares'))
 assert.deepEqual(f.changes.map(x=>x.op),['set_session_model','set_session_effort'])
})

test('a spare cannot claim a first message from an unassigned, denied or different engine',async()=>{
 for(const scenario of ['still spare','outside','different engine','policy','archived','different folder']){
   const f=await firstTarget()
   const spare='/home/fixture/.claude/spares/warming'
   await f.hooks['session.start'](f.api,{cwd:spare},identity)
   f.api.session.root=async()=>scenario==='still spare'?spare:scenario==='outside'?'/other':seed.cwd
   if(scenario==='different engine')f.actual.cliSessionId='other-engine'
   if(scenario==='policy')f.api.tool.check=async()=>({decision:'ask'})
   if(scenario==='archived')f.actual.isArchived=true
   if(scenario==='different folder')f.actual.cwd='/other'
   assert.ok((await f.receive()).drop,scenario)
   assert.equal(f.calls.includes('claim'),false,scenario)
   assert.equal(f.changes.length,0)
 }
})

test('a busy Desktop row offers no starts and its negative picker cache cannot poison a new target',async()=>{
 const f=await firstTarget()
 f.actual.isRunning=true
 const busy=await f.sample()
 assert.deepEqual(busy.createTargets,[])
 assert.deepEqual(busy.startModels,[])
 assert.equal(f.state.probes,0)
 assert.equal((await f.receive()).text,'first synthetic request')
 assert.equal(f.state.probes,1)
 assert.deepEqual(f.calls,['claim','release'])
})

test('the first handoff waits only on an explicit pending reply within both budgets',async()=>{
 for(const [options,n,ok] of [[{wait:2500},26,true],[{wait:8000},40,false],[{wait:2000,remaining:350},1,false],[{lost:true},1,false]]){
   const f=await firstTarget(options)
   const answer=await f.receive()
   assert.equal(f.calls.filter(x=>x==='claim').length,n)
   assert.equal(f.calls.filter(x=>x==='release').length,ok?1:0)
   assert.equal(f.calls.filter(x=>x==='cancel').length,ok?0:1)
   assert.equal(!!answer.drop,!ok)
   assert.ok(f.elapsed()<=4000)
   assert.equal(f.changes.length,ok?2:0)
 }
})

test('created rows and detach acknowledgments can settle independently without replaying a write',async()=>{
 for(const gate of [true,false]){
   const f=await nativeFixture({effort:'high'})
   const call=f.api.mcp.call
   let reads=0,after=0
   f.api.mcp.call=async(group,op,input)=>{
     const reply=await call(group,op,input)
     if(op==='get_session'&&input.session_id===childID){
       if(++reads===1)throw Error('index is still warming')
       if(reads===2)return {structuredContent:{...f.state.child,parentSessionId:undefined}}
       if(f.state.child.detached&&++after===1)return {structuredContent:{...f.state.child,detached:false}}
     }
     return reply
   }
   const result=gate?await gatedStart(f):await f.send({op:'create',project:'p',text:'one'})
   assert.equal(result.ok,true)
   assert.equal(result.created.id,childID)
   assert.deepEqual(f.changes.map(x=>x.op),['start_session','detach_session'])
   assert.equal(after,gate?2:0)
 }
})

test('conflicting identities, native refusals and late replies never authorize another creation or detach',async()=>{
 for(const scenario of ['id','owner','folder','remote','sid','detached-owner','lost-detach','denied-read','denied-detach','busy','expired']){
   const f=await nativeFixture({effort:'high'})
   const call=f.api.mcp.call
   let reads=0,time=12345678
   f.api.clock.now=async()=>time
   f.api.tool.check=async({tool,input})=>{
     if(scenario==='busy'&&tool.endsWith('__start_session')&&input.title==='new')await f.hooks['turn.start'](f.api,{turnId:'local',text:'local'},identity)
     if(scenario==='denied-detach'&&tool.endsWith('__detach_session')||
        scenario==='denied-read'&&tool.endsWith('__get_session')&&input.session_id===childID)return {decision:'deny'}
     return {decision:'allow'}
   }
   f.api.mcp.call=async(group,op,input)=>{
     const result=await call(group,op,input)
     if(scenario==='lost-detach'&&op==='detach_session')throw Error('lost')
     if(op!=='get_session'||input.session_id!==childID)return result
     reads++
     const row={...f.state.child,cliSessionId:'child-engine'}
     if(scenario==='id')row.sessionId=id
     if(scenario==='owner'||scenario==='detached-owner'&&row.detached)row.parentSessionId='other'
     if(scenario==='folder')row.cwd='/other'
     if(scenario==='remote')row.isRemote=true
     if(scenario==='sid'&&row.detached)row.cliSessionId='other'
     if(scenario==='expired'){time+=5000;row.parentSessionId=undefined}
     return {structuredContent:row}
   }
   assert.equal((await gatedStart(f)).ok,false,scenario)
   assert.equal(f.changes.filter(x=>x.op==='start_session').length,scenario==='busy'?0:1,scenario)
   assert.equal(f.changes.filter(x=>x.op==='detach_session').length,['sid','detached-owner','lost-detach'].includes(scenario)?1:0,scenario)
   assert.ok(reads<=2)
 }
})

test('target lookup and readback may lag without repeating a model/effort change or first prompt',async()=>{
 const f=await firstTarget()
 const call=f.api.mcp.call
 let initial=true,transient=false
 f.api.mcp.call=async(g,op,input)=>{
   if(op==='get_session'&&initial){initial=false;return {content:[]}}
   if(op==='get_session'&&transient){transient=false;throw Error('read interrupted')}
   const r=await call(g,op,input)
   if(op==='set_session_model'&&input.model!=='/'||op==='set_session_effort')transient=true
   return r
 }
 assert.equal((await f.receive()).text,'first synthetic request')
 assert.ok((await f.receive()).drop)
 assert.deepEqual(f.calls,['claim','release'])
 assert.deepEqual(f.changes.map(c=>c.op),['set_session_model','set_session_effort'])
})

test('a delayed first prompt never overwrites a concurrent choice or follows an expired claim',async()=>{
 for(const scenario of ['clock','desktop','cli','setter','read-policy','after-release']){
   const f=await firstTarget({wait:100,remaining:1000})
   const {api}=f
   const call=api.mcp.call
   const fetch=api.http.fetch
   api.http.fetch=async(url,o)=>{
     const reply=await fetch(url,o)
     if(scenario==='clock'&&url.endsWith('/claim')&&f.calls.length===2)await api.clock.sleep(900)
     if(scenario==='after-release'&&url.endsWith('/release'))api.session.id=async()=>'new-engine'
     return reply
   }
   api.tool.check=async({tool,input})=>{
     if(tool.endsWith('__set_session_model')&&input.model===nativeIds[1]){
       if(scenario==='desktop')f.actual.model=nativeIds[2]
       if(scenario==='cli')f.actual.cliSessionId='other'
     }
     if(scenario==='read-policy'&&f.calls.length&&tool.endsWith('__get_session'))return {decision:'deny'}
     return {decision:'allow'}
   }
   api.mcp.call=async(g,op,input)=>{
     const result=await call(g,op,input)
     if(scenario==='setter'&&op==='set_session_model'&&input.model!=='/')throw Error('response lost')
     return result
   }
   const reply=await f.receive()
   assert.ok(reply.drop,scenario)
   assert.equal(f.calls.filter(op=>op==='release').length,scenario==='after-release'?1:0,scenario)
   assert.equal(f.changes.length,scenario==='setter'?1:scenario==='after-release'?2:0,scenario)
   assert.equal(f.calls.filter(op=>op==='cancel').length,1,scenario)
 }
})

test('a missing creation tool is rechecked on the next capability refresh without any start call',async()=>{
 const f=await settingsFixture()
 const list=f.api.tool.list
 f.api.tool.list=async()=>(await list()).filter(t=>!t.name.endsWith('__start_session'))
 assert.deepEqual((await f.sample()).createTargets,[])
 f.api.tool.list=list
 let sample
 for(let i=0;i<16;i++)sample=await f.sample()
 assert.deepEqual(sample.createTargets,['p'])
 assert.equal(f.changes.length,0)
})

test('native one-time command correlation preserves the entire visible line',async()=>{
 for(const command of ["echo 'two words' && echo 中文 | cat","echo $HOME","echo x > file"]){
  const f=await nativeReviewFixture()
  await f.start()
  const tool={...f.bash,input:{command}}
  await f.call(tool,()=>f.check(tool))
  assert.deepEqual(f.count('native-stage').map(x=>x.content),[command])
  assert.equal(f.count('ask').length,0)
 }
 for(const input of [{command:'echo a\necho b'},{command:'echo \u202ex'},{command:'echo x',run_in_background:true},{command:'echo x',extraPermission:true}]){
  const f=await nativeReviewFixture()
  await f.start()
  const tool={...f.bash,input}
  await f.call(tool,()=>f.check(tool))
  assert.equal(f.count('native-stage').length,0)
 }
})

test('a full first Desktop window does not hide older local chats',async()=>{
 const f=await fixture()
 const rows=Array.from({length:2048},(_,i)=>({...seed,sessionId:id.slice(0,-12)+i.toString(16).padStart(12,'0')}))
 const windows=[]
 f.api.mcp.call=async(_group,op,input)=>{
  if(op==='get_session')return {structuredContent:seed}
  assert.equal(op,'list_sessions')
  windows.push(input.limit)
  return {structuredContent:{sessions:rows.slice(0,input.limit)}}
 }
 f.state.response={refresh:true}
 await f.state.poll()
 assert.deepEqual(windows,[2000,4000])
 const index=f.posts.findLast(p=>p.op==='index')
 assert.equal(index.rows.length,2049)
 assert.equal(index.rows.at(-1).id,rows.at(-1).sessionId)
})

test('archive and delete require an idle exact native target, an allowed tool and positive host readback',async()=>{
 for(const scenario of ['archive','delete','duplicate','no-tool','ask','deny','ceiling','withdrawn','no-arm','busy','other-project','wrong-id','remote','archived','nested','wrong-engine','unconfirmed','no-change','truncated','refused','lost']){
   const f=await settingsFixture({userPlugin:true})
   const {api,actual,state,calls,posts}=f
   actual.isRunning=false
   const action=['delete','truncated'].includes(scenario)?'delete':'archive'
   const op=action+'_session'
   // Legacy desktops expose a singular argument explicitly.
   const list=api.tool.list
   api.tool.list=async()=>(await list()).map(t=>t.name.endsWith('__delete_session')?
     {...t,inputSchema:{properties:{session_id:{}},required:['session_id']}}:t)
   if(scenario!=='no-tool')calls.push(op)
   const other={sessionId:childID,cwd:seed.cwd,isRunning:false,cliSessionId:'target'}
   const writes=[],checks=[]
   let deleted=false,armed=0,withdrawn=false
   const call=api.mcp.call,post=api.http.fetch
   api.tool.check=async({tool,input})=>{
     if(!tool.endsWith('__'+op))return {decision:'allow'}
     checks.push(input)
     if(scenario==='ceiling')return {decision:'allow',ceiling:true}
     return {decision:withdrawn?'deny':['ask','deny'].includes(scenario)?scenario:'allow'}
   }
   api.http.fetch=async(url,options)=>{
     if(!url.endsWith('/manage/arm'))return post(url,options)
     const packet=JSON.parse(options.body)
     assert.deepEqual(packet.managed,{id:childID,project:'p',action})
     armed++
     return {ok:true,text:JSON.stringify({armed:scenario!=='no-arm'})}
   }
   api.mcp.call=async(group,name,input)=>{
     if(name==='list_sessions'){
       const rows=deleted?[actual]:scenario==='duplicate'?[actual,other,other]:[actual,other]
       return {structuredContent:deleted&&scenario==='truncated'?{sessions:rows,hasMore:true}:rows}
     }
     if(name==='get_session'&&input.session_id===childID)return {structuredContent:{...other}}
     if(name!==op)return call(group,name,input)
     writes.push({group,name,input})
     if(scenario==='lost')throw Error('unknown outcome')
     if(scenario==='refused')return {isError:true,content:[]}
     if(scenario!=='no-change')other.isArchived=action==='archive'
     deleted=action==='delete'
     return {structuredContent:{sessionId:childID}}
   }
   state.response={refresh:true}
   await state.poll()
   state.response={}
   const sample=await f.sample()
   const has=sample.management?.offers?.[0]?.[action]===true
   assert.equal(has,!['duplicate','no-tool','ask','deny','ceiling'].includes(scenario),scenario)
   if(scenario==='withdrawn')withdrawn=true
   if(scenario==='busy')other.isRunning=true
   if(scenario==='remote')other.isRemote=true
   if(scenario==='archived')other.isArchived=true
   if(scenario==='nested')other.parentSessionId=id
   if(scenario==='other-project')other.cwd+='/unauthorized'
   if(scenario==='wrong-id')other.sessionId=id
   if(scenario==='wrong-engine')other.cliSessionId='engine'
   const management={session_id:childID,project:'p',action,confirmed:scenario!=='unconfirmed'}
   const reply=await f.send({op:'manage',management})
   const success=['archive','delete'].includes(scenario)
   assert.equal(reply?.ok,success,scenario)
   if(success)assert.deepEqual(reply.managed,{id:childID,project:'p',action})
   const called=success||['no-change','lost','refused','truncated'].includes(scenario)
   assert.equal(writes.length,called?1:0,scenario)
   assert.equal(armed,called||scenario==='no-arm'?1:0,scenario)
   if(called)assert.deepEqual(writes,[{group:'ccd_session_mgmt',name:op,input:{session_id:childID}}])
   assert.ok(checks.every(c=>c.session_id===childID))
   assert.equal(posts.filter(v=>v.op==='ack').length,1)
 }
})

test('initial permissions leave the source unchanged and require a verified child mode before text and step',async()=>{
 for(const scenario of ['initial','combined','already','deny','ask','not-detached','ignored','stale-version','different-readback','refused','lost','changed-at-release','changed-at-step']){
   const f=await nativeFixture()
   const {api,hooks,actual,report}=f
   const sample=await f.sample()
   assert.deepEqual(sample.modelState.startPermissions,['plan','default','acceptEdits','auto'])
   const mode='acceptEdits'
   const selection={permission:mode,model:scenario==='combined'?nativeIds[1]:'',effort:scenario==='combined'?'max':''}
   if(scenario==='initial'){
     const parent=await nativeFixture()
     await parent.sample()
     const reply=await parent.send({key:firstKey,op:'create',mode,firstGate:true,project:'p',previous:parent.actual.model})
     assert.equal(reply.ok,true)
     assert.deepEqual(parent.changes.map(c=>c.op),['start_session','detach_session'])
     assert.equal(parent.changes[0].input.prompt,'[Tapit start '+firstKey+']')
     assert.equal(parent.changes[0].input.permission_mode,undefined)
     assert.equal(parent.actual.permissionMode,'default')
   }
   actual.detached=scenario!=='not-detached'
   if(scenario==='already')actual.permissionMode=report.value=mode
   let calls=0,releases=0,steps=0,sent=0
   const post=api.http.fetch,call=api.mcp.call
   api.http.fetch=async(url,options)=>{
     if(!url.includes('/first/'))return post(url,options)
     const body=JSON.parse(options.body)
     const result=obj=>({ok:true,text:JSON.stringify(obj)})
     if(url.endsWith('/claim'))return result(selection)
     if(url.endsWith('/cancel'))return result({})
     assert.deepEqual(body.mode,{value:mode,version:scenario==='already'?7:8})
     if(url.endsWith('/release')){
       releases++
       if(scenario==='changed-at-release')report.version++
       return result({text:'only for the child'})
     }
     steps++
     return result({})
   }
   api.tool.check=async({tool})=>({decision:tool.endsWith('__set_session_permission_mode')&&['deny','ask'].includes(scenario)?scenario:'allow'})
   api.mcp.call=async(group,name,input)=>{
     if(name!=='set_session_permission_mode')return call(group,name,input)
     calls++
     assert.equal(group,'ccd_session_mgmt')
     assert.deepEqual(input,{session_id:'self',mode})
     if(scenario==='refused')return {isError:true}
     if(scenario==='lost')throw Error('lost')
     if(scenario!=='ignored'){
       actual.permissionMode=mode
       report.value=scenario==='different-readback'?'plan':mode
       if(scenario!=='stale-version')report.version++
     }
     return {isError:false,content:[]}
   }
   const answer=await hooks['prompt.submit'](api,{origin:{kind:'sdk'},text:'[Tapit start '+firstKey+']'},identity)
   const ok=['initial','combined','already','changed-at-step'].includes(scenario)
   assert.equal(calls,['already','deny','ask','not-detached'].includes(scenario)?0:1,scenario)
   assert.equal(releases,ok||scenario==='changed-at-release'?1:0,scenario)
   if(!ok){
     assert.ok(answer.drop,scenario)
     continue
   }
   assert.equal(answer.text,'only for the child')
   await hooks['turn.start'](api,{turnId:'first',text:answer.text},identity)
   if(scenario==='changed-at-step')report.version++
   async function* next(){sent++;yield {kind:'text',text:'reply'}}
   for await(const _ of hooks['turn.step'](api,{turnId:'first',index:0,model:actual.model,effort:actual.effort},next)){}
   assert.equal(sent,scenario==='changed-at-step'?0:1,scenario)
   assert.equal(steps,sent)
 }
})

const imageData='iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mNk+A8AAQUBAScY42YAAAAASUVORK5CYII='
const imageBlock=(data=imageData)=>({type:'image',source:{type:'base64',media_type:'image/png',data}})
const textBlock=text=>({type:'text',text})
async function imageFixture(rows,messages) {
 const f=await fixture()
 const {api,state}=f,post=api.http.fetch
 api.session.root=async()=>seed.cwd
 api.clock.now=async()=>123456789
 const frames=[],reads=[]
 api.session.messages=async query=>{
   if(query?.as){
     reads.push(query)
     if(state.denied)throw Error('unavailable')
     return messages.slice(-query.last)
   }
   if(state.changed&&query?.last===1)return [{uuid:'other'}]
   return rows.slice(-(query?.last||4096))
 }
 api.http.fetch=async(url,options)=>{
   if(!url.endsWith('/history/image'))return post(url,options)
   assert.ok(options.body.length<2*1024*1024)
   const v=JSON.parse(options.body)
   assert.equal(v.key,'images')
   assert.equal(v.id,id)
   assert.equal(v.sid,'engine')
   const x=v.inputImage
   frames.push(x)
   if(state.lost)throw Error('transport unavailable')
   return {ok:true,text:JSON.stringify({accepted:true,complete:x.offset+Buffer.from(x.data,'base64').length===x.size})}
 }
 const read=async opts=>(await f.send({op:'history',key:'images',limit:20,inputImages:true,...opts})).page
 return {...f,read,reads,frames}
}

test('history pairs only top-level native user images to the corresponding main rows and page',async()=>{
 const rows=[{uuid:'a',role:'user',text:'show me'},{uuid:'b',role:'assistant',text:'yes'},
    {uuid:'c',role:'user',text:'',toolResults:[{tool_use_id:'no',result:'private'}]},
    {uuid:'d',role:'user',text:''}]
 const messages=[{role:'user',content:[textBlock('show me'),imageBlock(),imageBlock(),textBlock('<system-reminder>not sent</system-reminder>')]},
    {role:'assistant',content:[textBlock('yes'),imageBlock()]},
    {role:'user',content:[{type:'tool_result',content:[imageBlock()]}]},
    {role:'user',content:[imageBlock()]}]
 const f=await imageFixture(rows,messages)
 const normal=await f.read({inputImages:false})
 assert.deepEqual(normal.entries.map(r=>r.step),[0,1])
 assert.equal(f.reads.length,0)
 const first=await f.read({limit:2})
 assert.equal(first.more,true)
 assert.deepEqual(first.entries.map(r=>[r.step,r.text]),[[1,'yes'],[3,'']])
 assert.deepEqual(f.frames.map(x=>[x.step,x.sequence,x.data]),[[3,0,imageData]])
 assert.ok(!(JSON.stringify(first)+JSON.stringify(f.posts)).includes(imageData))
 const earlier=await f.read({before:1})
 assert.equal(earlier.entries[0].text,'show me')
 assert.deepEqual(f.frames.slice(1).map(x=>[x.step,x.sequence]),[[0,0],[0,1]])
 assert.ok(f.reads.every(r=>r.as==='api'&&!r.agentId&&!r.id))
})

test('image history refuses links, documents, tool payloads, ambiguous rows, missing bindings and stale views',async()=>{
 for(const scenario of ['inline-text','file','url','unsupported','mixed','meta','notification','no-id','shift','deny','unbound','duplicate','repeated','retired','lost']){
   const rows=[{uuid:'one',role:'user',text:''}]
   const messages=[{role:'user',content:[imageBlock()]}]
   const block=messages[0].content[0]
   if(scenario==='inline-text'){
     rows[0].text='example /work/lab/not-an-attachment.png'
     messages[0].content=[textBlock(rows[0].text)]
   }
   if(scenario==='file')block.source={type:'file',file_id:'never-fetch'}
   if(scenario==='url')block.source={type:'url',url:'https://example.invalid/image.png'}
   if(scenario==='unsupported')block.source.media_type='image/svg+xml'
   if(scenario==='mixed')messages[0].content.push({type:'document',source:block.source})
   if(scenario==='meta')rows[0].isMeta=true
   if(scenario==='notification')rows[0].text='<task-notification>hidden</task-notification>'
   if(scenario==='no-id')delete rows[0].uuid
   if(scenario==='shift')messages[0].content.push(textBlock('different'))
   if(scenario==='duplicate'||scenario==='repeated')rows.unshift({...rows[0],uuid:scenario==='duplicate'?'one':'two'})
   if(scenario==='duplicate')messages.unshift({...messages[0]})
   const f=await imageFixture(rows,messages)
   f.state.changed=scenario==='retired'
   f.state.denied=scenario==='deny'
   f.state.lost=scenario==='lost'
   if(scenario==='unbound')f.api.session.root=async()=>'/other'
   const page=await f.read()
   assert.ok(page,scenario)
   assert.equal(f.frames.length,scenario==='lost'?1:0,scenario)
   if(['lost','file','url','unsupported'].includes(scenario))assert.equal(page.entries[0]?.text,'[Image]',scenario)
   if(scenario==='inline-text')assert.equal(page.entries[0].text,rows[0].text)
 }
})

test('no-media history reuses only stable negative probes and chunks a large photo privately',async()=>{
 const rows=[{uuid:'a',role:'user',text:'hello'}]
 const messages=[{role:'user',content:[textBlock('hello')]}]
 const f=await imageFixture(rows,messages)
 await f.read();await f.read()
 assert.equal(f.reads.length,1)
 const large=Buffer.concat([Buffer.from(imageData,'base64'),Buffer.alloc(1200000)]).toString('base64')
 rows.push({role:'user',uuid:'second',text:''})
 messages.push({role:'user',content:[imageBlock(large)]})
 const page=await f.read()
 assert.equal(f.reads.length,2)
 assert.deepEqual(f.frames.map(x=>x.offset),[0,1152*1024])
 assert.ok(f.frames.every(x=>x.step===1&&x.sequence===0))
 assert.equal(f.frames.map(x=>x.data).join('').length,large.length)
 assert.equal(page.entries.at(-1).text,'')
})

test('completed visual is paged at the tool row, independently of the wrap-up and text frame',async()=>{
 const svg='<svg viewBox="0 0 680 400"><text>End</text></svg>'
 const rows=[
  {role:'user',text:'show a card',uuid:'a'},
  {role:'assistant',text:'before',uuid:'b'},
  {role:'assistant',text:'',uuid:'c',toolUses:[{tool:'mcp__visualize__show_widget',input:{widget_code:svg},tool_use_id:'vis'}]},
  {role:'user',text:'',uuid:'d',toolResults:[{tool_use_id:'vis',isError:false}]},
  {role:'assistant',text:'after',uuid:'e'}
 ]
 const f=await imageFixture(rows,[])
 const read=before=>f.send({op:'history',key:'view',limit:2,before})
 const out=await read(0)
 assert.deepEqual(out.page.entries.map(e=>[e.step,e.text]),[[2,''],[4,'after']])
 assert.equal(out.page.more,true)
 assert.equal(JSON.stringify(out.page).includes('<svg'),false)
 assert.deepEqual(out.widgets,{2:[svg]})
 const earlier=await read(2)
 assert.equal(earlier.widgets,undefined)
 assert.deepEqual(earlier.page.entries.map(e=>e.step),[0,1])
})

test('Desktop delete binds one phone confirmation to the matching plug-in request only', async () => {
 const tool='mcp__ccd_session_mgmt__delete_session'
 for(const mode of ['confirmed','schema','excludes-self','last-other','denied','no-arm','expired','prior','foreign','mismatch','extra','cleanup','repeated','partial','not-deleted','missing-pre','wrong-call','rebound','missing-agent']){
  const f=await settingsFixture({userPlugin:true,writeRoot:undefined})
  const {api,actual,calls,state,hooks}=f
  actual.isRunning=false
  calls.push('delete_session')
  const other={sessionId:childID,cwd:seed.cwd,isRunning:false,cliSessionId:'target'}
  const post=api.http.fetch,get=api.mcp.call,list=api.tool.list
  let deleted=false,writes=0,confirmed=0,allowed=0
  api.tool.list=async()=>(await list()).map(t=>mode==='schema'&&t.name===tool?
   {...t,inputSchema:{properties:{session_ids:{}},required:['session_ids']}}:t)
  api.tool.check=async x=>x.tool===tool?{decision:mode==='denied'?'deny':'ask'}:{decision:'allow'}
  api.mcp.call=async(group,name,input)=>{
    if(name==='list_sessions'&&mode==='excludes-self')return {structuredContent:deleted?[]:[other]}
    if(name==='list_sessions'&&mode==='last-other')return deleted?{content:[{type:'text',text:'No other sessions found.'}]}:{structuredContent:[other]}
    if(name==='list_sessions')return {structuredContent:deleted?{sessions:[actual],hasMore:mode==='partial'}:[actual,other]}
    if(name==='get_session'&&input.session_id===childID)return {structuredContent:other}
    assert.notEqual(name,'delete_session')
    return get(group,name,input)
  }
  api.http.fetch=async(url,options)=>{
    if(url.endsWith('/manage/arm'))return {ok:true,text:JSON.stringify({armed:mode!=='no-arm'})}
    if(!url.endsWith('/manage/confirm'))return post(url,options)
    const packet=JSON.parse(options.body)
    assert.equal(packet.key,'key')
    assert.equal(packet.call,'native-delete')
    assert.deepEqual(packet.managed,{id:childID,project:'p',action:'delete'})
    confirmed++
    return {ok:true,text:JSON.stringify({confirmed:mode!=='expired'})}
  }
  if(mode!=='missing-agent')api.agent={call:async cmd=>{
    writes++
    assert.deepEqual(cmd,{tool,input:{session_ids:[childID]}})
    const next=fn=>Object.assign(fn,{origin:{plugin:mode==='foreign'?'engine':'tapit-cc'}})
    const call={tool,tool_use_id:'native-delete',...cmd.input}
    const exec=async()=>{
      const input={session_ids:[mode==='mismatch'?id:childID],sessions:[{sessionId:childID}]}
      if(mode==='extra')input.session_ids.push(id)
      if(mode==='cleanup')input.force_worktree_cleanup=true
      const request={hook_event_name:'PermissionRequest',session_id:mode==='rebound'?'other':'engine',
        cwd:seed.cwd,tool_name:tool,tool_input:input}
      for(let i=0;i<(mode==='repeated'?2:1);i++){
       const r=await hooks['classic.PermissionRequest'](api,request,next(async()=>mode==='prior'?{decision:{behavior:'deny'}}:{}))
       if(r?.decision?.behavior==='allow')allowed++
      }
      deleted=allowed===1&&mode!=='not-deleted'
      return deleted?{result:{}}:{deny:true}
    }
    return hooks['tool.call'](api,call,next(async()=>mode==='missing-pre'?exec():
      hooks['classic.PreToolUse'](api,{...call,tool_use_id:mode==='wrong-call'?'wrong':call.tool_use_id},next(exec))))
  }}
  state.response={refresh:true}
  await state.poll()
  state.response={}
  const report=await f.sample()
  const offer=report.management?.offers?.[0]
  const unavailable=mode==='denied'
  assert.equal(report.sideCatalog,true)
  assert.equal(report.childCatalog,true)
  assert.equal(offer?.confirmedDelete===true,!unavailable,mode)
  assert.equal(offer?.deleteReadback===true,!unavailable,mode)
  const reply=await f.send({op:'manage',management:{action:'delete',confirmed:true,project:'p',session_id:childID}})
  assert.equal(writes,unavailable||mode==='no-arm'||mode==='missing-agent'?0:1,mode)
  const expected=['confirmed','schema','excludes-self','last-other','repeated','partial','not-deleted'].includes(mode)
  assert.equal(confirmed,expected||mode==='expired'?1:0,mode)
  assert.equal(allowed,expected?1:0,mode)
  assert.equal(reply.ok,['confirmed','schema','excludes-self','last-other','repeated'].includes(mode),mode)
 }
})

test('rename uses the native title setter and requires the same target and title on readback', async()=>{
 for(const mode of ['self','other','denied','stale','different','missing-tool']){
  const f=await settingsFixture({userPlugin:true})
  const {api,actual,calls,state}=f
  actual.isRunning=false
  const other={sessionId:childID,cliSessionId:'other',cwd:seed.cwd,title:'Before',isRunning:false}
  const target=mode==='self'?actual:other
  const read=api.mcp.call,post=api.http.fetch
  const title='改名后 ✨'
  if(mode!=='missing-tool')calls.push('set_session_title')
  let writes=0
  api.tool.check=async({tool})=>({decision:mode==='denied'&&tool.endsWith('__set_session_title')?'deny':'allow'})
  api.http.fetch=async(url,options)=>{
    if(!url.endsWith('/manage/arm'))return post(url,options)
    assert.deepEqual(JSON.parse(options.body).managed,{action:'rename',id:target.sessionId,project:'p',title})
    return {ok:true,text:'{"armed":true}'}
  }
  api.mcp.call=async(group,name,input)=>{
    if(name==='list_sessions')return {structuredContent:mode==='self'?[actual]:[actual,other]}
    if(name==='get_session'&&input.session_id===childID)return {structuredContent:{...other}}
    if(name!=='set_session_title')return read(group,name,input)
    writes++
    assert.deepEqual(input,{session_id:target.sessionId,title})
    if(mode!=='stale')target.title=title
    if(mode==='different')target.cliSessionId='changed'
    return {structuredContent:{success:true}}
  }
  state.response={refresh:true}
  await state.poll()
  state.response={}
  const entry=(await f.sample()).management?.offers.find(o=>o.id===target.sessionId)
  const enabled=mode!=='denied'&&mode!=='missing-tool'
  assert.equal(entry?.rename===true,enabled,mode)
  const result=await f.send({op:'manage',management:{session_id:target.sessionId,project:'p',action:'rename',title,confirmed:true}})
  assert.equal(writes,enabled?1:0,mode)
  assert.equal(result.ok,mode==='self'||mode==='other',mode)
 }
})

test('relay only an engine suggestion the host actually showed for this completed turn',async()=>{
 const {api,state,posts,hooks}=await fixture()
 api.session.root=async()=>seed.cwd
 const epoch='17111111-bbbb-4ccc-8ddd-eeeeeeeeeeee'
 state.response={promptEpoch:epoch}
 const pulse=async()=>{await state.poll();return posts.findLast(p=>p.op==='poll')}
 assert.equal((await pulse()).canPromptSuggestion,true)
 const native={origin:{kind:'suggestion'},text:'再运行一次测试'}
 const observe=async(event=native,shown=true)=>{
   const answer={isShown:shown}
   let calls=0
   const result=await hooks['prompt.suggest'](api,event,received=>{
     assert.equal(received,event)
     calls++
     return answer
   })
   assert.equal(result,answer)
   assert.equal(calls,1)
   return (await pulse()).promptSuggestion
 }
 assert.equal(await observe(),undefined)
 const turnId='completed-turn'
 await hooks['turn.start'](api,{turnId,text:'run tests'},identity)
 assert.equal(await observe(),undefined)
 await hooks['turn.complete'](api,{turnId,answer:'complete'},identity)
 let reads=0
 api.session.messages=async()=>{reads++;return []}
 assert.equal(await observe(native,false),undefined)
 for(const event of [{...native,origin:{kind:'plugin',name:'another'}},{...native,turnId:'stale'},
   {...native,agentId:'other'},{...native,text:'／compact'},{...native,text:'a\nb'},{...native,text:'河'.repeat(200)}]){
   assert.equal(await observe(event),undefined)
 }
 const expected={epoch,tid:turnId,text:native.text}
 assert.deepEqual(await observe(),expected)
 assert.deepEqual((await pulse()).promptSuggestion,expected)
 for(const name of ['prompt.edit','prompt.change','prompt.submit']){
   assert.deepEqual(await observe(),expected)
   const draft={text:'local draft',origin:{kind:'composer'}}
   assert.equal(await hooks[name](api,draft,identity),draft)
   assert.equal((await pulse()).promptSuggestion,undefined)
 }
 assert.equal(reads,0)
 assert.equal(state.args,null)
 assert(!JSON.stringify(posts).includes('local draft'))
 assert.deepEqual(await observe(),expected)
 state.response={promptEpoch:'new-binding'}
 await pulse()
 assert.equal((await pulse()).promptSuggestion,undefined)
})

test('prompt diagnostics count only native callbacks and strict host receipts in one binding',async()=>{
 const {api,state,posts,hooks}=await fixture()
 api.session.root=async()=>seed.cwd
 state.response={promptEpoch:'first-binding'}
 const pulse=async()=>{await state.poll();return posts.findLast(p=>p.op==='poll')}
 const signals=async(received,shown)=>{
   const p=await pulse()
   assert.deepEqual(p.promptSignals,{epoch:state.response.promptEpoch,received,shown})
   assert.equal(p.promptSuggestion,undefined)
 }
 assert.equal((await pulse()).promptSignals,undefined)
 const native={origin:{kind:'suggestion'},text:'synthetic private text'}
 const observe=async(event,isShown)=>{
   const receipt={isShown}
   const result=await hooks['prompt.suggest'](api,event,()=>receipt)
   assert.equal(result,receipt)
 }
 await observe({...native,origin:{kind:'plugin',name:'other'}},true)
 await observe({...native,agentId:'other'},true)
 await signals(false,false)
 await observe(native,false)
 await observe(native,1)
 await signals(true,false)
 // A callback before any completed main turn can be counted but never relayed.
 await observe(native,true)
 await signals(true,true)
 assert.ok(!JSON.stringify(posts).includes(native.text))
 state.response={promptEpoch:'second-binding'}
 await pulse()
 await signals(false,false)
 await hooks['prompt.suggest'](api,native,async()=>{
   state.response={promptEpoch:'third-binding'}
   await pulse()
   return {isShown:true}
 })
 await signals(false,false)
 state.response={} // An older daemon returns no binding epoch.
 await pulse()
 await observe(native,true)
 assert.equal((await pulse()).promptSignals,undefined)
 assert.equal((await pulse()).promptSuggestion,undefined)
 api.session.root=async()=>'/elsewhere'
 assert.equal((await pulse()).promptSignals,undefined)
 assert.equal(state.args,null)
})

test('late native hints do not survive edits, binding changes, or the next main turn',async()=>{
 const {api,state,posts,hooks}=await fixture()
 api.session.root=async()=>seed.cwd
 state.response={promptEpoch:'bound'}
 await state.poll()
 const turnId='finished'
 await hooks['turn.start'](api,{turnId,text:'request'},identity)
 await hooks['turn.complete'](api,{turnId,answer:'answer'},identity)
 const observe=async change=>{
   const event={origin:{kind:'suggestion'},text:'Check again'}
   const answer={isShown:true}
   const received=await hooks['prompt.suggest'](api,event,async e=>{
     assert.equal(e,event)
     await change()
     return answer
   })
   assert.equal(received,answer)
   await state.poll()
   assert.equal(posts.findLast(p=>p.op==='poll').promptSuggestion,undefined)
 }
 await observe(()=>hooks['prompt.change'](api,{text:'edited'},identity))
 await observe(()=>{api.session.root=async()=>'/elsewhere'})
 api.session.root=async()=>seed.cwd
 await state.poll()
 await observe(()=>hooks['turn.start'](api,{turnId:'next',text:'next request'},identity))
 assert.equal(state.args,null)
})
