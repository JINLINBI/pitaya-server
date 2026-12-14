# 新增业务服务（复制此模式）

本仓库分层约定：**domain 无 Pitaya 依赖** → **services 薄适配** → **bootstrap 装配 Deps** → **cmd/server 按 `--type` 注册**。

邮箱（`mailbox`）是可运行的金样；好友（`friends`）是第二个可运行样例（申请/接受/列表/解除，持久化关系图，非大厅 sticky）。新服务优先用脚手架生成骨架，再填业务。

## 0. 脚手架（推荐）

```bash
make new-service NAME=inventory
# 等价: ./scripts/new-service.sh inventory
```

生成：

| 路径 | 内容 |
|------|------|
| `internal/domain/<name>/` | `model.go` / `repository.go` / `service.go` / `service_test.go` |
| `internal/services/<name>/` | `deps.go` + `<name>.go`（已接 `sessionx.RequireUID`） |

脚本**不会**改 `bootstrap` / `store.Models` / `cmd/server`；终端会打印手工挂载清单。

## 1. Domain（`internal/domain/<name>/`）

```text
model.go       # 实体 / GORM 标签
repository.go  # 持久化
service.go     # 用例；只依赖 stdlib + platform/db 相关，禁止 import pitaya
service_test.go
```

- 错误用包级 `var ErrXxx = errors.New(...)`
- 不读 `os.Getenv`；配置经构造注入（见 `account` / `friends` / `mailbox` 的 `cfg func() *gencfg.Tables`）
- 限额类规则读 `TbGlobalConfig` 快照，便于 `POST /admin/cfg/reload` 后立即生效（见 [cfg-hot-reload.md](./cfg-hot-reload.md)）

## 2. Service handler（`internal/services/<name>/`）

```text
deps.go     # type Deps struct { ... }  — 不依赖 bootstrap
<name>.go   # Pitaya component；sessionx 取 UID，调用 domain
```

```go
type Deps struct {
    Mailbox *domain.Service
}

func New(d Deps) *Handler { ... }
// 需要 Group / RPC 时再注入 pitaya.Pitaya（见 room.New）
```

### 会话鉴权（`internal/sessionx`）

需登录的路由统一：

```go
uid, err := sessionx.RequireUID(ctx)
if err != nil {
    return &Resp{Code: 401, Msg: "not logged in"}, nil
}
```

需要 session 对象（Push / OnClose / Get）时用 `sessionx.RequireSession(ctx)`。  
`room`、`mailbox` 与 `friends` 已按此模式接入；不要再手写 `GetSessionFromCtx` + 空 UID 判断。

## 3. Store + Bootstrap

DB 边界见 [db-load-layer.md](./db-load-layer.md)。

1. `internal/store/store.go`：`Models()` 追加实体；`Store` 增加仓储字段并在 `fromDB` 里 `NewRepository`
2. `internal/bootstrap/bootstrap.go`：`Platform` 增加字段；`NeedDB` 时用 `store` 仓储构造 `NewService`

## 4. 注册（`cmd/server/main.go`）

| 模式 | 怎么挂 |
|------|--------|
| `monolith` / `standalone` | `app.Register`；客户端两段路由 `service.method` |
| 集群 backend（需 DB，如 account） | 只 `Register` handler；与 account 同进程或新建 `--type` |
| 仅前端（connector） | 一般不挂业务；客户端用三元组 `serverType.service.method` 经 connector 转发 |

集群路由示例：进程 `--type account` 上的 `mailbox.send` → 客户端发 `account.mailbox.send`（CLI：`--cluster`）。

示例（单体）：

```go
func registerMailbox(app pitaya.Pitaya, platform *bootstrap.Platform) {
    h := mailbox.New(mailbox.Deps{Mailbox: platform.Mailbox})
    app.Register(h, component.WithName("mailbox"), component.WithNameFunc(strings.ToLower))
}
```

路由名 = 组件名 + 方法名小写，如 `mailbox.send` / `mailbox.list` / `mailbox.markread`，以及 `friends.request` / `friends.accept` / `friends.list` / `friends.remove`。

`friends` 与 `mailbox` 一样挂在带 DB 的 `account` backend（单体同进程注册）；集群客户端短路由经 CLI 前缀映射为 `account.friends.*`。

## 5. 清单

- [ ] `make new-service NAME=...`（或手写同等目录）
- [ ] domain 单元测试（不启 Pitaya）
- [ ] handler 使用 `sessionx.RequireUID` / `RequireSession`
- [ ] store.Models + bootstrap + `cmd/server` 注册
- [ ] `go test ./...`
- [ ] 单体：`AUTH_JWT_SECRET=dev-secret go run ./cmd/server --type monolith --port 3250`
- [ ] 集群：业务挂在带 DB 的 backend；`make verify`

## 反模式

- 在 `cmd/server` 写业务逻辑
- domain 引用 `pitaya` / `component`
- services 直接 import `bootstrap`（用 `Deps` 注入）
- 各 handler 各自复制「取 session / 判 UID」逻辑（用 `sessionx`）
