// Only in-memory post bodies and synthetic host events. Exercise the same
// standalone module the Mod loader gets, without updating register.js.
import assert from 'node:assert/strict'
import test from 'node:test'
import {assemble} from './build.mjs'

const source=await assemble()
const root='/private/tmp/test-work'
const next=e=>e
const tick=()=>new Promise(resolve=>setImmediate(resolve))
const sample={input_tokens:35,cache_read_input_tokens:60,cache_creation_input_tokens:5,output_tokens:5000}
async function fixture(){
  const settings={local:'cli-p',socket:'local.test',projects:[{id:'cli-p',path:root}],launch:{session:'engine',instance:'instance'},writeRoot:root,commandRoot:root}
  const mod=await import('data:text/javascript;base64,'+Buffer.from(source.replace('__TAPIT_SETTINGS__',JSON.stringify(settings))+'\n// '+Math.random()).toString('base64'))
  const hooks={},posts=[],state={rows:[],now:1735689600000,root,roots:0,sid:'engine'}
  mod.register((name,...args)=>{
    hooks[name]=args.at(-1)
    if(name==='tool.call')assert.deepEqual(args[0].tool,['AskUserQuestion','Write','Bash'])
    return {catch(){}}
  })
  const api={
    session:{id:async()=>state.sid,root:async()=>{state.roots++;return state.root},
      messages:async({last}={})=>state.rows.slice(-last),model:async()=>'fixture',
      usage:async()=>{if(!state.context)throw Error('unsupported');return {context:state.context,cost:{private:'do not send'}}}},
    clock:{every(ms,cb){state.poll=cb;return ()=>{}},now:async()=>state.now},
    state:{get:async()=>({value:'default',version:3})},
    settings:{read:async()=>undefined},config:{list:async()=>[]},
    http:{fetch:async(url,o)=>{
      const post={op:url.split('/').at(-1),...JSON.parse(o.body)}
      posts.push(post)
      if(state.drop&&post.op==='delta'&&state.drop.includes(post.seq))throw Error('missing acknowledgment')
      return {ok:true,text:'{}'}
    }}
  }
  await hooks['session.start'](api,{cwd:root},next)
  const start=(turnId='turn')=>hooks['turn.start'](api,{turnId,text:'prompt'},next)
  await start()
  async function step({turnId='turn',index=0,agentId,frames=[],uses=[],usage=sample,after}={}){
    const result={turnId,index,usage,toolUses:uses,answer:''}
    const stream=hooks['turn.step'](api,{turnId,index,agentId},async function*(){
      for(const frame of frames){yield frame;if(after)await after(frame)}
      return result
    })
    const seen=[]
    for(;;){
      const value=await stream.next()
      if(value.done){assert.equal(value.value,result);break}
      seen.push(value.value)
    }
    assert.deepEqual(seen,frames)
  }
  async function complete(overrides={}){
    await hooks['turn.complete'](api,{turnId:'turn',answer:'done',usage:{...sample,input_tokens:9999999},...overrides},next)
    return posts.findLast(p=>p.op==='end')
  }
  return {api,hooks,posts,state,step,start,complete,poll:async()=>{await state.poll();return posts.findLast(p=>p.op==='poll')}}
}

test('visible chunks keep sequence, recover ambiguous losses, and share one CLI check per step',async()=>{
  const f=await fixture()
  const before=f.state.roots
  f.state.drop=[2,3]
  const frames=Array.from('abc🌊defghijklmnop',text=>({kind:'text',text}))
  await f.step({frames,after:tick})
  assert.equal(f.state.roots-before,1)
  const sent=f.posts.filter(p=>p.op==='delta')
  assert.equal(sent.length,frames.length)
  assert.equal(sent.map(p=>p.text).join(''),frames.map(p=>p.text).join(''))
  assert.deepEqual(sent[3].repair,[{seq:2,text:'b'},{seq:3,text:'c'}])
  assert.equal(sent[4].repair,undefined)
  f.state.root='/other'
  await f.step({index:1,frames:[{kind:'text',text:'changed session'}]})
  assert.equal(f.posts.filter(p=>p.op==='delta').length,sent.length)
})

test('a failed CLI heartbeat invalidates a streaming check; pending repairs never follow a new turn',async()=>{
  const f=await fixture()
  f.state.drop=[1]
  let once=true
  await f.step({frames:[{kind:'text',text:'old'},{kind:'text',text:'hidden'}],after:async()=>{
    if(!once)return
    once=false
    await tick()
    f.state.sid='different'
    await f.poll()
  }})
  assert.deepEqual(f.posts.filter(p=>p.op==='delta').map(p=>p.text),['old'])
  f.state.sid='engine'
  f.state.drop=[]
  await f.start('new')
  await f.step({turnId:'new',frames:[{kind:'text',text:'new'}]})
  const last=f.posts.findLast(p=>p.op==='delta')
  assert.equal(last.text,'new')
  assert.equal(last.seq,1)
  assert.equal(last.repair,undefined)
})

test('tool progress follows host outcomes and clock readings, never private content',async()=>{
  const f=await fixture()
  f.state.context={tokens:420,window:3000,breakdown:{private:'do not send'}}
  const request={tool:'Write',tool_use_id:'hidden-call',input:{file_path:root+'/src/a.go',content:'do not send'}}
  await f.step({frames:[
    {kind:'thinking',text:'secret reasoning'},
    {kind:'tool',name:'Write',id:request.tool_use_id},
    {kind:'input',json:'raw request data'}],uses:[{name:'Write',input:request.input}]})
  const response={ref:1,result:{filePath:root+'/src/a.go',text:'hidden result'}}
  const result=await f.hooks['tool.call'](f.api,request,async()=>{
    const pulse=await f.poll()
    assert.deepEqual(pulse.timeline.steps,[{seq:1,tool:'write',status:'running',target:'src/a.go'}])
    assert.deepEqual(pulse.timeline.files,[])
    f.state.now+=327
    return response
  })
  assert.equal(result,response)
  const report=await f.complete()
  assert.deepEqual(report.timeline,{steps:[{seq:1,tool:'write',status:'completed',target:'src/a.go',durationMS:327}],files:['src/a.go']})
  assert.deepEqual(report.context,{tokens:420,window:3000})
  assert.doesNotMatch(JSON.stringify(f.posts),/hidden|secret reasoning|raw request data|do not send|private\/tmp/)
})

test('unwrapped results require matching main-loop ids; denied writes, unrelated calls and sensitive targets stay private',async()=>{
  const f=await fixture()
  const calls=[['Read','/tmp/test-work/src/a.go'],['Read',root+'/.env'],['Read',root+'/keys.pem'],
    ['Read',root+'-other/b.go'],['Read',root+'/../c.go'],['Write',root+'/deny.txt'],['Bash'],['mcp__private_target'],['WebSearch']]
  const frames=calls.map(([name],i)=>({kind:'tool',name,id:'local-'+i}))
  const uses=calls.map(([name,file_path])=>({name,input:{file_path,command:'git status',query:'private search'}}))
  await f.step({frames,uses})
  await f.step({frames:[{kind:'text',text:'private subagent'}],agentId:'other'})
  f.state.rows=[{role:'user',text:'prompt'},{
    role:'user',toolResults:frames.slice(0,-1).map(({id},i)=>({tool_use_id:id,isError:i===5,text:i===6?'on branch demo':'private result'}))
  },{role:'user',toolResults:[{tool_use_id:'wrong',isError:false,text:'private'}]}]
  await f.step({index:1,usage:{...sample,input_tokens:70}})
  const result=await f.complete()
  assert.equal(result.timeline.steps.length,8)
  assert.equal(result.timeline.steps[0].target,'src/a.go')
  for(const s of result.timeline.steps.slice(1))assert.equal(s.target, s.seq===6?'deny.txt':undefined)
  assert.equal(result.timeline.steps[5].status,'failed')
  assert.equal(result.timeline.steps[6].tool,'command')
  assert.equal(result.timeline.steps[7].tool,'other')
  assert.deepEqual(result.timeline.files,[])
  assert.deepEqual(result.context,{tokens:135})
  assert.doesNotMatch(JSON.stringify(f.posts),/private|\.env|\.pem|b\.go|c\.go|local-\d/)
})

test('an unreported or compacted context never falls back to turn totals or invented windows',async()=>{
  const f=await fixture()
  await f.step({usage:null})
  assert.equal((await f.complete()).context,undefined)
  await f.start('next')
  await f.step({turnId:'next'})
  f.state.context={window:1000}
  const compacted=await f.complete({turnId:'next'})
  assert.deepEqual(compacted.context,{})
  await f.start('partial')
  f.state.context={tokens:12,window:0}
  assert.deepEqual((await f.complete({turnId:'partial'})).context,{tokens:12})
})

test('tool snapshots keep the most recent 96 ordered calls; unresolved steps stay unresolved until an abort',async()=>{
  const f=await fixture()
  const frames=Array.from({length:100},(_,i)=>({kind:'tool',name:'Grep',id:'step'+i}))
  for(let i=0;i<2;i++){
    const batch=frames.slice(50*i,50*i+50)
    await f.step({index:i,frames:batch,uses:batch.map(({name})=>({name,input:{pattern:'private pattern'}}))})
  }
  const running=await f.poll()
  assert.equal(running.timeline.steps.length,96)
  assert.equal(running.timeline.steps[0].seq,5)
  assert.ok(running.timeline.steps.every(s=>s.status==='running'&&s.tool==='search'))
  const cancelled=await f.complete({isAborted:true,answer:''})
  assert.ok(cancelled.timeline.steps.every(s=>s.status==='cancelled'&&s.durationMS===undefined))
  assert.doesNotMatch(JSON.stringify(f.posts),/private pattern/)
})

test('host-visible command output and Read content preserve public fields and line provenance only',async()=>{
  const f=await fixture()
  const command={name:'Bash',input:{command:'echo probe',description:'internal description'}}
  const read={name:'Read',input:{file_path:root+'/src/main.go',offset:12,limit:2}}
  const uses=[command,read,{name:'Bash',input:{command:'git status'}}]
  const frames=uses.map((use,i)=>({kind:'tool',name:use.name,id:'call-'+i}))
  await f.step({frames,uses})
  const running=await f.poll()
  assert.equal(running.timeline.steps[0].command,'echo probe')
  assert.equal(running.timeline.steps[0].output,undefined)
  const reply={ref:2,result:{stdout:'probe',stderr:'',extra:'internal output'},text:'internal representation'}
  assert.equal(await f.hooks['tool.call'](f.api,{tool:'Bash',tool_use_id:'call-0',input:command.input},async()=>reply),reply)
  const code='package sample\nconst n = 1\n'
  f.state.rows=[{role:'user',toolResults:[
    {tool_use_id:'call-1',isError:false,text:'internal note',result:{type:'text',file:{filePath:read.input.file_path,content:code,startLine:12,numLines:2}}},
    {tool_use_id:'call-2',isError:false,text:'On branch main',result:{stdout:'',stderr:''}}
  ]}]
  const ended=await f.complete()
  const [a,b,c]=ended.timeline.steps
  assert.equal(a.command,'echo probe')
  assert.equal(a.output,'probe')
  assert.equal(b.target,'src/main.go')
  assert.equal(b.output,code)
  assert.equal(b.startLine,12)
  assert.equal(b.endLine,13)
  assert.equal(b.command,undefined)
  assert.equal(c.command,'git status')
  assert.equal(c.output,'On branch main')
  assert.doesNotMatch(JSON.stringify(f.posts),/internal|offset|file_path|extra|private\/tmp|call-\d/)
})

test('the Mod only projects host fields, leaving log lines, paths and Git hashes for the Go adapter',async()=>{
  const f=await fixture()
  const sha='0123456789abcdef'.repeat(2)+'01234567'
  const command='git -C /tmp/project log -1 '+sha
  const file_path=root+'/src/auth/token.ts'
  const output='/tmp/project/src/auth/token.ts:123\nINFO token count 25\ncommit '+sha
  const uses=[{name:'Bash',input:{command,extra:'hidden'}},{name:'Read',input:{file_path}}]
  const frames=uses.map(({name},i)=>({kind:'tool',name,id:'call-'+i}))
  await f.step({frames,uses})
  f.state.rows=[{role:'user',toolResults:[
    {tool_use_id:'call-0',result:{stdout:output,extra:'hidden'}},
    {tool_use_id:'call-1',result:{type:'text',file:{filePath:file_path,content:output}}}
  ]}]
  const [a,b]=(await f.complete()).timeline.steps
  assert.equal(a.command,command)
  assert.equal(a.output,output)
  assert.equal(b.target,'src/auth/token.ts')
  assert.equal(b.output,output)
  assert.doesNotMatch(JSON.stringify(f.posts),/hidden|file_path|call-\d/)
})

test('the Mod bounds UTF-8 previews and excludes malformed fields, redirects and credential files',async()=>{
  const f=await fixture()
  const large='🌊'.repeat(1200),limit='echo '+'字'.repeat(339)+'ab'
  assert.equal(Buffer.byteLength(limit),1024)
  const commands=[limit,'git status',limit+'!',{},'echo %TEST%','x\ny','x\u202ey','   ']
  const paths=['a.go','a.go','.env','.ssh/demo.ts','credentials.json','auth.json','token.txt','keys.pem','id_rsa','app.db','image.png','字'.repeat(342)]
  const uses=[
    ...commands.map(command=>({name:'Bash',input:{command}})),
    ...paths.map(path=>({name:'Read',input:{file_path:root+'/'+path}}))
  ]
  const frames=uses.map((x,i)=>({kind:'tool',name:x.name,id:'call-'+i}))
  await f.step({uses,frames})
  f.state.rows=[{role:'user',toolResults:uses.map((x,i)=>({
    tool_use_id:'call-'+i,isError:false,
    result:x.name==='Read'?{type:'text',file:{
      filePath:i===commands.length?'/other/path':x.input.file_path,
      content:i===commands.length+1?large+'\0':'hidden'
    }}:{stdout:i===0?large:i===1?large+'\u2067':'hidden'}
  }))}]
  const steps=(await f.complete()).timeline.steps
  assert.equal(steps[0].command,limit)
  assert.equal(steps[0].output,'🌊'.repeat(1024))
  assert.equal(steps[0].truncated,true)
  assert.ok(steps.slice(1).every(s=>s.output===undefined&&s.truncated===undefined))
  assert.ok(steps.slice(2).every(s=>s.command===undefined))
  assert.doesNotMatch(JSON.stringify(f.posts),/hidden|\.env|credentials|\.pem|id_rsa|app\.db/)
})

test('empty streamed arguments can be completed by the exact tool.call, but conflicting commands remain private',async()=>{
  const f=await fixture()
  const frames=[{kind:'tool',name:'Bash',id:'first'},{kind:'tool',name:'Bash',id:'second'}]
  await f.step({frames,uses:[{name:'Bash',input:{}},{name:'Bash',input:{command:'git status'}}]})
  for(const tool_use_id of ['first','second']){
    await f.hooks['tool.call'](f.api,{tool:'Bash',tool_use_id,input:{command:'echo probe'}},
      async()=>({ref:2,result:{stdout:'probe',stderr:''}}))
  }
  const [first,second]=(await f.complete()).timeline.steps
  assert.equal(first.command,'echo probe')
  assert.equal(first.output,'probe')
  assert.equal(second.command,undefined)
  assert.equal(second.output,undefined)
})

test('the Mod caps escaped detail bytes for a burst, retaining recent steps and all statuses',async()=>{
  const f=await fixture()
  const uses=Array.from({length:30},()=>({name:'Bash',input:{command:'echo probe'}}))
  const frames=uses.map((x,i)=>({kind:'tool',name:x.name,id:'tool-'+i}))
  await f.step({uses,frames})
  f.state.rows=[{role:'user',toolResults:frames.map(x=>({tool_use_id:x.id,isError:false,result:{stdout:'&'.repeat(2000)}}))}]
  const steps=(await f.complete()).timeline.steps
  assert.equal(steps.length,30)
  assert.ok(steps.every(s=>s.status==='completed'))
  assert.equal(steps.at(-1).output.length,2000)
  assert.equal(steps[0].output,undefined)
  const used=steps.reduce((n,{command,output,truncated})=>n+(!command&&!output?0:Buffer.byteLength(JSON.stringify({command,output,truncated}).replace(/&/g,'\\u0026'))-1),0)
  assert.ok(used<=24576)
})

test('a live plan follows completed update_plan tools, omits failed changes and unrelated raw input',async()=>{
  const f=await fixture()
  const name='mcp__ccd_turn__update_plan'
  const plan=[{content:'Inspect',status:'in_progress'},{content:'Verify',status:'pending'}]
  await f.step({frames:[{kind:'tool',name,id:'plan1'}],uses:[{name,input:{items:plan,other:'never project'}}]})
  const toolResult=(id,isError=false)=>({role:'user',toolResults:[{tool_use_id:id,isError,text:'local only'}]})
  f.state.rows=[{role:'user',text:'prompt'},toolResult('plan1')]
  await f.step({index:1,frames:[{kind:'tool',name,id:'plan2'}],uses:[{name,input:{advance:true}}]})
  const before=await f.poll()
  assert.deepEqual(before.timeline.plan,[{text:'Inspect',state:'in_progress'},{text:'Verify',state:'pending'}])
  assert.equal(before.timeline.steps.length,0)
  f.state.rows.push(toolResult('plan2',true))
  await f.step({index:2})
  const end=await f.complete()
  assert.deepEqual(end.timeline.plan,before.timeline.plan)
  assert.doesNotMatch(JSON.stringify(f.posts),/never project|local only/)
})
