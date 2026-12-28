import assert from 'node:assert/strict'
import test from 'node:test'
import {assemble} from './build.mjs'

const source=await assemble()
const id='local_01020304-0506-0708-090a-0b0c0d0e0f10',sid='abcdefgh',cwd='/private/tmp/example'
const child='local_11121314-1516-1718-191a-1b1c1d1e1f20'
const title='Build a small CLI',prompt='Build a small CLI and test the output.'
const start='mcp__ccd_session__start_session',dismiss='mcp__ccd_session__dismiss_task'
const tid='task_1234abcd',call='toolu_1'
const receipt='Proposed "'+title+'" (task_id: '+tid+'). The user sees a card. To accept, call start_session with proposal_id '+tid+' and nothing else. A prior task_9876abcd was removed.'
const recap='Two task suggestions are ready.'
const ack='Task '+tid+' withdrawn — the chip is no longer shown to the user. Continue your current work.'
function sample(){
  return [
    {role:'user',text:'Suggest something'},
    {role:'assistant',text:'',toolUses:[{tool:start,tool_use_id:call,input:{
      initiation:'own_initiative',context:'fresh',title,prompt,background:'private context'
    }}]},
    {role:'user',text:'',toolResults:[{tool_use_id:call,text:receipt,isError:false}]},
    {role:'assistant',text:'Original answer',toolUses:[
      {tool:'mcp__ccd_turn__wrap_up',tool_use_id:'wrap',result:{},input:{recap}}
    ]}
  ]
}
async function fixture(){
  const settings={socket:'synthetic',create:true,projects:[{id:'p',path:cwd}]}
  const exports='\nexport { execute, proposalRows, sessionState, turnState, cfg }\n'
  const body=source.replace('__TAPIT_SETTINGS__',JSON.stringify(settings))+exports+'// '+Math.random()
  const mod=await import('data:text/javascript;base64,'+Buffer.from(body).toString('base64'))
  Object.assign(mod.sessionState,{sid,workspace:mod.cfg.projects[0],me:{id,project:'p'},identified:true})
  const env={rows:sample(),mode:'default',checks:{},rules:[],armed:true,ack,events:[],submitted:[],
    owner:{sessionId:id,cwd,cliSessionId:sid,isRunning:false},
    child:{sessionId:child,cwd,cliSessionId:'new',parentSessionId:id},
    tools:[start,dismiss,'mcp__ccd_session_mgmt__get_session'].map(name=>({name,mcp:true}))}
  const api={
    clock:{sleep:async()=>{}},
    session:{messages:async()=>env.rows,id:async()=>sid,root:async()=>cwd},
    state:{get:async({key})=>key==='mode'?{value:env.mode,version:1}:{value:{rules:env.rules}}},
    tool:{list:async()=>env.tools,check:async({tool})=>env.checks[tool]||{decision:'allow'}},
    http:{fetch:async(url,{body})=>{
      assert.equal(url,'http://localhost/task/arm')
      const packet=JSON.parse(body)
      assert.doesNotMatch(body,/private context/)
      assert.deepEqual(packet.taskReports,[{id:tid,call,title,prompt,step:3}])
      env.events.push(['claim',packet.taskReceipt.action])
      return {ok:true,text:JSON.stringify({armed:env.armed})}
    }},
    mcp:{call:async(group,op,input)=>{
      if(op==='get_session'){
        assert.equal(group,'ccd_session_mgmt')
        return {structuredContent:input.session_id==='self'?env.owner:env.child}
      }
      assert.equal(group,'ccd_session')
      env.events.push([op,input])
      if(env.changed)env.owner={...env.owner,isRunning:true}
      const text=op==='start_session'?env.startResult||'Started session "'+title+'" (session_id: '+child+').':env.ack
      return {content:[{type:'text',text}],isError:env.failed}
    }},
    prompt:{submit:async value=>{env.submitted.push(value);return env.drop?{drop:'No'}:{text:value.text}}}
  }
  const exec=cmd=>mod.execute(api,{id,sid,key:'command',...cmd})
  return {mod,env,history:()=>exec({op:'history',limit:20}),act:action=>exec({op:'task',task:{id:tid,call,action}})}
}

test('successful native proposal suppresses standalone wrap-up on its turn even after resolution',async()=>{
  const f=await fixture()
  const {page,taskReports}=await f.history()
  assert.deepEqual(taskReports,[{id:tid,call,title,prompt,step:3,start:true,dismiss:true}])
  assert.equal(page.entries.at(-1).text,'Original answer')
  assert(!page.entries.at(-1).progress)
  assert.doesNotMatch(JSON.stringify({page,taskReports}),/private context|Two task suggestions|task_9876/)
  assert(!f.env.events.length)
  f.env.rows.push({role:'user',text:''},{role:'assistant',text:'Following answer',toolUses:[
    {tool:'mcp__ccd_turn__wrap_up',tool_use_id:'wrap2',result:{},input:{recap:'Other turn'}}
  ]})
  const previous=await f.history()
  assert(!previous.page.entries.at(-2).progress)
  assert.deepEqual(previous.page.entries.at(-1).progress,{recap:'Other turn',ask:undefined})
  assert.equal(previous.taskReports[0].step,3)
})

test('ordinary replies, questions and failed or unrelated calls keep their recap',async()=>{
  const f=await fixture()
  const wrap=f.env.rows[3].toolUses[0]
  wrap.input.ask='Proceed?'
  assert.equal((await f.history()).page.entries.at(-1).progress.recap,recap)
  delete wrap.input.ask
  wrap.input.actions=[{label:'Next'}]
  assert.deepEqual((await f.history()).page.entries.at(-1).progress.replies,['Next'])
  for(const mutate of [
    r=>r[1].toolUses[0].input.initiation='user_asked',
    r=>r[1].toolUses[0].tool='another_tool',
    r=>r[1].toolUses[0].input.cwd='/other',
    r=>r[1].toolUses[0].input.target='cloud',
    r=>r[1].agentId='child',
    r=>r[2].toolResults[0].isError=true,
    r=>r[2].toolResults[0].text='prefix '+receipt,
    r=>r[2].toolResults[0].text=receipt.replace(title,'different'),
    r=>r[2].toolResults[0].text=receipt.replace(tid,'task_9876abcd'),
    r=>r[2].toolResults[0].tool_use_id='wrong',
    r=>r[2].toolResults.push({...r[2].toolResults[0]}),
    r=>r.splice(2,0,{role:'user',text:''}),
  ]){
    f.env.rows=sample()
    mutate(f.env.rows)
    const result=await f.history()
    assert.equal(result.taskReports,undefined)
    assert.equal(result.page.entries.at(-1).progress.recap,recap)
    await assert.rejects(f.act('start'))
  }
  assert(!f.env.events.length)
})

test('start accepts only the exact proposal and verifies its native child',async()=>{
  const f=await fixture()
  assert.deepEqual(await f.act('start'),{taskReceipt:{id:tid,call,action:'start',child}})
  assert.deepEqual(f.env.events,[['claim','start'],['start_session',{proposal_id:tid}]])
  assert(!f.env.submitted.length)
  f.env.child.parentSessionId=child
  await assert.rejects(f.act('start'))
  assert.equal(f.env.events.length,4)
  f.env.child.parentSessionId=id
  f.env.startResult='Already started (session_id: '+child+').'
  await assert.rejects(f.act('start'))
})

test('permissions are checked again for each action and before side effects',async()=>{
  const f=await fixture()
  for(const check of [{decision:'deny'},{decision:'ask'},{decision:'allow',ceiling:true},{decision:'allow',hook:'ask'}]){
    f.env.checks[start]=f.env.checks[dismiss]=check
    const report=(await f.history()).taskReports[0]
    assert(!report.start&&!report.dismiss)
    for(const a of ['here','dismiss','start'])await assert.rejects(f.act(a))
  }
  f.env.checks={}
  f.mod.cfg.create=false
  assert(!(await f.history()).taskReports[0].start)
  await assert.rejects(f.act('start'))
  f.mod.cfg.create=true
  f.env.owner.isRunning=true
  const pending=(await f.history()).taskReports[0]
  assert(!pending.start&&!pending.dismiss)
  await assert.rejects(f.act('start'))
  f.env.owner.isRunning=false
  f.env.mode='plan'
  await assert.rejects(f.act('here'))
  assert(!f.env.events.length)
  f.env.mode='default'
  f.env.armed=false
  for(const a of ['here','dismiss','start'])await assert.rejects(f.act(a))
  assert(f.env.events.every(x=>x[0]==='claim'))
  assert(!f.env.submitted.length)
})

test('dismiss never sends text and here submits only the visible prompt after exact withdrawal',async()=>{
  const f=await fixture()
  assert.deepEqual(await f.act('dismiss'),{taskReceipt:{id:tid,call,action:'dismiss'}})
  assert.deepEqual(f.env.events,[['claim','dismiss'],['dismiss_task',{task_id:tid}]])
  assert(!f.env.submitted.length)
  f.env.events=[]
  assert.deepEqual(await f.act('here'),{taskReceipt:{id:tid,call,action:'here'}})
  assert.deepEqual(f.env.events,[['claim','here'],['dismiss_task',{task_id:tid}]])
  assert.deepEqual(f.env.submitted,[{text:prompt,asUser:true}])
})

test('busy, unknown and already started receipts never become here sends',async()=>{
  const f=await fixture()
  for(const text of ['Already started','Busy','Already withdrawn',ack.replace(tid,'task_00000000')]){
    f.env.ack=text
    await assert.rejects(f.act('here'))
  }
  f.env.ack=ack
  f.env.failed=true
  await assert.rejects(f.act('here'))
  f.env.failed=false
  f.env.changed=true
  assert.deepEqual(await f.act('here'),{notSubmitted:true})
  assert(!f.env.submitted.length)
  assert(f.env.events.every(x=>x[0]!=='start_session'))
})
