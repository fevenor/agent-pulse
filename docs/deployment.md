# 部署指南

本文面向首次部署的使用者和执行部署任务的 Agent。按顺序完成 Hub 和 Bridge；需要跨公网访问时再配置 Relay。所有地址、目录、主机标识、镜像标签和公钥示例都需要替换，不使用开发者的私人环境作为默认值。

## 组件与准备

| 组件 | 部署位置 | 所需环境 | 配置与持久数据 |
| --- | --- | --- | --- |
| Hub（会话中心） | 一台可信内网服务器 | Docker Engine 和 Compose 插件 | Hub 镜像自带默认配置与该 RC 的签名适配仓库；独立数据卷保存 SQLite |
| Bridge（本机接入） | 每台运行 Agent 的 Linux 主机或 Windows 环境 | Linux 用户 systemd、Bash、curl；安装预构建无需编译器 | `bridge.yaml`；适配包与安装状态目录；事件队列只在内存 |
| Relay（公网中继，可选） | 公网服务器 | Docker/Compose、域名及支持 WebSocket 的 HTTPS 代理 | `relay.runtime.yaml`；独立数据卷保存待转交事件 |
| Tray（桌面通知） | Windows 桌面 | 已构建的 Windows 便携包 | 程序旁 `tray.yaml` 和 `data/`；可托管本机 Bridge |

开始前确定：Hub 内网地址、目标架构、运行的 Agent 及版本、是否需要 Relay、手机渠道请求格式。Bridge setup 会为每个接入环境生成稳定主机指纹，默认采用系统主机名显示；需要跨主机统一命名时在 Hub 管理页修改。已有服务先检查并备份配置和数据，避免重复创建 Hub、重新生成签名私钥或覆盖 Agent 配置。获取源码、提交或推送等 Git 操作按使用者授权范围执行。

部署 Hub/Relay 已发布镜像不需要 Go、Node.js 或 Rust。用户安装 Bridge 只需要 Bash、curl 和常用系统工具，不需要编译器。构建维护者使用 Go；构建适配包使用 Go 和 Volta 管理的 Node.js/pnpm。`scripts/build/package-adapters.sh` 当前命令包按构建目标架构输出，OpenCode另带amd64/arm64控制入口；不能将amd64命令包用于arm64；其他架构的构建边界见 [适配器文档](adapters.md)。

## 1. 部署 Hub

当前公开版本为 [v0.6.1](https://github.com/fevenor/agent-pulse/releases/tag/v0.6.1)，为稳定版本。以下命令显式选择该版本；安装其他版本时以对应发布说明为准。Docker 容器自带默认配置、管理网页、适配包公钥与签名仓库；普通使用者不需要准备 Hub YAML 或适配仓库。

```sh
docker volume create agent-pulse-hub-data
docker run -d --name agent-pulse-hub --restart unless-stopped \
  -p 127.0.0.1:18700:18700 \
  -v agent-pulse-hub-data:/data \
  ghcr.io/fevenor/agent-pulse-hub:v0.6.1
```

访问 `http://服务器本机:18700/healthz` 应返回 `status: ok`，根路径应显示管理页面。默认只开放服务器本机访问；若同一可信内网其他设备需要访问，可将端口绑定地址从 `127.0.0.1` 改为服务器的可信内网 IP。可信个人内网可不设置共享令牌；公网入口必须使用访问控制与 TLS，不要直接暴露免鉴权服务。

如 Hub 需要鉴权，先创建权限为 600 的环境文件 `hub.env` 并在其中设置 `AGENT_PULSE_TOKEN`；重建容器时用 `docker run --env-file hub.env ...` 传入，在 Bridge/Tray 配置同一令牌。若需 Relay，也在该文件中设置 `AGENT_PULSE_RELAY_URL` 和 `AGENT_PULSE_RELAY_TOKEN`，Bridge/Tray 会从 Hub 自动获取。手机推送与自定义 Push 渠道属于额外的 Hub 高级配置。也可使用 [默认 Compose 文件](../deploy/compose/hub.image.yaml)，填写镜像版本和端口绑定即可。不要在命令参数中直接输入真实令牌或将其提交到版本控制。
## 适配仓库独立维护（0.6.1）

该功能首次上线需更新Hub和Bridge（Windows内置Bridge随Tray重新构建分发），将已有Bridge配置中的`poll_seconds`改为`min_check_seconds`，不保留旧字段解析；之后普通新增Agent及adapter/hook更新只需发布签名包，不再更新核心程序。Hub默认每天上海时间02:00检查独立适配发布，时间/时区可配置，也可关闭；管理员使用`--update-adapters`或`--import-adapters`手工更新，详见[仓库更新设计](adapter-repository-update-proposal.md)。

镜像`/repository`只作首次种子，可写仓库默认`/data/adapters`并随原数据卷保存，已有索引和公钥不被镜像覆盖。自行部署时设置可写`adapter_directory`；初始种子可通过`adapter_seed_directory`指定，固定公钥沿用原值。升级前备份原仓库、公钥及配置，不生成新身份或公钥，不清理业务数据库。

Bridge每次启动检查一次；setup/手工同步默认最小间隔300秒，`--force-sync`可立即检查，失败使用可信本地副本。运行中及重连不检查，紧急更新需手工同步或重启。包更新与hook文件同步提交；宿主是否立即加载按其规则确认，不主动终止Agent。ZCode Server仍使用旧配置时，可先仅断开并重连桌面连接（远端任务继续运行），再核对真实事件；不把installed当作已加载。

## DSH目标模式事件升级

启用DSH0.1.4前，先更新Hub、实际接入该DSH的Bridge及其配置的Relay，以识别session_state及session.observed并保障中继切换；只换适配包会被旧严格校验端拒绝。未接入DSH的Bridge和Tray无需因此升级。保留现行数据库、来源、公钥及已读，部署顺序和事件语义见[目标状态设计](dsh-goal-state-assessment.md)，不要把未发布源码包当作现有Release附件。

DSH既有进程须实际加载新插件，以runtime/dsh.json及Hub上报的running版本核对，不能只看installed或插件管理页的新路径。宿主支持热重载时，先确认没有在途主任务、子任务或仍启用的目标，再通过宿主插件管理接口重载本插件；其他插件和会话保持。

## 发布维护者：自定义适配包或准备 RC 镜像

普通使用者可跳过本节。Hub 正式 RC 镜像由发布者使用一套长期保管的私钥，随 RC 一并构建签名仓库；私钥不进入 Git、镜像或客户端。自建包与正式发布步骤见[适配包发布说明](adapters.md#发布者构建与签名)。

单独维护 Hub 的部署者可仍使用 `deploy/compose/hub.runtime.yaml` 覆盖内置默认配置，或将自己的签名仓库挂载到 `/repository`；该操作仅适用于高级自建流程。Bridge 始终只需配置 Hub 地址，并从可访问的 Hub 获取签名公钥与 Relay 信息。

## 2. 在 Linux 主机安装 Bridge

用户安装始终下载已完成构建的 Linux Bridge，不在目标主机编译。安装器识别 `uname` 返回的系统与架构，下载 `agent-pulse-bridge-linux-amd64` 或 `agent-pulse-bridge-linux-arm64`，读取同一 Release 的 `SHA256SUMS.txt` 并核对二进制格式。源码/raw入口默认选择脚本标注的公开推荐版本；显式 `--version latest` 仅选择稳定版，`--version v版本` 可固定公开候选。历史Release附件保留原构建快照；当前用户入口统一使用raw脚本。

安装当前稳定版时，可在交互终端一条命令下载、安装、逐项设置并启动用户服务：

```sh
set -o pipefail
curl -fsSL https://raw.githubusercontent.com/fevenor/agent-pulse/main/scripts/install/bridge.sh \
  | bash -s -- --version v0.6.1
```

安装脚本统一从上述 raw 入口读取，也可保存后执行；不再要求从 Release 下载安装脚本。无参数默认交互配置与启动，`--install-only` 只安装程序与服务定义，已有 Bridge YAML、服务自定义和固定公钥保留。正在运行的旧 Bridge 需先确认队列清空并停止，安装器才允许替换并备份旧二进制。公开推荐为0.6.1；试用未公开候选使用已下载、已校验的文件，不能匿名下载草稿。

其他候选若仍为草稿或附件缺失，安装明确失败，不回退到源码编译。仅本次测试或离线部署可由维护者提供已构建文件与核验摘要，显式使用：

```sh
bash scripts/install/bridge.sh --version "v已构建版本" \
  --file "/维护者提供的二进制路径" --sha256 "对应64位摘要"
```

该入口只复制预构建，仍校验摘要和架构；不要求目标用户安装 Go。Linux arm64 Bridge 的存在不表示当前 amd64 命令适配包可直接用于 arm64，受支持的适配包范围仍以清单为准。

源码/raw入口无参数或显式--setup会进入配置；若选择只安装，则手动执行 `agent-pulse-bridge setup`。按提示填写 Hub 地址，再逐项选择启用、禁用或跳过的受支持 Agent。setup 会创建稳定随机主机指纹、默认采用系统主机名作为显示名，并列出本次修改的 Agent 配置文件。允许配置页面上的 Hub 地址为可信内网 HTTP；公网部署应使用 HTTPS 和访问控制。Relay 和适配包发布公钥均由 Bridge 直连 Hub 获取，公钥首次固定后若发生变化会停止同步并要求核验。

配置开始前先说明接下来的操作；逐项显示 Agent 名称、版本、自动识别的配置路径与当前状态，结束后给出结果清单，再提示以后可用 setup 修改。OpenCode 优先沿用已有 opencode.json，其次采用 opencode.jsonc，已有 Bridge 中的明确路径始终优先；不要求用户额外手填路径。仅本次启用且配置完成的 Codex CLI 需要在 `/hooks` 审核并信任钩子，不给其他正常接入增加额外授权提示。Antigravity 与其他 CLI 一样直接启动；ACP 调用和子代理运行不发送给用户。RC3支持合法JSONC注释与尾逗号并保留非本软件内容；无效结构或重复键仍拒绝覆盖。有效Bridge配置的部分接入失败不阻断服务启动，报告保留失败。该修复不回写公开RC2产物。

对于需要脚本化部署的高级使用者，可手工配置 `~/.config/agent-pulse/bridge.yaml`，其中 `source_id` 应沿用 setup 已生成的值：

```yaml
listen: "127.0.0.1:18702"
source_id: "setup 生成的稳定主机指纹"
host_name: "" # 留空时使用系统主机名
hub_url: "http://服务器内网地址:18700"
adapters:
  directory: "/home/your-user/.local/share/agent-pulse/adapters"
  min_check_seconds: 300
  managed:
    codex: "/home/your-user/.codex/hooks.json"
    qoderclicn: "/home/your-user/.qoder-cn/settings.json"
    antigravity: "/home/your-user/.gemini/config/hooks.json"
    opencode: "/home/your-user/.config/opencode/opencode.json"
```

`managed` 决定安装器可改写的文件范围，不应列入未安装的宿主。各宿主受支持版本见适配器 `manifest.json`；超出范围时查看同步结果，不绕过 Agent 主版本政策和包完整性校验。
若 Agent 在用户目录安装，创建 `~/.config/agent-pulse/environment`，写入实际 PATH，不能依赖 systemd 读取 shell 启动配置：

```dotenv
PATH=/home/your-user/.local/bin:/home/your-user/.opencode/bin:/home/your-user/.volta/bin:/usr/local/bin:/usr/bin:/bin
```

然后执行：

```sh
chmod 600 "$HOME/.config/agent-pulse/bridge.yaml" "$HOME/.config/agent-pulse/environment"
"$HOME/.local/bin/agent-pulse-bridge" sync-adapters --config "$HOME/.config/agent-pulse/bridge.yaml"
systemctl --user daemon-reload
systemctl --user enable --now agent-pulse-bridge
systemctl --user is-active agent-pulse-bridge
curl --fail http://127.0.0.1:18702/healthz
```

手工同步使用当前 shell 的 PATH；服务启动后还应在管理页检查适配状态，确认 service 的 PATH 同样可找到宿主。用户服务若要在退出登录后继续运行，需要系统管理员启用该用户的 linger。Bridge 必须保留回环监听；同机 Windows 与 WSL 作为不同观察环境分别运行 setup，生成不同的主机指纹。

0.6.1已包含ZCode Server Linux接入。获得已核验的Linux Bridge及对应签名包后，在Server所在主机、相同用户运行setup，向导读取当前Server安装并管理该用户`.zcode/cli/config.json`；已有配置沿用来源标识、公钥和目录。WSL与SSH使用同一Linux流程，Tray不管理远程Bridge；具体范围见[ZCode Server接入说明](adapters.md#zcode-server-的-linux-接入)。包选择仍遵循实际平台及宿主版本。

若配置 token 或 Relay token，可以使用权限为 600、版本控制外的 Bridge YAML 保存。若使用 `${env:变量名}`，这些变量必须同时在 systemd 服务及各 Agent 的 hook 进程环境中存在；仅放在 systemd 的 EnvironmentFile 会导致交互式 Agent hook 加载配置失败。

配置完成后可以正常启动所选 Agent。Codex CLI 需先在 `/hooks` 审核钩子，重启 daemon 本身不代表已信任；Qoder 原有的项目/命令信任流程保持不变，不是安装脚本新增的授权步骤。若旧进程仍未加载新配置，按下文故障排查处理，不将所有 Agent 的手工重启写成安装必选操作。Antigravity 保持原来的 `agy` 启动命令；`agy acp` 的运行事件会被过滤。

Windows Tray 的便携包、`tray.yaml` 和内置 Bridge 管理见 [Windows 客户端](windows-client.md)，不要把上述 Linux systemd 步骤照搬到 Windows。

## 修订RC4的本机接入

修订RC4使用Linux/WSL Unix套接字和Windows命名管道，不再绑定本机TCP端口。安装公开RC4或更新候选时以[本机IPC配置与升级](local-ipc.md)为准：停止前核对旧队列，备份后仅清除原listen端口设置，保留来源身份、公钥和其他私人配置，替换后同步适配器再启动。健康检查使用agent-pulse-bridge health --config配置路径，而不是对新Bridge执行curl。

## 3. 可选：部署公网 Relay

在公网服务器建立独立目录，复制 `deploy/compose/relay.image.yaml` 为 `compose.yaml`，复制 `relay.runtime.yaml` 到同一目录。创建权限为 600 的 `relay.env`：

```dotenv
AGENT_PULSE_RELAY_IMAGE=ghcr.io/fevenor/agent-pulse-relay:v0.6.1
AGENT_PULSE_RELAY_TOKEN=替换为生成的随机令牌
```

在该目录执行 `docker compose --env-file relay.env -f compose.yaml config --quiet`、`pull`、`up -d`。默认仅绑定 `127.0.0.1:18701`；用 [Nginx 示例](../deploy/proxy/relay.nginx.conf) 配置域名和有效证书，保留 WebSocket Upgrade 及 `X-Forwarded-Proto` 转发。代理在容器中时，需按实际容器网络调整 `proxy_pass`，不能将其回环地址当作宿主地址。

在 Hub 的环境变量中加入相同的 `AGENT_PULSE_RELAY_TOKEN` 和 Relay 外部 HTTPS 地址 `AGENT_PULSE_RELAY_URL`。例如 Compose 环境文件中设置：

```dotenv
AGENT_PULSE_RELAY_URL=https://relay.example.invalid
AGENT_PULSE_RELAY_TOKEN=与Relay部署一致的令牌
```

使用 Compose 时编辑 `hub.env` 后执行 `docker compose up -d --force-recreate`。若原先使用 `docker run`，需停止并删除原容器，再用相同数据卷重建容器并添加 `-e` 变量；SQLite 保留在原命名卷中。Hub 主动连接 Relay，不必开放 Hub 公网入站。新版 Bridge 与 Tray 直连 Hub 发现并缓存 Relay 配置，手工配置仍优先。缓存含中继凭据，应和便携配置一并保管。本项目组件和适配包应使用匹配的现行候选构建，不维护旧接收器版本门槛，详见适配器说明。

验收公网 `/healthz` 返回 `hub_connected: true`；业务接口无凭据应返回 401；带凭据访问 `/api/v1/snapshot` 应与 Hub 的 `run_id` 一致。健康接口免 token 不代表业务接口免鉴权。公网必须 HTTPS/WSS，仅字面回环 IP 允许 HTTP。

## 4. 验收、手机推送与升级

1. Hub 根地址显示管理页，设备列表出现当前 Bridge 和 Tray。
2. 适配器页面中 `installed` 与预期版本一致；真实启动一次宿主后 `running` 也应更新。
3. 用专用测试会话执行一轮短任务，核对来源、会话状态和桌面实收；合成 `emit` 只能验证网络入口，不能代替原生 hook 验证。
4. 配置手机渠道后，分别验证接口接受、App 收件和系统通知；Tray在线、状态可信且未锁屏/未离开时手机任务会被跳过，这是当前通知规则。
5. 需要 Relay 时，用隔离测试 Bridge 配置不可达的 Hub 地址，验证中继投递及 `relay` 设备路径；不要为测试停掉正式 Hub。

手机请求方法、参数、通用字符上限及本地测试接收器见 [Linux 运行说明](linux-quickstart.md#手机-http-渠道)。无手机渠道时保持 `push: []` 即可，不影响桌面通知。

| 现象 | 优先检查 |
| --- | --- |
| Hub 健康但无管理页 | 非容器部署是否配置 `web_directory`、是否已构建页面 |
| 适配索引 404 | 确认部署的是完整 RC 镜像，而非未附加签名仓库的内部应用构建；自建仓库时检查 `/repository/index.json` 与容器读取权限 |
| 服务在线但没有原生会话 | 宿主是否重新加载、hook 是否已信任、managed 路径和版本是否匹配 |
| 手工同步成功，服务同步失败 | systemd PATH、配置所引用环境变量及文件权限 |
| Relay 健康但 `hub_connected: false` | Hub 中继地址和 token、HTTPS/WebSocket 代理、出站网络 |
| 只有 App 收件、无系统通知 | 渠道/设备长度限制、App 前后台和系统权限，不能只看 HTTP 状态 |

查看 `journalctl --user -u agent-pulse-bridge` 或 Compose 日志时不要公开密钥、完整渠道 URL 和原始事件正文。升级前记录镜像版本并备份配置、适配包和 SQLite；数据库使用在线备份能力或停服务复制数据库及 WAL，不只复制正在写入的主文件。当前开发阶段不保证不同结构间的数据互用；结构变化时经明确授权重建，备份只用于对应结构的恢复；不要运行 `down -v` 删除数据卷。Bridge 停止会丢失内存中尚未发送的事件，应先确认队列清空。

## 从公开 RC2 升级到 RC3

本节仅适用于公开 `v0.5.0-rc.2` 到 `v0.5.0-rc.3`，不承诺任意旧开发版本的数据互用。本次未改变 Hub/Relay SQLite、Tray 本地状态/偏好或 Bridge 安装状态格式，不需要迁移、重建数据库或重新 setup。

- **Hub/Relay**：备份配置与数据，替换对应镜像并保留原数据卷、配置和令牌；禁止 `down -v`。数据库备份使用在线一致性备份，或停服务后同时保留 SQLite 与 WAL/SHM。
- **Tray**：正常退出后备份便携目录，替换 `agent-pulse-tray.exe`，保留 `tray.yaml`、Bridge 配置及 `data/`；尽量保持路径，自启动快捷方式无需重建。内置 Bridge 随 EXE 更新，适配包仍由 Hub 同步。新增 `away_after_minutes` 缺省为 10，无需手工补字段。
- **Bridge**：先核对健康接口的 `pending` 为 0，再停止用户服务。安装器 `--install-only` 更新程序、备份旧二进制，保留既有 YAML 与服务；随后同步适配器并启动。队列只在内存，不能把直接强停当作无损升级。

已有 Linux Bridge 可按以下步骤更新；健康地址使用自己配置的 listen，以下为默认端口。第一步返回的待发必须为零，非零时不要继续停止：

```sh
curl -fsS http://127.0.0.1:18702/healthz
```

人工确认健康、`pending: 0` 后执行以下更新段；子 shell 在任何步骤失败时停止，不影响当前交互 shell：

```sh
(
  set -euo pipefail
  systemctl --user stop agent-pulse-bridge
  curl -fsSL https://raw.githubusercontent.com/fevenor/agent-pulse/main/scripts/install/bridge.sh \
    | bash -s -- --version v0.5.0-rc.3 --install-only
  "$HOME/.local/bin/agent-pulse-bridge" check-config --config "$HOME/.config/agent-pulse/bridge.yaml"
  "$HOME/.local/bin/agent-pulse-bridge" sync-adapters --config "$HOME/.config/agent-pulse/bridge.yaml"
  systemctl --user daemon-reload
  systemctl --user start agent-pulse-bridge
  curl -fsS http://127.0.0.1:18702/healthz
)
```

各步失败时先按报告排查，不跳过失败继续启动。更新后检查签名索引和 installed；正常直接启动 Agent 后再核对 running、原生事件及实际通知，不盲目重发历史失败或 unknown 手机任务。

## 源码/raw安装入口

```sh
curl -fsSL https://raw.githubusercontent.com/fevenor/agent-pulse/main/scripts/install/bridge.sh | bash
# 固定公开候选
curl -fsSL https://raw.githubusercontent.com/fevenor/agent-pulse/main/scripts/install/bridge.sh | bash -s -- --version v0.6.1
```

源码/raw入口默认推荐已公开0.6.1；历史Release附件脚本保持构建快照，当前只使用上述raw入口。显式latest只选择稳定版，当前为0.6.1；草稿仍不作为匿名默认下载目标。已有正式渠道模板变更与测试发送另行授权，标题变量对应会话名，正文变量已含主机、事件和内容，不再另外拼标题。

## 整轮终态与失联修订RC4升级

本修订增加采集连接代次，Hub、Bridge、Tray以及Relay均须使用同修订候选；不能只更新直连组件后继续使用旧Relay严格解码新事件。Relay镜像也按同一候选提交和不可变摘要部署，保留原地址、令牌与数据。升级前核对Bridge待发为零，备份既有配置、产物与一致性数据库；不迁移结构、不清空事件或重发历史任务。

Hub启动或采集失联后，未经核对的运行/等待状态显示未知并释放唤醒；恢复连接不会直接复活旧任务，下一次真实状态事件或原生核对后才能重新确认运行。观察登记仅对应当前主会话轮次，不补报过去的模型错误或完成记录；未知不是任务失败，不生成虚构的失败提醒。


## 0.6.0候选部署顺序

候选草稿不能作为匿名默认安装目标；使用已下载并核验的同提交预构建。升级前备份程序、配置和数据库，确认Bridge health.pending为零（包含pending_identity）。先替换需要使用新适配包的Bridge及Windows Tray内置Bridge，再切换Hub的同候选签名仓库；必要时短暂停止自动同步，避免旧Bridge先加载带新增本机身份字段的新包。仅替换二进制不改来源身份、私人地址、令牌、公钥或手机模板。

Hub历史查询新增筛选/定位响应，与新Tray同时更新；网络事件格式和数据库结构保持。已有误入子会话不自动合并或删除。切换失败优先恢复旧程序与适配包选择，保留当前数据库，不能用旧快照覆盖升级期间的新事件。更新完成后核对健康、连接、安装/运行回执及用户侧真实通知；未实际验证的目标主机或手机不能写成已验收。

## 0.6.0第二候选整体通讯升级

本候选更换对象增量及Hub/Relay隧道，Hub、Relay、Bridge、Tray和Web须使用同候选。此前RC4 Relay可转发现有首候选的结论不适用；不要先单独切换Hub破坏中继。先准备全部预构建及回滚副本，核对Bridge和Relay待发，安排整体切换；未具备远程接入的目标仍须由部署者安装并回报，不能当作已升级。

现有Hub/Relay数据库、来源指纹、已读、手机模板与Tray偏好保留；增加独立可重建正文缓存和流量统计，不自动清空现有状态。回滚保留升级期间的新事件和已读。共享签名索引始终递增；预签署但未发布的回滚序号也不复用作其他内容。发布草稿仍不能作为匿名默认下载目标。
