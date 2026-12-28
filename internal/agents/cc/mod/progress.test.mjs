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
test('plan advances once and remains on its own turn',()=>{
 const plan={tool_use_id:'a',tool:'mcp__ccd_turn__update_plan',result:{},input:{items:[{content:'First',status:'in_progress'},{content:'Second',status:'pending'}]}}
 const progress=turnCards([user,{role:'assistant',toolUses:[plan,{...plan,tool_use_id:'b',input:{advance:true}}]},answer,user,answer])
 assert.deepEqual(progress.get(2).plan,[{text:'First',state:'completed'},{text:'Second',state:'in_progress'}])
 assert(!progress.has(4))
})
