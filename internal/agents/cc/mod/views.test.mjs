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
