# CI 与合并门禁

本仓库的 GitHub Actions 工作流定义在 [`.github/workflows/ci.yml`](../.github/workflows/ci.yml)。

## 任务

| Job | 触发 | 说明 |
|-----|------|------|
| `test` | `push`（`main`、`cursor/**`）、全部 `pull_request` | `go test ./...`、`make test-new-service`、编译 server/client |
| `cluster-smoke` | `pull_request` 与 `push` 到 `main` | 构建镜像、启动双 room compose 集群，运行 `make dual-room-smoke` 与 `make instance-room-smoke` |

`cursor/**` 分支上的 push 与 PR 可能对同一变更各跑一次工作流；`cluster-smoke` 仅在 PR 与 `main` 上执行，避免重复烧集群。

## 将 cluster-smoke 设为必过检查

工作流无法在仓库内替你在 GitHub 上勾选 **branch protection**（需仓库管理员权限，且组织策略可能禁止 IaC）。若希望合并前必须通过集群烟雾：

1. 打开仓库 **Settings → Branches → Branch protection rules**（或 Rulesets）。
2. 对 `main`（及需要的发布分支）启用 **Require status checks to pass before merging**。
3. 在检查列表中勾选 **`cluster-smoke`**（首次需先有一次 PR 跑过该 job 后才会出现在列表里；全名通常为 `ci / cluster-smoke`）。

本地与 MR 前可对照 CI 步骤验收：

```bash
make verify              # 等价于 up + 健康等待 + 双 connector 烟雾
make verify-dual-room    # 双 room
make verify-instance-room
```