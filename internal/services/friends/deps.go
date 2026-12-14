package friends

import domain "github.com/JINLINBI/pitaya-server/internal/domain/friends"

// Deps 好友 Pitaya 组件依赖（不依赖 bootstrap）。
type Deps struct {
	Friends *domain.Service
}
