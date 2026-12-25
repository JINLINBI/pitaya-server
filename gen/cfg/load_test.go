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
