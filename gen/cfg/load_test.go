package cfg

import "testing"

func TestNewTablesFromFiles(t *testing.T) {
	tables, err := NewTablesFromFiles(map[string][]byte{
		"tbglobalconfig.json": []byte(`[{
			"min_username_len": 3,
			"max_username_len": 32,
			"max_friends": 9,
			"max_mailbox_title_len": 64,
			"max_mailbox_body_len": 1024,
			"max_mailbox_messages": 100,
			"default_list_limit": 50,
			"max_lobby_members": 200,
			"max_chat_message_len": 256,
			"max_instance_members": 8,
			"max_rooms_per_process": 64
		}]`),
		"tbitem.json": []byte(`[{"id": 2001, "name": "health_potion", "max_stack": 3}]`),
		"tbshop.json": []byte(`[{"sku":"health_potion","item_id":2001,"price":10,"stock":20,"buy_limit":5}]`),
	})
	if err != nil {
		t.Fatal(err)
	}
	if tables.TbGlobalConfig.MaxFriends != 9 {
		t.Fatalf("max_friends=%d", tables.TbGlobalConfig.MaxFriends)
	}
	if tables.TbItem.Get(2001).MaxStack != 3 {
		t.Fatalf("max_stack=%d", tables.TbItem.Get(2001).MaxStack)
	}
	if tables.TbShop.Get("health_potion").Price != 10 {
		t.Fatalf("shop price=%d", tables.TbShop.Get("health_potion").Price)
	}
}

func TestNewTablesFromFilesFailClosed(t *testing.T) {
	_, err := NewTablesFromFiles(map[string][]byte{
		"tbglobalconfig.json": []byte(`[{"min_username_len": 10, "max_username_len": 5}]`),
		"tbitem.json":         []byte(`[{"id": 2001, "name": "health_potion", "max_stack": 3}]`),
	})
	if err == nil {
		t.Fatal("expected validation error")
	}
}

func legacyGlobalAndItems() map[string][]byte {
	return map[string][]byte{
		"tbglobalconfig.json": []byte(`[{
			"min_username_len": 3,
			"max_username_len": 32,
			"max_friends": 9,
			"max_mailbox_title_len": 64,
			"max_mailbox_body_len": 1024,
			"max_mailbox_messages": 100,
			"default_list_limit": 50,
			"max_lobby_members": 200,
			"max_chat_message_len": 256,
			"max_instance_members": 8,
			"max_rooms_per_process": 64
		}]`),
		"tbitem.json": []byte(`[{"id": 2001, "name": "health_potion", "max_stack": 3}]`),
	}
}

func TestNewTablesFromFilesMissingShop(t *testing.T) {
	tables, err := NewTablesFromFiles(legacyGlobalAndItems())
	if err != nil {
		t.Fatalf("pre-shop snapshot must load: %v", err)
	}
	if tables.TbShop == nil {
		t.Fatal("TbShop must be empty table, not nil")
	}
	if tables.TbShop.Len() != 0 || tables.TbShop.Get("health_potion") != nil {
		t.Fatalf("want empty catalog: len=%d get=%v", tables.TbShop.Len(), tables.TbShop.Get("health_potion"))
	}
	if tables.TbGlobalConfig.StartingCurrency != 0 {
		t.Fatalf("missing starting_currency must be 0, got %d", tables.TbGlobalConfig.StartingCurrency)
	}
}

func TestNewTablesFromFilesEmptyShopFails(t *testing.T) {
	files := legacyGlobalAndItems()
	files["tbshop.json"] = []byte(`[]`)
	if _, err := NewTablesFromFiles(files); err == nil {
		t.Fatal("present empty tbshop.json must fail")
	}
}

func TestNewTablesFromFilesInvalidShopFails(t *testing.T) {
	files := legacyGlobalAndItems()
	files["tbshop.json"] = []byte(`[{"sku":"x","item_id":2001,"price":0,"stock":1,"buy_limit":1}]`)
	if _, err := NewTablesFromFiles(files); err == nil {
		t.Fatal("invalid tbshop.json must fail")
	}
}
