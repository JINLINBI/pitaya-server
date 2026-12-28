# Luban 配置

- `Defines/`、`Datas/`：表结构与策划数据（可用 Excel/JSON）。
- 生成：仓库根执行 `scripts/gen_luban.sh`（需 .NET 8 + [Luban](https://github.com/focus-creative-games/luban)）。

当前仓库已 **检入** `gen/cfg` 与 `data/cfg` 示例，便于无 Luban 环境直接 `go build`。修改表后请重新生成并提交。

运行时热更、校验与集群快照（NATS 广播 + etcd 持久化，后加入节点会拉取当前快照）：见 [docs/cfg-hot-reload.md](../../docs/cfg-hot-reload.md)。`TbGlobalConfig` 除用户名长度外还含好友/邮箱/大厅/实例房限额与商店起始货币；`TbShop` 为商店目录。改字段须同步 `Validate` 与域读取。`make new-service NAME=... LUBAN=1` 可为新服务生成一张多行表。
