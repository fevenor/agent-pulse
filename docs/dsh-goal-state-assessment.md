# DSH 目标模式的会话状态

## 范围

DSH适配器将主代理一轮产出与整个Goal是否继续分开：阶段结果立即投递，目标仍active且armed时会话继续显示“进行中”。复用宿主目标生命周期，不维护父子任务图，不读取子代理正文，不新增数据库表。实现验证和发布状态见[开发记录](development-status.md)。

Goal是DSH可跨多轮自动继续的目标。phase表示active、paused、blocked或complete；activation区分当前进程是否仍允许自动继续（armed）与停止自动继续（disarmed）。历史active不能单独证明正在执行，宿主重新建立代理时默认disarmed。

## 状态与提醒规则

| 场景 | 会话状态 | 提醒与已读 |
| --- | --- | --- |
| 主代理正常轮次结束，Goal active且armed | running | 照常保存并投递主代理阶段结果 |
| 主代理空闲，Goal暂停、完成、清除或解除自动继续 | idle | 只更新状态，不删除、撤销或标读结果 |
| 主代理空闲，Goal blocked | waiting | 只更新状态，不伪造输入或批准提醒 |
| 目标状态读取失败、仍运行目标的代理释放/插件卸载 | unknown | 保留已有结果；无法确认时不猜成功 |
| 主代理仍在运行或有未决输入/批准 | 沿用真实轮次/等待状态 | 目标变更不提前结束或解除等待 |
| 主轮次失败、中断或达到输出限制 | 沿用原终态规则 | active目标不覆盖明确终态 |
| 真实新主轮次开始或恢复 | running | 沿用此前提醒自动已读规则 |

DSH通过goals.get(agent)读取当前投影，并监听goal/changed、goal/activation-changed和agent/status；同步回调完成后在微任务中核对当前代理实例与状态。只保存本进程已观察会话的必要元数据；未观察历史不会批量补报。卸载按原有队列顺序补交unknown，最多等待800毫秒后终止剩余请求，不延长既有单次IPC和重试界限。

## 最小事件扩展

1. 正常完成事件turn.completed可携带session_state=running，表示本轮结果已产出但会话仍在执行目标；不允许任意覆盖其他终态。该事件继续触发通知。
2. session.observed仅接受running、idle、waiting、unknown，通过based_on_event_id引用最后生效事件，不占用原生sequence。不创建未观察会话，不产生通知，不标读旧结果、不撤销其有效性，不清除人工覆盖。默认关键时间线隐藏这种状态记录，完整活动仍保留。
3. Hub在事务内核对引用、采集连接代次与终态。旧引用、历史事件、旧连接不能覆盖新轮次；普通观察不能解除真实输入/批准等待，unknown可表达观察失效；失败、中断、关闭不能被目标观察复活。
4. 旧采集连接中的继续运行结果仍保留通知，但不能据其恢复running，避免将结果交付和运行可信度混为一谈。
5. 持久化仍使用既有事件载荷、sessions和reads；去重、事务回滚及对象增量同步保持。客户端使用原有会话状态显示，不需要维护Goal副本。

实现入口：[DSH转换](../adapters/dsh/adapter.js)、[宿主观察](../adapters/dsh/index.js)、[公共事件](../go/protocol/protocol.go)、[Hub归约](../go/internal/hub/store.go)。完整字段样例见[阶段结果](../protocol/continuing-result.example.json)与[状态观察](../protocol/session-observed.example.json)。

## 采用的宿主接口与限制

已核对DSH0.2.3-alpha.2随包源码：dsh-goal的types/index/domain提供Goal投影和变化事件；dsh-goal-round-driver在主代理idle时等待subagents.waitForTreeWork后才继续目标。dsh-subagent的capacityOf().running包含启动、驻留和停止的子代理，不用该计数判断执行状态。其他版本的接口变化须单独验证。

直接在完成后补发activity.observed会把刚产生的结果自动已读，本实现不使用该路径作Goal状态观察。子代理独立消息和生命周期仍不进入用户通知，其他Agent及无Goal的后台任务树不纳入本轮扩展。

## 部署与验收

DSH适配包版本0.1.4。Hub、实际接入DSH的Bridge及其配置的Relay须先升级到能识别新增语义的程序，再启用新包；不能只替换插件。旧严格校验端会拒绝新字段或事件，本轮不加入版本门槛或旧字段回退。新包内容不可覆盖0.1.3，发布使用递增签名索引；既有数据库、身份、公钥和已读不重建。

验证同时检查阶段通知、未读、真实子任务仍运行、最终Goal收尾和变更边界；真实下一轮导致旧提醒已读属于既有行为，应与纯状态观察分段核对。隔离测试成功不等于正式实例、手机或Tray前台实收；新语义正式启用须完成相关事件链路升级，无关Bridge和Tray无需同步更新。可复用入口见[DSH端到端测试](../tests/e2e/README.md#dsh目标模式)。
