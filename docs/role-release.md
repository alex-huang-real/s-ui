# S-UI 双制品发布、安装和恢复

适用于 Linux systemd。下文的 `v1.6.10-multi-node.4` 是示例标签，执行前用已验证的实际标签替换。历史 OpenRC 继续使用原有面板入口。发布制品不会自动迁移授权或接管现有运行时。

## 发布前

1. 核对目标提交和 frontend 指针，确认前端已推送。先在目标分支手动运行 Release S-UI，检查 Linux 测试、race、前端和各架构构建。分支预演不发布。自定义标签沿用 `v主.次.补丁-渠道.序号` 格式。只选择一种发布触发方式，避免重复上传。另有 Docker 工作流监听标签。
2. 以同一提交打标签。Release 工作流在标签及发布事件上也执行 Test，测试通过才构建上传。Linux 每个架构生成 `s-ui-linux-<arch>.tar.gz` 和 `s-ui-agent-linux-<arch>.tar.gz`。前者保留旧目录和文件名，后者包含独立 Agent、管理脚本、服务和环境示例。Windows 保持原面板包。独立 sing-box 由管理员另行提供，不随 Agent 包分发。
3. 确认两种包、带固定标签的 install.sh 和 SHA256SUMS 都已上传，再允许客户端更新。核对清单来源、脚本及两个压缩包的摘要。在隔离 Linux 主机执行两者的 `-v`，核对 Release 行与标签一致。基础版本用于历史数据库迁移，不能据此认定制品相同。Agent 心跳沿用同一版本来源。旧 Agent 不一定支持 -v，升级前保存原文件摘要。
4. 复核系统实际单元名、ExecStart、工作目录、环境、运行用户、证书权限、数据库路径、端口、外部内核路径及开机项。工具按下面的标准路径操作。自定义路径或其他守护程序须先核实实际管理来源。准备 Bash、curl、tar、sha256sum、awk、sed、grep、cmp、GNU coreutils、flock、systemctl，创建新账号时需要 useradd 和 nologin，自动查标签需要 jq。

## 安装入口

使用可信发布来源，先独立核对下载的清单。以下命令在同一目录执行。四种角色只选一种。

```bash
grep -E ' [ *]install\.sh$' SHA256SUMS | sha256sum -c -
# 从 Release 下载并已验证的脚本内置标签
bash install.sh --role controller
bash install.sh --role agent
bash install.sh --role all
# 旧命令，或直接从源码使用时显式指定标签
bash install.sh v1.6.10-multi-node.4
bash install.sh v1.6.10-multi-node.4 --role agent
```

| 选择 | 新装行为 | 已有实例 |
|---|---|---|
| 仅标签或 legacy | 保留旧面板安装，包括原系统依赖及服务准备逻辑 | 通过 apply-upgrade，保留原服务定义和数据库路径 |
| controller | 安装 sui，服务设置 SUI_MODE=controller，不执行旧的停止外部 sing-box 步骤 | 只升级已有面板，保留原模式，Legacy 仍是 Legacy |
| agent | 安装独立 Agent 与管理命令，不初始化面板和数据库 | 须先排空并停 Agent。保留现有单元、令牌、环境、证书和状态 |
| all | 预检两个包，先装 Controller，后装停止态 Agent | 保留面板原运行模式。两个步骤独立，后一步失败时核对面板实际版本，单独重试 agent，禁止假定已整体回滚 |

旧标签没有 Agent 包时仅使用旧面板入口。对已有服务逐角色升级，避免 all 同时扩大停机范围。Agent 不会自动启用或启动，已有开机配置也不会被清除。

## 节点初始化

- 二进制在 `/usr/local/bin/s-ui-node-agent`。P2.5 起新装示例 `/etc/s-ui-agent/agent.env.example` 显式使用 `-runtime embedded`，内核随 Agent 一起升级，跳过下文独立内核命令。填写实际端点和凭据后保存到同目录 agent.env。旧单元继续使用原参数，无 -runtime 时按 external 启动，独立程序默认路径为 `/usr/local/bin/sing-box`。
- 切换前排空、核实末次流量、停 Agent 并备份服务和账本。只变更运行参数，保留原状态目录与证书钩子。验证双协议、无 19085 监听、账本和回执。回到 .4 前去掉 -runtime 及其值，恢复独立内核，沿用最新计量。详见[架构设计第 6.3 节](control-data-plane-design.md)。
- 远程节点按 [多节点说明](multi-node.md) 准备 HTTPS 地址、独立令牌文件、证书及续期权限。令牌单独存放，禁止写进命令行或示例。新单元的 s-ui-agent 账号使用 0700 状态目录，环境文件由 root 管理。确认受限用户可读证书。新单元采用 KillMode=mixed，让 Agent 在终止子进程前采样。旧单元需人工核对，不自动改写。
- GTT 本机接管按[架构设计第 7 节](control-data-plane-design.md)执行。使用独立交接目录、同一 SUI_RUNTIME_LOCK 和 `-handoff -state ...`。确认目录及锁在 systemd 沙箱内可写，两个服务能看到同一个锁文件。不要使用 PrivateTmp 隔离的临时路径。确认内嵌 Core 停止、控制面已改为 controller、交接代次匹配后才启动本机 Agent。不能把远程模板直接用于接管。

## 日常命令

```bash
s-ui status
s-ui controller version
s-ui agent version
s-ui sing-box version
s-ui controller status
s-ui agent status
s-ui agent log
s-ui agent start
s-ui agent enable
```

controller 与 agent 均支持 start、stop、restart、enable、disable、status、log、version、update、rollback。controller 对应现有 s-ui 服务，实际模式由服务参数决定。旧的 s-ui start、restart、update 仍操作面板。Agent 专用机使用带角色的命令。sing-box 由 Agent 负责生命周期，不另起第二个守护进程。

## 升级顺序

1. 记录维护窗口、回退余量、程序摘要、单元及覆盖项、管理脚本、配置、证书引用、身份及状态。备份 SQLite 和匹配的各节点账本。先在隔离副本验证恢复。冻结配置写入，保留同步及记账。旧内嵌模式先执行设计文档 7.2.1 排空和末次采样，无法证明已落库就中止。
2. **面板先行**。面板须运行，升级程序通过 PID 识别数据库。已具备角色命令时执行 `s-ui controller update v1.6.10-multi-node.4`。旧面板首次升级直接用核验过的新 install.sh 加显式标签。记录输出的 .s-ui-before-upgrade-* 目录。验证订阅逐字节一致、旧 Agent 确认版本、重复上报不重复计费。若已经分离，确认 Controller 重启期间节点继续转发。升级程序会先替换管理脚本，保留其独立备份。
3. **节点逐台升级**。先排空并核对当前累计数，执行 `s-ui agent stop`。检查末次采样日志和 usage.json，不得删除账本。再执行 `s-ui agent update v1.6.10-multi-node.4`。旧手工安装的 Agent 首次使用新脚本加 --role agent。核对版本和参数，执行 `s-ui agent start`。核对 Applied、Failure、实际连接、断联补报及重复上报。通过后再处理下一台。普通升级不发送 seal.request。
4. 两种角色 update 省略标签时查询对应渠道并提示确认。显式标签只接受定制格式。按角色更新先校验 Release 安装脚本及固定标签，安装器再校验压缩包和程序版本。
5. **内核单独维护**。使用已从可信来源验证的本地二进制，先用候选版本执行配置检查。排空并停止 Agent，确认没有其他服务共用此文件后执行 `s-ui sing-box update /absolute/path/to/sing-box SHA256`，最后参数为独立核对的 64 位小写摘要。核对版本、启动 Agent 并验证协议。此命令仅管理默认路径，不下载或自动更新上游版本。

## 失败与回退

| 失败点 | 处理 |
|---|---|
| 下载、校验、候选版本不符 | 不继续替换。若已停节点，核对原程序再恢复 |
| 面板数据库预处理失败 | 检查原程序和数据库、原服务重启结果及管理脚本。记录快照路径 |
| 新面板激活后异常 | 立即冻结写入，保全最新库和游标。程序激活后不自动用旧快照覆盖新数据 |
| Agent 或内核异常 | 排空并停止 Agent，选用 `s-ui agent rollback` 或 `s-ui sing-box rollback`。核对版本及账本兼容性后手动启动 |
| 已进入统一授权或已接管本机 | 先按设计文档 R2 等对应阶段撤回授权、封存账本、使用同代次 --return-handoff 归还差额，核对数据库与锁。未归还前严禁启动旧版 Core |

对于可兼容的 Legacy 面板，确认已关闭本机交接、恢复旧授权投影、停用冲突的本地 Agent、旧版能理解当前数据库和服务参数后，停止面板，执行 `s-ui controller rollback --legacy-verified`。该参数表示操作人已完成上述检查，脚本不替代数据库语义验证。恢复匹配的单元、环境及必要的管理脚本，检查端口后再启动。无法确认时保留现场，使用隔离副本和匹配账本对账。

回退仅切换标准路径下的程序文件，保持服务停止，不还原数据库、配置、证书或账本。每种程序旁边仅保留一级 .previous，同一制品重装不会冲掉上个版本，回退后该位置保存刚换下的版本。首次安装没有上个版本。离机备份和升级前快照仍须独立保留。
