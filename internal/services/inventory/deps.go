package inventory

import domain "github.com/JINLINBI/pitaya-server/internal/domain/inventory"

// Deps Inventory Pitaya 组件依赖（不依赖 bootstrap）。
type Deps struct {
	Inventory *domain.Service
}
