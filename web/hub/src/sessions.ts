import type { Session } from "./api";
export type SessionTarget = Pick<Session,"source_id"|"agent"|"session_id"|"last_event_id"|"management_version">;
export interface ArchiveResult { source_id:string; agent:string; session_id:string; status:number; error?:string }
export const sessionKey=(s:Pick<Session,"source_id"|"agent"|"session_id">)=>JSON.stringify([s.source_id,s.agent,s.session_id]);
export function sessionTarget(s:Session):SessionTarget {
 if(!s.last_event_id||!Number.isSafeInteger(s.management_version)||s.management_version<0)throw new Error("会话版本不完整，请等待重新同步");
 return {source_id:s.source_id,agent:s.agent,session_id:s.session_id,last_event_id:s.last_event_id,management_version:s.management_version};
}
// 同时遵守 Hub 的批次数量与 64 KiB 请求上限，中文身份按 UTF-8 字节计数。
export function archiveBatches(sessions:Session[]):SessionTarget[][] {
 const batches:SessionTarget[][]=[];let current:SessionTarget[]=[];const encoder=new TextEncoder();
 const size=(items:SessionTarget[])=>encoder.encode(JSON.stringify({sessions:items})).length;
 for(const session of sessions){
  const target=sessionTarget(session);
  if(size([target])>65536)throw new Error("会话标识超过单次请求限制");
  if(current.length===100||size([...current,target])>65536){batches.push(current);current=[];}
  current.push(target);
 }
 if(current.length)batches.push(current);return batches;
}
