// Synthetic main-session messages only. All HTTP traffic stays on the
// supplied temporary Unix socket, using the assembled production Mod.
import {strict as assert} from 'node:assert'
import {readFileSync} from 'node:fs'
import {request} from 'node:http'
import {assemble} from '../mod/build.mjs'

const {socket,sid,id,project,data}=JSON.parse(readFileSync(0,'utf8'))
const settings={socket,local:project.id,projects:[project]}
const source=(await assemble()).replace('__TAPIT_SETTINGS__',JSON.stringify(settings))
const mod=await import('data:text/javascript;base64,'+Buffer.from(source).toString('base64'))
const hooks={}
mod.register((name,...args)=>{hooks[name]=args.at(-1);return {catch(){}}})
const rows=[
  {role:'user',uuid:'a',text:'Hello',toolUses:[]},
  {role:'assistant',uuid:'b',text:'Reply',toolUses:[]},
  {role:'user',uuid:'c',text:'',toolUses:[]},
]
const blocks=[
  {role:'user',content:[{type:'text',text:'Hello'}]},
  {role:'assistant',content:[{type:'text',text:'Reply'}]},
  {role:'user',content:[{type:'image',source:{type:'base64',media_type:'image/png',data}}]},
]
let poll,complete=false,chunks=0
const self={sessionId:id,cliSessionId:sid,cwd:project.path,title:'Fixture',isRunning:false}
const api={
  clock:{every(_ms,cb){poll=cb;return ()=>{}},now:async()=>Date.now()},
  session:{id:async()=>sid,root:async()=>project.path,messages:async({as,last})=>(as==='api'?blocks:rows).slice(-last)},
  state:{get:async()=>({value:'default',version:1})},
  tool:{list:async()=>['get_session','list_sessions'].map(n=>({mcp:true,name:'mcp__ccd_session_mgmt__'+n})),check:async()=>({decision:'allow'})},
  mcp:{call:async(_group,op)=>({structuredContent:op==='get_session'?self:[self]})},
  http:{fetch:async(url,{body,socketPath})=>{
    assert.equal(socket,socketPath)
    const path=new URL(url).pathname
    if(path==='/history/image')chunks++
    else assert.ok(!body.includes('iVBORw0KGgo'))
    const reply=await new Promise((resolve,reject)=>{
      const req=request({method:'POST',path,socketPath,headers:{host:'localhost'}},res=>{
        let text=''
        res.setEncoding('utf8')
        res.on('data',chunk=>{text+=chunk})
        res.on('end',()=>resolve({ok:res.statusCode===200,text}))
      })
      req.on('error',reject)
      req.end(body)
    })
    if(path==='/ack'&&JSON.parse(body).page)complete=reply.ok
    return reply
  }},
}
await hooks['session.start'](api,{cwd:project.path},x=>x)
for(let n=0;n<20&&!complete;n++)await poll()
assert.ok(complete)
assert.ok(chunks>1)
