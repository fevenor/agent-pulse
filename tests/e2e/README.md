# 端到端测试

测试使用临时数据库和回环监听，不修改 Git。默认测试不向手机发送；真实手机脚本须明确传入 `--send`。宿主测试保留临时诊断目录，容器和手机测试清理自身资源。原始输出如需保存，重定向或复制到 Git 忽略的 `tmp/verification/`；提交的开发记录只保留脱敏后的命令、结果与边界，不提交原始日志、截图或机器路径。构建前提：

```sh
pnpm --dir adapters/opencode install --frozen-lockfile --ignore-scripts
bash scripts/build/package-adapters.sh ./dist/repository 1
```

## Codex

```sh
bash scripts/build/build.sh
uv run --offline --no-project python tests/e2e/codex_native.py
```

使用已安装的Codex和本地 Responses 模拟服务，单实例串行运行，不调用在线模型。脚本从当前本机Codex适配产物生成隔离签名包，不依赖完整发布仓库；当前Linux 0.169.0已验证。临时项目中的 `hooks.json` 由真实 Bridge 安装，捕获原生SessionStart、UserPromptSubmit、PostToolUse、Stop、SessionEnd，并核对Hub历史及适配器运行版本。覆盖直接报错、真实本地命令后报错（包括429）及流中断后重试成功；每轮只允许一条最终完成或失败，结束后不能残留running。测试目录位于忽略的`tmp/`，不改正式服务或发送手机。名称索引使用隔离替身，验证真实 Stop hook 获取新名称及同 ID 更新，不等同交互 `/rename` 验收。

测试在本次调用中信任自己生成并审阅的 hook，不持久修改用户信任设置，不读取用户模型配置。`projects` 通过 TOML 内联表传递临时目录的信任值；不能把带引号路径的点分参数误当成 TOML 表。正式安装仍由用户在 Codex 中确认 hook 信任。

## qoderclicn

使用已登录的 qoderclicn 1.1.85，会产生一条真实 DeepSeek-Flash 请求。模型参数为 `dfmodel`；脚本检查宿主未回退到 auto。工具、MCP 和会话持久化均关闭，不访问项目文件内容。

准备专用空测试目录，先在其中启动 qoderclicn，由宿主正常确认该测试项目可信，然后退出。不要指定日常工作项目。未信任的项目可能正常回答但不执行 hook；脚本会以缺少原生事件判为失败。

```sh
AGENT_PULSE_QODER_WORKSPACE=/专用测试工作区 uv run --offline --no-project python tests/e2e/linux_services.py
```

脚本暂时写入该目录的 `.qoder/settings.json`，结束时恢复原内容；若外部在测试中修改该文件，则保留外部修改。默认新建的临时目录通常尚未被宿主信任，适合定位加载限制，不保证直接通过。

验证签名包安装、真实 hook、Bridge 转发、Hub 入库、完成后会话关闭仍保留提醒、本地 HTTP 推送以及实际运行版本。等待 Hub 启动保护窗口会消耗约 35 秒。结果写入临时目录的 `evidence.json`；本地请求成功不代表手机实收。

## OpenCode

```sh
AGENT_PULSE_PACKAGE_SMOKE=1 pnpm --dir adapters/opencode smoke
```

需要 OpenCode 2.0.20，并先构建当前独立包。使用临时配置和插件仓库，验证独立包 loader、原生连续改名、同一会话身份、等待/未读保持、表单、已读及 Hub 强制重启恢复；版本从当前清单读取，旧产物会提示重新打包。默认不调用模型；需要另做真实模型测试时使用 build 角色及 OpenCode 提供的免费模型。具体脚本位于 `adapters/opencode/test/smoke.ts`。

## 管理网页与跨平台包

```sh
pnpm --dir web/hub build
bash scripts/build/build.sh
uv run --offline --no-project python tests/e2e/hub_web.py
uv run --offline --no-project python scripts/check/test_merge_adapter_repositories.py
```

网页测试需要已安装的 agent-browser 和 Chromium，启动独立浏览器会话与真实 Hub，验证备注不覆盖原生名称、同 ID 改名、旧名称过滤、无名称不展示后台 ID及来源状态、归档/生效状态计数及筛选、友好名称搜索、恢复自动跟随、未读保留和明确已读、移动布局。使用临时数据，截图留在临时诊断目录，结束后关闭自建进程。包合并测试只使用本地合成 ZIP，覆盖跨平台合并、通用插件内容去重、冲突与损坏拒绝，并已纳入 Linux/Windows Workflow。

Hub RC 发布仓库准备测试使用一次性密钥与合成包，不读取正式发布私钥：

```sh
uv run --offline --no-project python scripts/check/test_prepare_hub_release.py ./bin/agent-pulse-adapters
# 可选：先构建默认 Hub 镜像，再验证签名仓库覆盖、容器健康及自动公钥发现。
uv run --offline --no-project python scripts/check/test_prepare_hub_release.py ./bin/agent-pulse-adapters \
  --docker-base agent-pulse-hub:default-check --docker-smoke
```

第二条命令启动一次性 Hub 容器并在退出时清理。失败时容器状态和日志写到 Git 忽略的 `tmp/`。

## 常规可靠性测试

`bash scripts/check/check.sh` 包括 Go 竞态检测、本地网络集成、TypeScript 类型检查、映射样例和 Web 构建。Relay 离线队列、双向连接和适配包经中继下载在 Go 集成测试中验证；同机隔离状态目录模拟多个主机，不能替代物理多机部署验收。

Windows 联调先用 `scripts/build/build.ps1 -DevelopmentTools` 生成 `bin/dev/` 测试服务 和 `scripts/check/check.ps1 -Tray -Integration`。Rust 中的真实服务测试默认忽略，`-Integration` 显式启用并验证 Windows Hub/Relay、客户端离线已读和重启恢复。Windows 安装器测试在普通 Go 检查中运行。

默认 `scripts/build/build.ps1` 只提供用户 Tray，`scripts/build/build.ps1 -Demo` 提供前台演示。关闭其他 Tray 实例后执行 `uv run --offline --no-project python tests/e2e/windows_desktop.py`，验证发布程序多尺寸图标资源、发布参数拒绝、中文空格便携目录和不同启动工作目录、跨安装路径且不同配置的单实例拦截、内置 Bridge 启动和父进程结束后的清理；测试不操作桌面界面。加入 `--with-demo` 时，检查发布/演示二进制的 GUI/控制台子系统和演示专属文案隔离，另在测试专属隐藏控制台验证默认不打开设置、前台日志、真实 Ctrl+C 正常退出、不读取指定生产配置且不产生生产状态。须先构建 `-Demo`。Rust 单元测试在临时目录创建真实 `.lnk` 验证自启动维护，不向系统启动文件夹写入，不写注册表；禁用状态解析单独验证。原生菜单、悬浮拖拽、窗口滚动缩放和真实登录启动仍需单独验收。

Windows 与 Debian 的双来源联调使用 `uv run --offline --no-project python tests/e2e/windows_wsl.py`；前提是已构建 Windows 程序、测试标签的 Docker 镜像和 Linux Bridge，准备命令见 [Windows 开发](../../docs/windows-development.md#debian-与容器)。脚本清理自己创建的临时容器、文件与进程，不使用真实 Agent 或手机配置。

## ZCode Windows 桌面

需先退出其他 Tray，构建 `scripts/build/build.ps1 -DevelopmentTools` 和 `scripts/build/package-adapters.ps1 -NativeOnly`，已安装并登录 ZCode 3.17.2。以下测试会临时管理指定的 ZCode 用户钩子配置，必须先获用户授权；不用于无人知情的常规 CI。

```powershell
# 此命令保持运行；就绪后按下一段操作桌面。
uv run --offline --no-project python -X utf8 tests/e2e/windows_zcode.py serve --directory tmp/zcode-native
# 在第二个终端执行验证与清理。
uv run --offline --no-project python -X utf8 tests/e2e/windows_zcode.py verify --directory tmp/zcode-native
uv run --offline --no-project python -X utf8 tests/e2e/windows_zcode.py stop --directory tmp/zcode-native
```

`serve` 创建无手机渠道的隔离 Hub、临时签名的 ZCode 包和正式 Tray，实际由内置 Bridge 安装钩子。就绪后在 ZCode 新建无项目任务，选择 GLM-5.3-Flash，发送一条不调用工具的简短请求并等待完成；`verify` 核对开始/继续/完成事件、非空最终回答、实际运行版本和 Tray 未读。模型选择由桌面确认，脚本不自行调用模型。缺少这些事件应判失败，不能只看回答成功。

需要验收原生提问时，在同一专用会话中让宿主实际调用提问工具、检查问题/选项并回答，再执行 `verify --require-question`；测试会核对非空提问正文及没有重复批准。文本中出现问号不等于原生提问事件，合成事件不能替代宿主验收。

默认配置为用户目录下的 `.zcode/cli/config.json`，可用 `--zcode-config` 指定其他测试配置；原配置备份保存在该忽略目录。`stop` 或一小时超时会停止自建进程并移除测试钩子，保留其他配置和钩子。整个测试目录含私人配置备份，不能提交或公开分发。

## ZCode Server Linux（WSL / SSH）

在Server所在Linux用户下运行，使用已经构建并核验的Linux Hub、Bridge、签名工具及ZCode适配器；用户安装流程不调用编译器。默认读取`.zcode/cli/config.json`，配置尚未创建也可安装，但必须先安装有效的ZCode Server。桌面连接同一用户和专用空项目，模型账号、测试请求及修改钩子须先获使用者授权。

```sh
uv run --offline --no-project python tests/e2e/zcode_linux.py serve \
  --directory tmp/zcode-linux-native \
  --binaries /已核验的Linux程序目录 --adapter-source /已核验的ZCode适配器目录
# 在另一终端验证；真实提问及内部子任务完成后使用两个验证参数。
uv run --offline --no-project python tests/e2e/zcode_linux.py verify \
  --directory tmp/zcode-linux-native --require-question --require-child
uv run --offline --no-project python tests/e2e/zcode_linux.py stop \
  --directory tmp/zcode-linux-native
```

脚本启动仅监听回环、无手机渠道的隔离Hub及独立Bridge，使用一次性签名密钥，不读取或替换正式发布公钥、不更改既有Bridge服务。桌面选择对应WSL或SSH项目，新建专用任务并执行不访问文件的短回复、原生提问及内部子任务；普通问号文本不算提问，Hub中没有子会话也需结合原生数据库或工具调用确认实际产生过子任务。取消和崩溃不由正常完成推断。

验证开始/继续/正常完成、非空正文及运行回执；`--require-question`核对原生问题正文，`--require-child`只读核对原生父子记录及Hub过滤。数据仅是隔离Hub实收，不自动等于Tray弹卡或手机实收。SSH目标可复制相同预构建及脚本，使用`--manifest`显式指定Linux清单；不为连接方式另建适配代码。

`stop`及异常退出仅移除本测试拥有的钩子，测试期间的其他修改保留；未发生外部修改时精确恢复原文件，原先不存在的纯测试配置被撤销。备份和结果留在忽略的`tmp/`，不可提交或公开分发。撤销边界回归为`uv run --offline --no-project python scripts/check/test_zcode_linux_harness.py`。

## Antigravity 普通启动与 ACP 过滤

```sh
uv run --offline --no-project python tests/e2e/antigravity_acp.py
```

默认执行真实 ACP 初始化和专用空会话创建，不发送 prompt。另向本机入口发送明确标注的合成进程探针，核对实际 ACP 进程的识别和 `filtered` 回执；它不代替原生 hook 实测。脚本按 ACP 会话精确核对回执，并比较 ACP 前后运行记录，不因普通任务留下的回执文件或 Hub 无事件就声称完整过滤已验收。空会话没有产生原生 hook 时明确报告部分验证。

需要验收普通 CLI 的完整真实任务时，先取得账号/模型授权并准备由宿主正常确认可信的专用项目，再显式使用 `--model 已授权模型 --workspace /专用测试工作区`。它直接执行原生 `agy --model ... --print ...`，不包装、不绑定，不批准工具。模型完成、原生 hook、Hub 入库分别核对。本机回执旁观器只透传事件和 PID 并记录安全字段，不生成原生事件；它仅用于测试，不是部署组件。配置和数据库均隔离；源代码及假宿主进程测试不能替代此实测。

## 真实手机渠道

```sh
uv run --offline --no-project python tests/e2e/phone_channel.py --send
```

先在本次进程环境中提供 `CODEX_NOTIFY_API_URL`；脚本不会默认读取任何开发机的私人通知脚本。兼容已有通知脚本时可显式传入 `--script <脚本路径>`，仅在环境变量缺失时解析其中已知的渠道字面量，不执行脚本。密钥和完整 URL 不写入文件、命令参数或证据。Hub 向临时本地转发器发送，转发器最多调用真实渠道一次，并仅保留 HTTP 状态、数值/布尔业务码及是否出现成功提示。该转发器用于核对真实响应，不作为正式部署组件；正式 Hub 直接调用渠道并解析业务状态。收到成功响应后仍需在手机上核对实收。

## 镜像部署与恢复

```sh
uv run --offline --no-project python tests/e2e/relay_containers.py \
  --arch amd64 --hub-image agent-pulse-hub:test-amd64 --relay-image agent-pulse-relay:test-amd64
```

先按 [镜像说明](../../docs/images.md) 构建。需要 Linux Docker；测试只创建随机名称的容器和卷，使用回环端口、宿主网络及临时测试令牌。覆盖未鉴权拒绝、离线 503、离线持久化、重复投递、Relay/Hub 强制终止后的恢复、反向查询、页面与已读。结束后移除自身容器和卷。`--arch arm64` 需要 arm64 主机或已注册的 QEMU；模拟运行不等于真机验收。

## DSH目标模式

先构建当前Linux Hub/Bridge并放在bin/，使用已安装DSH的主机运行。提供专用目录、已授权模型路由的overlay、headless profile的package.json；脚本只抽取模型路由和默认模型，不复制日常插件配置。需要账号时显式提供凭据文件，副本只保存在权限受限的临时目录。源码、原始输出和凭据都不应传入公开仓库。

示例：

    uv run --offline --no-project --with pyyaml python tests/e2e/dsh_goal_native.py --directory /tmp/pulse-goal-test --dsh /已安装目录/dsh --provider-overlay /私有路径/model-overlay.yml --profile-package /私有路径/headless/package.json --run-model

脚本通过Volta运行Node（默认24.14.1，可用--node和--volta指定已验证版本），仅使用当前已授权模型；产生真实模型请求和两个并行子代理，其中一个运行sleep 35。验证第一份主轮次结果在子任务仍执行时同时有效未读且running，Goal最终完成后idle，仅一个主会话。额外--exercise-lifecycle会由测试辅助插件调用宿主公开pause/resume/block/disarm/complete接口，确认状态变化保留结果未读；不把辅助完成等同模型自主判断。--verify-only可复核已保存证据而不再次调用模型。

自动检查使用200秒上限、最多3个Goal续轮和受限输出；无手机渠道、不修改日常服务或profile，不用模拟事件替代真实子任务。Windows本机未安装DSH时应连接实际Linux宿主测试。
