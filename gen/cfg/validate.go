package cfg

import (
	"fmt"
	"strings"
)

// Validate 校验全局表：坏数据 fail-closed（调用方不得 Store）。
func (g *GlobalConfig) Validate() error {
	if g == nil {
		return fmt.Errorf("nil")
	}
	if g.MinUsernameLen <= 0 || g.MaxUsernameLen <= 0 {
		return fmt.Errorf("username len bounds must be > 0")
	}
	if g.MinUsernameLen > g.MaxUsernameLen {
		return fmt.Errorf("min_username_len (%d) > max_username_len (%d)", g.MinUsernameLen, g.MaxUsernameLen)
	}
	if g.MaxFriends <= 0 {
		return fmt.Errorf("max_friends must be > 0")
	}
	if g.MaxMailboxTitleLen <= 0 || g.MaxMailboxBodyLen <= 0 {
		return fmt.Errorf("mailbox title/body len must be > 0")
	}
	if g.MaxMailboxMessages <= 0 {
		return fmt.Errorf("max_mailbox_messages must be > 0")
	}
	if g.DefaultListLimit <= 0 {
		return fmt.Errorf("default_list_limit must be > 0")
	}
	if g.MaxLobbyMembers <= 0 {
		return fmt.Errorf("max_lobby_members must be > 0")
	}
	if g.MaxChatMessageLen <= 0 {
		return fmt.Errorf("max_chat_message_len must be > 0")
	}
	if g.MaxInstanceMembers <= 0 {
		return fmt.Errorf("max_instance_members must be > 0")
	}
	if g.MaxRoomsPerProcess <= 0 {
		return fmt.Errorf("max_rooms_per_process must be > 0")
	}
	if g.StartingCurrency < 0 {
		return fmt.Errorf("starting_currency must be >= 0")
	}
	return nil
}

// Summary 日志 / admin 响应用的关键字段摘要。
func (g *GlobalConfig) Summary() map[string]int32 {
	if g == nil {
		return nil
	}
	return map[string]int32{
		"min_username_len":      g.MinUsernameLen,
		"max_username_len":      g.MaxUsernameLen,
		"max_friends":           g.MaxFriends,
		"max_mailbox_title_len": g.MaxMailboxTitleLen,
		"max_mailbox_body_len":  g.MaxMailboxBodyLen,
		"max_mailbox_messages":  g.MaxMailboxMessages,
		"default_list_limit":    g.DefaultListLimit,
		"max_lobby_members":     g.MaxLobbyMembers,
		"max_chat_message_len":  g.MaxChatMessageLen,
		"max_instance_members":  g.MaxInstanceMembers,
		"max_rooms_per_process": g.MaxRoomsPerProcess,
		"starting_currency":     g.StartingCurrency,
	}
}

// Validate 校验道具行。
func (it *ItemConfig) Validate() error {
	if it == nil {
		return fmt.Errorf("nil")
	}
	if it.ID <= 0 {
		return fmt.Errorf("id must be > 0")
	}
	if strings.TrimSpace(it.Name) == "" {
		return fmt.Errorf("name required")
	}
	if it.MaxStack <= 0 {
		return fmt.Errorf("max_stack must be > 0")
	}
	return nil
}

// Validate 校验商店行。
func (it *ShopConfig) Validate() error {
	if it == nil {
		return fmt.Errorf("nil")
	}
	if strings.TrimSpace(it.SKU) == "" {
		return fmt.Errorf("sku required")
	}
	if it.ItemID <= 0 {
		return fmt.Errorf("item_id must be > 0")
	}
	if it.Price <= 0 {
		return fmt.Errorf("price must be > 0")
	}
	if it.Stock <= 0 {
		return fmt.Errorf("stock must be > 0")
	}
	if it.BuyLimit <= 0 {
		return fmt.Errorf("buy_limit must be > 0")
	}
	return nil
}

// Summary 合并全局限额与道具表规模（admin reload）。
func (t *Tables) Summary() map[string]int32 {
	if t == nil {
		return nil
	}
	out := map[string]int32{}
	if t.TbGlobalConfig != nil {
		for k, v := range t.TbGlobalConfig.Summary() {
			out[k] = v
		}
	}
	if t.TbItem != nil {
		out["item_count"] = int32(t.TbItem.Len())
	}
	if t.TbShop != nil {
		out["shop_count"] = int32(t.TbShop.Len())
	}
	// scaffold:summary:begin
	// scaffold:summary:end
	return out
}
