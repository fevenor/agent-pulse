// 真实宿主旁路取证只记录生命周期元数据，不读取用户输入、思考或子代理正文。
import { appendFileSync } from 'node:fs';
import { setTimeout as delay } from 'node:timers/promises';
export const inject=['agents','goals'];
export function apply(ctx,config){
 const write=(data)=>appendFileSync(config.output,JSON.stringify({at:new Date().toISOString(),...data})+'\n');
 const children=new Set();
 const exercised=new Set();
 const stopped=new AbortController();ctx.effect(()=>()=>stopped.abort());
 const stages=new Set();
 const finishable=new Set();
 const isChild=s=>s?.header?.origin==='subagent'||s?.header?.delegationDepth>0;
 const status=(agent)=>{let g;try{g=ctx.goals.get(agent);}catch{}return g?{id:g.id,revision:g.revision,phase:g.phase,activation:g.activation}:null;};
 ctx.on('subagent/start',info=>{children.add(info.id);write({type:'subagent/start',id:info.id,parent:info.parentSessionId,provider:info.provider});});
 ctx.on('subagent/end',info=>{children.delete(info.id);write({type:'subagent/end',id:info.id,parent:info.parentSessionId,stopReason:info.stopReason});});
 ctx.on('goal/changed',({agent,change})=>{if(!isChild(agent.session))write({type:'goal/changed',session:agent.id,operation:change.operation,goal:status(agent)});});
 ctx.on('agent/status',({agent,status:state})=>{
  write({type:'agent/status',session:agent.id,child:isChild(agent.session),state});
  if(config.exerciseLifecycle && state==='idle' && finishable.has(agent.id)) {
   queueMicrotask(()=>{
    if(stopped.signal.aborted||ctx.agents.get(agent.id)!==agent||agent.status!=='idle')return;
    const goal=ctx.goals.get(agent);if(goal?.phase==='active')ctx.goals.complete(agent,{id:goal.id,revision:goal.revision});
    write({type:'test/complete',session:agent.id,goal:status(agent)});
   });
  }
  if(!config.exerciseLifecycle||isChild(agent.session)||state!=='idle'||!stages.has(agent.id)||exercised.has(agent.id))return;
  exercised.add(agent.id);
  void (async()=>{
   for(const operation of ['pause','resume','block','resume','disarm','resume']) {
    await delay(350,undefined,{signal:stopped.signal});
    if(ctx.agents.get(agent.id)!==agent||agent.status!=='idle')throw Error('阶段间状态变动测试要求根代理仍空闲');
    const current=ctx.goals.get(agent),ref={id:current.id,revision:current.revision};
    if(operation==='disarm')ctx.goals.disarm(agent);
    else if(operation==='block')ctx.goals.block(agent,ref,{code:'isolated-test',message:'隔离验证目标阻塞状态'});
    else ctx.goals[operation](agent,ref);
    write({type:'test/goal-transition',session:agent.id,operation,goal:status(agent)});
   }
  })().catch(error=>{if(!stopped.signal.aborted)write({type:'test/failure',message:error.message});});
 });
 ctx.on('session/event',(session,event)=>{
  if(isChild(session)||!['turn/start','turn/end'].includes(event.type))return;
  const agent=ctx.agents.get(session.id);const progressing=[...children].filter(id=>ctx.agents.get(id)?.status==='running');
  if(event.type==='turn/end'&&progressing.length>0)stages.add(session.id);
  if(event.type==='turn/end'&&event.data?.reason?.kind==='completed'&&children.size===0&&stages.has(session.id))finishable.add(session.id);
  write({type:event.type,session:session.id,seq:event.seq,reason:event.data?.reason?.kind,goal:agent?status(agent):null,progressingChildren:progressing.length});
 });
}
