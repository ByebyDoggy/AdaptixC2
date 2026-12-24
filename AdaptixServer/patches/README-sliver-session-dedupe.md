# sliver 1.7.9 session 风暴补丁（sliver-1.7.9-session-dedupe.patch）

针对 sliver-server 无 session 去重/上限（同一主机多 implant 进程每轮 Register 各建一条 Session，把 2C 服务器打满）的服务端补丁。

## 改动（4 个文件，+302 / -1）

`server/core/sessions.go`
- `sessions` 结构体新增 `regMu` + `rejects`（拒绝表）+ `refuseLog`（拒绝日志限频，1 分钟/键）。
- `TryRegister(session) bool`（新的注册路径，替代 `registerSessionHandler` 里的 `Add`）：
  1. **拒绝表**：`KillSession` 之后同一 `(hostname, uuid)` 在 `RegRejectWindow`（默认 60s）内再注册直接拒；`RegRejectByHostname=true` 时按 hostname 也拒（implant 每次重连换 UUID 的场景）。
  2. **同 `(Hostname, UUID)` 去重**：已有 alive session（`IsDead()==false`）→ 拒新来的（不建 session、不写审计日志、不动旧的）；旧的全死 → `RemoveIf` 淘汰旧的、接受新的。
  3. **单机上限**：`MaxSessionsPerHost`（默认 3，`<=0` 关闭）→ 超限按 `LastCheckin()` 最旧 FIFO 淘汰。
- `RejectRegistration(hostname, uuid, d)`；`MaxSessionsPerHost`、`RegRejectWindow`、`RegRejectByHostname` 是包级变量，可热调。

`server/handlers/sessions.go`
- `registerSessionHandler` 的 `core.Sessions.Add(session)` → `core.Sessions.TryRegister(session)`，被拒（重复/拒绝窗/超上限）就不进 session 表、`close(registrationReady)` 避免 cleanup goroutine 泄漏、只有接受才 `auditLogSession`。

`server/rpc/rpc-sessions.go`
- `KillSession`：`Remove` 之后 `core.Sessions.RejectRegistration(session.Hostname, session.UUID, core.RegRejectWindow)`。

`server/core/sessions_dedupe_test.go`（新，5 个测试）
- 拒活重复 / 死重复被替换 / 单机上限淘汰最旧 / 拒绝窗内拒绝+过期放行 / 拒绝窗不影响其它 uuid。

## 应用与验证（HK_dev `/tmp/sliver-src` 实测）

```sh
git clone --depth 1 --branch v1.7.9 https://github.com/BishopFox/sliver.git
cd sliver && git apply /path/sliver-1.7.9-session-dedupe.patch
# 编译校验（assets 的 embed 需要 server 标签 + sqlite 后端标签；fs/*.zip 等要 go generate 或放占位文件）
GOFLAGS=-tags="server go_sqlite" go build ./server/core/ ./server/handlers/ ./server/rpc/
go test -tags "server go_sqlite" -count=1 -run "TestTryRegister|TestRejectRegistration" ./server/core/   # ok
go test -tags "server go_sqlite" -count=1 ./server/core/                                                  # ok（整包）
```
注意：`server/assets/assets_linux_amd64.go` 的 `//go:embed fs/*.zip fs/linux/amd64/*` 需要真资源或占位文件才能在本地编译（占位仅用于编译校验，不进补丁）。

## 上线后

dedupe 看门狗（`/opt/sliver-dedupe/dedupe.py` + `sliver-dedupe.service`）即可下线；在它下线前两者可共存（看门狗对同 host 重复 session 所见条数会变 0）。

## 已知取舍

- 拒绝表键是 `(hostname, uuid)`；implant 换 UUID 时靠 `RegRejectByHostname=true`（会短暂静默整台主机 `RegRejectWindow` 秒，操作员手动 kill 后该机 60s 内不上线）。
- 拒绝新注册的重复 implant 会按它自己的 `ReconnectInterval` 重试（每次只是一次 Register 握手，不建 session、不写审计），不是彻底拒绝；要彻底拒绝需 implant 侧配合。
