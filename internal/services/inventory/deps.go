package inventory

import domain "github.com/JINLINBI/pitaya-server/internal/domain/inventory"

// Deps Inventory Pitaya 组件依赖（不依赖 bootstrap）。
type Deps struct {
	Inventory *domain.Service
	// AllowClientGrant 允许客户端 inventory.grant（仅非 production；正式奖励应走服务端调 domain）。
	AllowClientGrant bool
}
