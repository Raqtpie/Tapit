import test from 'node:test'
import assert from 'node:assert/strict'
globalThis.__TAPIT_SETTINGS__ = {}
const { viewedRows } = await import('./src/historyImages.mjs')
const { processRows } = await import('./src/history.mjs')
const picture = {type:'image',source:{type:'base64',media_type:'image/png',data:'iVBORw0KGgo='}}
const call = {tool:'Read',tool_use_id:'read'}
const result = {type:'tool_result',tool_use_id:'read',content:[picture]}
const rows = [
  {role:'user',text:'Hi'}, {role:'assistant',text:'Checking'},
  {role:'assistant',text:'',toolUses:[call]},
  {role:'user',text:'',toolResults:[{tool_use_id:'read',isError:false}]},
  {role:'assistant',text:'Done'},
]
const get = (blocks, source=rows) => {
  const views=new Map()
  viewedRows(source,[{role:'user',content:blocks}],0,source.length,views)
  return views
}
test('main transcript matches inline tool results by id, not text or file name',()=>{
  const views=get([picture,result])
  assert.deepEqual([...views],[[3,{id:'read',images:[picture]}]])
  const process=processRows(rows,views)
  assert.equal(process.get(1).kind,'note')
  assert.equal(process.get(3).kind,'view')
  assert.equal(process.get(4).kind,'answer')
  assert.equal(process.get(1).turn,process.get(4).turn)
  assert.ok(!process.has(0))
})
test('reject ambiguous, failed, foreign, delivery and synthetic images',()=>{
  for(const entries of [[picture],[result,result],[{...result,is_error:true}],[{...result,tool_use_id:'other'}],
      [{...result,content:[{type:'image',source:{type:'url',url:'file:///tmp/a.png'}}]}]])
    assert.equal(get(entries).size,0)
  for(const variant of [{isSynthetic:true},{agent_id:'another'},{toolUses:[{...call,tool:'SendUserFile'}]},
      {toolUses:[{...call,tool:'mcp__visualize__show_widget'}]}])
    assert.equal(get([result],rows.map((r,i)=>i===2?{...r,...variant}:r)).size,0)
})

test('only user input after a tool in the same Claude turn can split its timeline',async t=>{
  const { history, recordSteerPositions }=await import('./src/history.mjs')
  const { reviewState, sessionState, turnState }=await import('./src/state.mjs')
  const turn={tid:'turn-1'}
  turnState.active=turn
  sessionState.me={id:'local_1'}
  reviewState.toolTrace={turn,telemetry:{calls:new Map([['one',{seq:4}],['two',{seq:7}]])}}
  t.after(()=>{turnState.active=reviewState.toolTrace=sessionState.me=undefined;turnState.metadata.clear()})
  const input=(uuid)=>({role:'user',uuid,text:'same'})
  const tool=(id)=>({role:'assistant',uuid:id,text:'',toolUses:[{tool_use_id:id,tool:'Read'}]})
  const data=[tool('old'),input('prompt'),tool('one'),{...input('result'),toolResults:[{tool_use_id:'one'}]},
      {...input('meta'),isMeta:true},input('a'),tool('two'),input('b')]
  const get=async(enabled)=> (await history({session:{messages:async()=>data}},0,20,null,null,null,null,null,false,enabled)).entries
  recordSteerPositions(data,{tid:turn.tid})
  assert.equal(turnState.metadata.size,0)
  const expected=[{turn:turn.tid,through:4},{turn:turn.tid,through:7}]
  assert.deepEqual((await get(true)).flatMap(e=>e.steer||[]),expected)
  assert.equal((await get(false)).some(e=>e.steer),false)
  turnState.active=reviewState.toolTrace=null
  assert.deepEqual((await get(true)).flatMap(e=>e.steer||[]),expected)
  data[5]=input('other-uuid')
  assert.deepEqual((await get(true)).flatMap(e=>e.steer||[]),expected.slice(1))
})
