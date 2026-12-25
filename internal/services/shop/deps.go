package shop

import domain "github.com/JINLINBI/pitaya-server/internal/domain/shop"

// Deps Shop Pitaya 组件依赖（不依赖 bootstrap）。
type Deps struct {
	Shop *domain.Service
}
