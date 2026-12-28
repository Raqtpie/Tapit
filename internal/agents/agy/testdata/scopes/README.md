# AGY 合成宿主的审批联调

`probe.py` 自动验证本地 Hook、Sidecar、适配器和帧编解码。运行 `python3 -IB internal/agents/agy/testdata/scopes/probe.py` 即可，不需要设备和配对。

`android.py` 保留真实 Tapit 中继、Daemon 和移动客户端，宿主和所有审批请求仍为合成数据。脚本不启动 Antigravity，不接触真实会话，不执行所审命令，不修改审批目标。三项通过仅能证明 Tapit 链路。原版桌面的提案字段、实际命令效果和授权范围仍须另行验收。

## 启动

在仓库根目录运行。需要 macOS、Go 1.26、本地已缓存的依赖、可用的回环端口 57952 和 57953。脚本使用一次性的私有 HOME 与测试项目，只启动前台进程。不会注册登录服务或连接模拟器。

```sh
umask 077
lab=$(mktemp -d /private/tmp/ag2phone-XXXXXX)
mkdir "$lab/tools"
GOENV=off GOPROXY=off GOTOOLCHAIN=local go build -mod=readonly -o "$lab/tools/" ./cmd/tapit ./cmd/tapit-server
env -i HOME="$lab" TMPDIR="$lab" PATH=/usr/bin:/bin /usr/bin/python3 -IB internal/agents/agy/testdata/scopes/android.py "$lab"
```

出现 `READY` 后，在第二个终端进入输出的临时目录。由测试人员按需执行 `./control pair`。在前台等候时，该目录中会有单次有效的 `phone.png`，有效期 5 分钟。只导入自己的隔离测试设备，切勿分享或提交二维码。测试设备需要把本机 57952 端口反向转发到宿主机的 57952。导入后等配对进程结束。

## 逐项核对

在设备上进入「AGY 合成测试」项目中的「审批范围联调」。初始历史为一问一答。请勿发送用户消息。每次在终端手动触发一项，在手机端核对范围和确认提示后再提交。

| 触发命令 | 手机决定 | 预期合成宿主回执 |
| --- | --- | --- |
| `./control next read` | 允许本对话递归读取指定目录 | 仅 `read_file(DIR)`，作用域为当前对话 |
| `./control next outside` | 沙箱外执行，仅本次允许 | 单次允许，未附加规则 |
| `./control next prefix` | 允许本对话使用显示的命令前缀 | 仅 `command(/usr/bin/printf)`，作用域为当前对话 |

第二项模拟只开通沙箱外单次。第三项在这个测试项目中额外启用会话前缀。合成的第三张卡明确列出单次和当前对话，不能据此推定原版桌面总会列出该字段。

`./control status` 和临时目录下的 `receipts.json` 可核对返回值。只有实际收到与预期一致的原生回执后才会进入下一项。若选了拒绝或其他范围，已结束请求不会自动重试，需重新触发该项。

完成后在手机移除临时绑定并关闭测试端口转发。在临时目录运行 `./control stop`，待进程退出。仅保留需要的脱敏回执，清理本次生成的临时目录。

## 无预登记目录的手机复验

在启动命令的 `env -i` 后加入 `TAPIT_TEST_AGY_PARENTS=1`，其余准备和配对相同。按顺序发出 `./control next read`、`./control next write`。每张卡都选本会话，在确认页点一次「选择上级目录」，核对路径从 `reading/inbox` 变为 `reading` 再确认。用 `./control status` 检查两次回执的作用域为当前对话，分别只有 `read_file` 和 `write_file` 一条规则。这里验证的是模拟宿主收到的回执，真实宿主是否接受仍需单独验证。
