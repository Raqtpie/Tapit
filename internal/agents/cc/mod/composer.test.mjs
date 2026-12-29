import assert from 'node:assert/strict'
import test from 'node:test'
import {assemble} from './build.mjs'

const source=await assemble()
const id='local_01020304-0506-0708-090a-0b0c0d0e0f10',sid='engine',cwd='/private/tmp/synthetic-cc'
const key='aaaaaaaa-bbbb-4ccc-8ddd-eeeeeeeeeeee',tid='turn',project='p'
const context={name:'context',source:'builtin',description:'Window'}
const compact={name:'compact',source:'builtin',description:'Summarize'}
const skill={name:'test:run',source:'plugin',plugin:'test',description:'Run tests'}
async function fixture(){
  const settings={socket:'synthetic',projects:[{id:project,path:cwd}]}
  const body=source.replace('__TAPIT_SETTINGS__',JSON.stringify(settings))+
    '\nexport { cfg, execute, turnState, sessionState, commandPrompt, questionState, observeCompact, onTurnStart }\n// '+Math.random()
  const mod=await import('data:text/javascript;base64,'+Buffer.from(body).toString('base64'))
  Object.assign(mod.sessionState,{sid,workspace:mod.cfg.projects[0],me:{id,project},identified:true})
  mod.turnState.last={tid,state:'completed'}
  const env={calls:[],armed:true,name:'context',rows:[context,compact,skill],status:'idle',timers:[],
    owner:{sessionId:id,cwd,cliSessionId:sid,isRunning:false},reply:{text:'Window size',context:['hidden']},acks:[],
    suggestion:{text:'Add tests',isAnswered:true}}
  const api={
    clock:{sleep:async()=>env.onWait?.(),after:(ms,fn)=>{
      const t={fn,ms,cancelled:false}
      env.timers.push(t)
      return {cancel(){t.cancelled=true}}
    }},
    session:{id:async()=>sid,root:async()=>cwd,info:async()=>({state:{status:env.status}})},
    tool:{list:async()=>[{name:'mcp__ccd_session_mgmt__get_session',mcp:true}],check:async()=>({decision:'allow'})},
    mcp:{call:async()=>({structuredContent:env.owner})},
    http:{fetch:async(url,{body})=>{
      const packet=JSON.parse(body)
      if(url.endsWith('/ack'))env.acks.push(packet)
      if(url.endsWith('/composer/arm'))env.onArm?.()
      return {ok:true,text:JSON.stringify({armed:env.armed,name:env.name})}
    }},
    command:{list:async()=>env.rows,run:async input=>{
      env.calls.push(input)
      await env.onRun?.()
      return env.reply
    }},
    model:{fork:async(input,options)=>{
      env.calls.push({input,signal:options.signal})
      await env.onFork?.()
      return env.suggestion
    }},
  }
  const exec=(op,extra)=>mod.execute(api,{op,id,sid,key,project,tid,...extra})
  const run=async(op,extra)=>{
    const response=await exec(op,extra)
    assert.equal(response.deferred,true)
    await env.timers.findLast(t=>t.ms===1).fn()
    return env.acks.at(-1)
  }
  return {mod,env,exec,run,start:e=>mod.onTurnStart(api,e,x=>x)}
}

test('command list is bound to the idle Desktop engine, filtered and deduplicated',async()=>{
  const {env,mod,exec}=await fixture()
  env.rows.push({name:'custom',source:'user'},{name:'reload-plugins',source:'builtin'},
    {name:'tapit-cc:effort-medium',source:'plugin',plugin:'tapit-cc'},
    {name:'user:alias',source:'plugin',plugin:'other'},{name:'X',source:'user'},{name:'x',source:'mcp'},
    {name:'bad/command',source:'user'},{name:'too-long',source:'user',description:'多'.repeat(200)})
  const {commandList}=await exec('commands')
  assert.deepEqual(commandList.items.map(i=>i.name),['context','compact','test:run','custom'])
  assert.equal(commandList.registration,key)
  env.rows=Array.from({length:200},(_,i)=>({name:'s'+i,source:'user'}))
  const more=await exec('commands')
  assert.equal(more.commandList.items.length,192)
  assert(more.commandList.incomplete)
  env.status='waiting'
  await assert.rejects(exec('commands'))
  env.status='idle'
  await assert.rejects(exec('commands',{project:'elsewhere'}))
  await assert.rejects(exec('commands',{tid:'stale'}))
  mod.cfg.launch={instance:'cli'}
  await assert.rejects(exec('commands'))
  assert.equal(env.calls.length,0)
})

test('run uses approved native name, opaque structured arguments and visible text only',async()=>{
  const {env,exec,run}=await fixture()
  await exec('commands')
  env.name=skill.name
  env.reply={text:'\x1b[35mSummary\x1b[0m\n'+'🌊'.repeat(1500),context:['hidden']}
  const ack=await run('runCommand',{text:'retain: /example'})
  assert(ack.ok)
  assert.deepEqual(env.calls,[{command:skill.name,args:'retain: /example'}])
  assert.match(ack.commandResult.text,/^Summary\n🌊.*…$/u)
  assert(Buffer.byteLength(ack.commandResult.text)<=4096)
  assert.doesNotMatch(JSON.stringify(ack),/hidden/)
  env.reply={context:['hidden']}
  assert.equal((await run('runCommand')).ok,false)
  assert.equal(env.calls.length,2)
})

test('compact observes the matching manual receipt without inspecting messages or retrying a veto',async()=>{
  const {env,mod,exec,run}=await fixture()
  await exec('commands')
  env.name='compact'
  env.reply={}
  const event={trigger:'manual',instructions:'Keep the tests',get messages(){throw Error('must not inspect history')}}
  env.compacted={tokensBefore:123,tokensAfter:42,get messages(){throw Error('must not inspect history')}}
  env.onRun=()=>mod.observeCompact({},event,async()=>env.compacted)
  const ack=await run('runCommand',{text:'Keep the tests'})
  assert.deepEqual(ack.commandResult,{name:'compact',text:'/compact · 123 → 42 tokens'})
  assert.deepEqual(env.calls,[{command:'compact',args:'Keep the tests'}])
  assert.equal((await run('runCommand',{text:'Other arguments'})).ok,false)
  for(const result of [undefined,{}, {skip:'private policy reason'}]){
    env.compacted=result
    const failed=await run('runCommand',{text:'Keep the tests'})
    assert(!failed.ok&&!failed.commandResult)
  }
  assert.equal(env.calls.length,5)
})

test('changed command owners, stale grants and a busy target do not dispatch',async()=>{
  const {env,exec,run}=await fixture()
  await exec('commands')
  env.armed=false
  assert.equal((await run('runCommand')).ok,false)
  env.armed=true
  assert.equal((await run('runCommand',{text:'unexpected'})).ok,false)
  env.name=skill.name
  env.onArm=()=>{env.rows=[{...skill,source:'user',plugin:undefined}]}
  assert.equal((await run('runCommand')).ok,false)
  env.owner.isRunning=true
  await assert.rejects(exec('runCommand'))
  assert.equal(env.calls.length,0)
})

test('only a matching native command turn is reported as started',async()=>{
  const {env,mod,run,exec,start}=await fixture()
  await exec('commands')
  env.name=skill.name
  env.reply={}
  env.onWait=()=>{
    env.onWait=undefined
    const text='/test:run file'
    mod.commandPrompt({command:{name:skill.name,args:'file'},text})
    return start({text:'<command-message>test:run</command-message>\n<command-name>/test:run</command-name>\n<command-args>file</command-args>',turnId:'new'})
  }
  const ack=await run('runCommand',{text:'file'})
  assert(ack.ok)
  assert.deepEqual(ack.commandResult,{name:skill.name,tid:'new'})
})

test('fork runs on demand, respects the native turn and filters unsafe suggestions',async()=>{
  const {env,mod,run,exec,start}=await fixture()
  await assert.rejects(exec('predict',{tid:'other'}))
  mod.questionState.question={}
  await assert.rejects(exec('predict'))
  mod.questionState.question=null
  env.armed=false
  assert.equal((await run('predict')).ok,false)
  assert.equal(env.calls.length,0)
  env.armed=true
  const ack=await run('predict')
  assert.deepEqual(ack.prediction,{session_id:id,project,turn_id:tid,text:'Add tests'})
  assert.equal(env.calls.length,1)
  assert.deepEqual(Object.keys(env.calls[0].input),['prompt'])
  assert(env.timers.findLast(t=>t.ms===8000).cancelled)
  for(const text of ['\n /compact','／cmd','!rm','a\nb','a\u2067b','NONE','多'.repeat(200)]){
    env.suggestion={text,isAnswered:true}
    assert.equal((await run('predict')).prediction.text,'')
  }
  env.suggestion={isAnswered:false,reason:'nothing-to-fork'}
  assert.equal((await run('predict')).prediction.text,'')
  env.onFork=()=>start({text:'New turn',turnId:'new'})
  const stale=await run('predict')
  assert(!stale.ok&&!stale.prediction&&env.calls.at(-1).signal.aborted)
})
