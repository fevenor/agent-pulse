import test from "node:test";
import assert from "node:assert/strict";
import {archiveBatches,sessionKey,sessionTarget} from "../src/sessions.ts";
import type {Session} from "../src/api.ts";
const session=(id:string):Session=>({source_id:"host",agent:"test",session_id:id,title:"测试",state:"idle",updated_at:"",last_event_id:"e-"+id,management_version:2});
test("批量归档按数量及 UTF-8 请求字节分批，保留选中时的版本",()=>{
 const rows=Array.from({length:205},(_,i)=>session(String(i)));
 assert.deepEqual(archiveBatches(rows).map(b=>b.length),[100,100,5]);
 const long=Array.from({length:100},(_,i)=>session("会话".repeat(300)+i));
 const batches=archiveBatches(long);assert.ok(batches.length>1);
 for(const batch of batches)assert.ok(new TextEncoder().encode(JSON.stringify({sessions:batch})).length<=65536);
 assert.equal(batches.flat().length,100);assert.equal(sessionTarget(rows[0]!).management_version,2);
 assert.notEqual(sessionKey(session("a")),sessionKey({...session("a"),source_id:"other"}));
});
test("归档目标缺少并发版本时拒绝提交",()=>{
 assert.throws(()=>sessionTarget({...session("a"),last_event_id:""}));
 assert.throws(()=>sessionTarget({...session("a"),management_version:-1}));
});
