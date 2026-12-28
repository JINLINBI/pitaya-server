# 优雅下线与敏感路由限流

## SIGTERM 排空

进程收到 **SIGTERM**（`docker stop` / 编排停容器的默认信号）时：

1. 打开 Pitaya `session.drain`（本仓启动时强制开启，不依赖镜像是否打包 YAML）
2. frontend 停止 TCP acceptor，不再接受新连接
3. 新到达的 handler / remote 返回错误 `server draining`（Pitaya 码 `PIT-DRAIN`）；`sys.pushsession` 和 `connector.session.clearinstbind` 仍放行，以便进行中的操作同步会话状态
4. 等待进行中的 handler 结束，上限 `DRAIN_TIMEOUT`（默认 `15s`）
5. frontend 关闭剩余会话，然后进程退出

这不是滚动发布编排：没有自动摘流量、没有多副本顺序。编排仍探 `/healthz`（存活）。`SIGINT`（Ctrl+C）仍走 Pitaya 立即退出，本地调试可继续用。

```bash
DRAIN_TIMEOUT=15s AUTH_JWT_SECRET=dev-secret go run ./cmd/server --type monolith --port 3250
# 另开终端
kill -TERM <pid>
```

超时后仍未结束的请求会被进程退出打断。把 `DRAIN_TIMEOUT` 设成略小于编排的 `terminationGracePeriodSeconds`。

## 限流

默认开启，按滑动窗口计数。超限时：

| 路由 | 客户端看到 |
|------|------------|
| `account.register` / `account.login` | JSON `{"code":429,"msg":"rate limited"}` |
| `room.message` / `room.say` | 不广播；向发送方 Push `onError`：`{"code":429,"msg":"rate limited","route":"..."}` |

聊天走 Pitaya Notify，协议不会给 Notify 回包，所以用 Push 把错误送到客户端。CLI 会打印 `! error ...`。

| 变量 | 默认 | 含义 |
|------|------|------|
| `RATE_LIMIT_REGISTER` | `10` | 同一用户名每窗口注册次数 |
| `RATE_LIMIT_LOGIN` | `20` | 同一用户名每窗口登录次数 |
| `RATE_LIMIT_CHAT` | `60` | 同一 uid 每窗口发言次数（大厅 + 实例房共用） |
| `RATE_LIMIT_WINDOW` | `1m` | 窗口长度 |
| `RATE_LIMIT_DISABLED` | 关 | `1` 时关闭上述限流 |
| 单项设为 `0` | | 关闭该项 |

计数在**本进程内存**。多 connector / 多 room 时每个副本各自计数；account 仍是单副本。
