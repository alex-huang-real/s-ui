# P2.5 Agent 内嵌内核专项验收

2026-12-19，本地候选工作树。基线为 `be4d3c4`，旧面板为 v1.6.10-multi-node.4 Windows AMD64 发布制品。数据和凭据均为临时生成。未修改线上服务。候选制品尚未发布，本记录不等同于生产放行。

## 验收结果

| 场景 | 结果与边界 |
|---|---|
| 跨版本交接 | Windows 多进程，Shadow 中完成末次采样及导出，.4 Controller 配合新版 Embedded Agent，传入不存在的外部内核路径。验证授权影子比对、读写切换、撤权拒连及确认后重新发布。旧 VLESS 客户端在回退 Legacy 后可继续传输。 |
| 断网与异常恢复 | 关闭 Controller 后仍可传输。确认账本落盘再强制结束 Agent，离线重启、恢复授权并再次传输。Controller 重启后补报，封账后两次归还同代次，数据库增量等于封存账本，旧代次被拒绝。未模拟主机掉电或证明采样间隔内零损失。 |
| GTT 配置 | 单独的合成双协议用例保留四个用户名、每协议四条凭据及 24 个 Short ID。Reality 用第 24 项握手，HY2 使用独立用户，两者分别回显 65,536 字节并独立计量。未取得生产数据库或私钥。 |
| NTT 双向切换 | 实际外部 sing-box 1.14.7 和内嵌实例共用同一个 active.json 及 usage.json。两次切换前末次采样，每次重新读盘、使用未重启的客户端验证双协议和账本增长。active.json 逐字节一致。该测试在 Agent 运行层切换，未替换真实 systemd 服务。 |
| 回滚与证书 | 故意占用候选端口，旧配置恢复后原客户端再次传输。单独替换证书且密钥不匹配时保留旧实例，匹配后仅重载一次。未执行生产 ACME 或 Certbot 钩子。 |
| Linux AMD64 | 隔离 QEMU，1 GiB，两虚拟 CPU，无外部网卡。执行 Agent 版本检查和 15 轮内嵌双协议、端口冲突、证书轮换、计量异常测试。测试进程最大 RSS 46,032 KiB，含回环客户端。仅为短期重复加载验证，不能推算生产容量。 |
| 构建 | Go 1.27.4，sing-box 1.14.7。Linux amd64、arm64、386、armv5、armv6、armv7、s390x 七种 Agent 交叉构建通过。其他六种仅验证构建。Windows 本地 go vet 和全量常规测试通过。 |

## Linux 独立程序复核

同一隔离虚拟机另以 UID/GID 997 运行实际 Linux AMD64 Agent 两次，不安装外部内核，Controller 不可达。用带用户认证的回环 HTTP 入站和原始账本模拟离线恢复。每轮完成 10 次 65,536 字节双向回显，再发送 SIGTERM，进程正常退出。运行期间独立探针可绑定 127.0.0.1:19085。

| 采样边界 | 上行字节 | 下行字节 | Agent 最大 RSS |
|---|---:|---:|---:|
| 已有账本 | 111 | 222 | — |
| 第一次停机后 | 657,261 | 657,372 | 35,348 KiB |
| 第二次停机后 | 1,314,411 | 1,314,522 | 32,296 KiB |

两轮各增加 657,150 字节上下行，含请求开销。程序为本地交叉构建，SHA256 为 `d9893f8d9919d13a8a62b26ef355d975f3cf977efa8e3e0432301c6a2ceef210`。此摘要只标识本次验收文件，不能用来核对未来 Release。

## 修复和剩余风险

- 多个历史名称对应同一用户时按方向累计。采样代次内出现缺失或计数回退时拒绝推进基线。账本写入失败保持可重试。末次采样失败会阻止正在服务的配置被替换，含撤权操作，应及时检查 Failure 和实际连接，必要时在入口隔离该节点。
- 内嵌模式不创建统计监听。使用 Legacy 的 HY2 关闭通知，避免重载时遗留旧 QUIC 会话。最后一次本机双向切换，External → Embedded 的旧 HY2 客户端约 26.65 秒恢复，Embedded → External 在服务就绪后首次探测约 7 毫秒。二者是单次探测结果，不含完整停机时间。
- 内嵌实例限制日志级别，防止默认 trace 输出连接身份和握手细节。不要分享含临时密钥的原始测试日志。
- 上游 sing-vmess 的 Vision 客户端触发 Go Race 的 checkptr 错误。Race 构建的回环测试使用无 Vision 的 Reality，保留 HY2、计量与回滚，未关闭 checkptr。常规构建验证实际 Vision。Windows Race 测试程序使用 Windows SDK 同步库和专用固定基址布局，发布二进制未修改。

## 回归范围

- Go 1.27.4 格式检查覆盖 294 个 Go 文件，按 Git 的 LF 格式对比。go vet、常规测试和 Race 短测试均通过，常规及 Race 各 20 个有测试的包。Windows Race 先编译各包测试程序，再按各包工作目录分别运行。未对生产程序改变地址布局。
- 安装脚本沿用隔离目录、模拟服务和下载命令的角色安装与离线回滚测试。GitHub Actions、真实 systemd、生产证书续期和长期压力观察另行验收。

## 复测方法

仓库根目录使用支持 CGO 和 SQLite 的编译环境。跨进程测试需要专用隔离机器，开放回环并保持 19085 空闲。外部内核应含 QUIC、uTLS 和 V2Ray API。不要传入生产目录或运行中的服务文件。

```bash
set -eu
. ./build-tags.sh
tags=$(tags_for test)
flags=$(ldflags_for test)
go vet ./...
go test -tags "$tags" -ldflags "$flags" ./...
go test -race -short -tags "$tags" -ldflags "$flags" ./...
work=$(mktemp -d)
agent_tags=$(tags_for agent)
agent_flags=$(ldflags_for agent)
CGO_ENABLED=0 go build -tags "$agent_tags" -ldflags "$agent_flags" -o "$work/agent" ./cmd/node-agent
export SUI_TEST_AGENT="$work/agent" SUI_TEST_RUNTIME=embedded SUI_TEST_GRANTS=1
: "${SUI_TEST_PANEL:?set absolute path to isolated .4 panel binary}"
: "${SUI_TEST_BOX:?set absolute path to standalone sing-box}"
go test -count=1 -timeout 5m -tags "$tags" -ldflags "$flags" -run '^TestBoxAcceptance$' ./cmd/node-agent
go test -count=1 -timeout 6m -tags "$tags" -ldflags "$flags" -run '^TestProcessHandoff$' .
bash tests/roles.sh
```

## 上线前

确认候选提交及 Release 摘要，复测 Linux 实际发布包和 systemd 受限用户、证书目录绑定、续期加载、备份恢复和节点账本基线。先 NTT 后 GTT，按[第 6.3 节和 R2](control-data-plane-design.md)操作。未通过时保留 .4 和外部内核。P2.6 仍按独立退出条件评审。
