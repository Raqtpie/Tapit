import test from 'node:test'
import assert from 'node:assert/strict'
import { turnCards,currentSuggestion } from './src/progress.mjs'
const wrap={tool:'mcp__ccd_turn__wrap_up',tool_use_id:'k',input:{
  recap:'Reviewed',ask:'What next?',actions:[{label:'Run tests'},{action:'new_session'},{label:'Archive',action:'archive'},{label:'/command'},{label:'Stop'}]
}}
const answer={role:'assistant',text:'Done'}
const result={role:'user',toolResults:[{tool_use_id:'k',isError:false}]}
const user={role:'user',text:'Hi'}
const rows=[user,{role:'assistant',toolUses:[wrap]},result,answer]
test('ordinary suggestion belongs only to its original completed tool and latest conversation',()=>{
 const card=turnCards(rows).get(3)
 assert.deepEqual(card,{recap:'Reviewed',ask:'What next?',reply_to:'k',replies:['Run tests','Stop']})
 const cmd={suggestion:'k',text:'Run tests'}
 assert(currentSuggestion(rows,cmd))
 for(const text of ['Archive','/command','new_session','unrelated'])assert(!currentSuggestion(rows,{...cmd,text}))
 assert(!currentSuggestion([...rows,user],cmd))
 assert(!currentSuggestion([...rows,user,answer],cmd))
 assert(!currentSuggestion(rows,{...cmd,suggestion:'stale'}))
 assert(!turnCards([rows[0],rows[1],answer]).size)
 assert(!turnCards([...rows,{role:'user',toolResults:[{tool_use_id:'k',isError:true}]}]).size)
})
test('Desktop verification choices send only their labels on the latest wrap-up',()=>{
 const actions=[{label:'稍后重试',action:'verify'},{label:'本地单测验证',action:'verify'},
   {label:'Other',action:'verify',url:'file:///tmp/foo'},{label:'Open',action:'open'},{label:'/run',action:'verify'}]
 const call={...wrap,input:{...wrap.input,actions}}
 const history=[user,{role:'assistant',toolUses:[call]},result,answer]
 assert.deepEqual(turnCards(history).get(3).replies,['稍后重试','本地单测验证'])
 assert.ok(currentSuggestion(history,{suggestion:'k',text:'本地单测验证'}))
 assert.ok(!currentSuggestion([...history,user],{suggestion:'k',text:'本地单测验证'}))
})
test('SendUserFile follows the assistant reply for its turn and requires a successful native call',()=>{
 const call={tool:'SendUserFile',tool_use_id:'k',input:{caption:'Result',files:['/tmp/shot.png','/tmp/shot.png','relative','/tmp/line\nbreak']}}
 const step={role:'assistant',toolUses:[call]}
 const output=history=>{
   const delivered=new Map()
   turnCards(history,undefined,delivered)
   return [...delivered]
 }
 const delivery={files:['/tmp/shot.png'],caption:'Result'}
 assert.deepEqual(output([user,step,result,answer,user,answer]),[[3,delivery]])
 assert.deepEqual(output([user,step,result]),[[1,delivery]])
 assert.deepEqual(output([user,step,answer]),[])
 assert.deepEqual(output([user,step,{role:'user',toolResults:[{tool_use_id:'k',isError:true}]},answer]),[])
 assert.deepEqual(output([user,{...step,agentId:'sub'},result,answer]),[])
 assert.deepEqual(output([user,{role:'assistant',text:'SendUserFile /tmp/shot.png'}]),[])
})
test('plan advances once and remains on its own turn',()=>{
 const plan={tool_use_id:'a',tool:'mcp__ccd_turn__update_plan',result:{},input:{items:[{content:'First',status:'in_progress'},{content:'Second',status:'pending'}]}}
 const progress=turnCards([user,{role:'assistant',toolUses:[plan,{...plan,tool_use_id:'b',input:{advance:true}}]},answer,user,answer])
 assert.deepEqual(progress.get(2).plan,[{text:'First',state:'completed'},{text:'Second',state:'in_progress'}])
 assert(!progress.has(4))
})

test('visual widgets keep the completed native tool position and never become a suggestion',()=>{
  const code='<svg viewBox="0 0 20 20"></svg>'
  const tool={tool:'mcp__visualize__show_widget',tool_use_id:'k',input:{widget_code:code}}
  const row={role:'assistant',toolUses:[tool]}
  const collect=(items)=>{
    const visuals=new Map()
    turnCards(items,undefined,undefined,visuals)
    return [...visuals]
  }
  assert.deepEqual(collect([user,answer,row,result,answer]),[[2,[code]]])
  assert.deepEqual(collect([row]),[])
  assert.deepEqual(collect([row,{role:'user',toolResults:[{tool_use_id:'k',isError:true}]}]),[])
  assert.deepEqual(collect([{...row,agentId:'sub'},result]),[])
  assert.deepEqual(collect([{...row,toolUses:[{...tool,tool:'other'}]},result]),[])
})
