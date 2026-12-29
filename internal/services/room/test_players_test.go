package room

import (
	"strconv"
	"testing"

	"github.com/JINLINBI/pitaya-server/internal/services/handlertest"
	"github.com/JINLINBI/pitaya-server/internal/sessionx"
)

const (
	aliceID       = "1"
	bobID         = "2"
	carolID       = "3"
	daveID        = "4"
	lookupGuestID = "5"
	erinID        = "6"
)

// extraPlayerID 返回十进制测试 UID，用于人数上限等需要多名玩家的场景（从 10 起）。
func extraPlayerID(n int) string {
	return strconv.Itoa(10 + n)
}

// useRoomPlayers 安装真实账户门并写入十进制 player_id。每个测试至多调用一次，须包含本测试会用到的全部 UID。
func useRoomPlayers(t *testing.T, uids ...string) {
	t.Helper()
	handlertest.UseMemoryAccounts(t, uids...)
}

// useDefaultRoomPlayers 写入本包测试常用的玩家；若调用方已用 UseAccounts 等安装账户门则不再覆盖。
func useDefaultRoomPlayers(t *testing.T) {
	t.Helper()
	if sessionx.AccountGateInstalled() {
		return
	}
	useRoomPlayers(t, aliceID, bobID, carolID, daveID, lookupGuestID, erinID)
}