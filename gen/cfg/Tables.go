package cfg

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// Tables Luban 聚合根。加载入口见 load.go。
type Tables struct {
	TbGlobalConfig *GlobalConfig
	TbItem         *ItemTable
	TbShop         *ShopTable
	// scaffold:tables:begin
	// scaffold:tables:end
}

func loadGlobal(loader func(string) ([]byte, error)) (*GlobalConfig, error) {
	raw, err := loader("tbglobalconfig")
	if err != nil {
		return nil, fmt.Errorf("load tbglobalconfig: %w", err)
	}
	var rows []GlobalConfig
	if err := json.Unmarshal(raw, &rows); err != nil {
		return nil, fmt.Errorf("parse tbglobalconfig: %w", err)
	}
	if len(rows) == 0 {
		return nil, fmt.Errorf("tbglobalconfig: empty")
	}
	g := rows[0]
	if err := g.Validate(); err != nil {
		return nil, fmt.Errorf("tbglobalconfig: %w", err)
	}
	return &g, nil
}

func loadItems(loader func(string) ([]byte, error)) (*ItemTable, error) {
	raw, err := loader("tbitem")
	if err != nil {
		return nil, fmt.Errorf("load tbitem: %w", err)
	}
	var rows []ItemConfig
	if err := json.Unmarshal(raw, &rows); err != nil {
		return nil, fmt.Errorf("parse tbitem: %w", err)
	}
	if len(rows) == 0 {
		return nil, fmt.Errorf("tbitem: empty")
	}
	t := &ItemTable{
		list: make([]*ItemConfig, 0, len(rows)),
		byID: make(map[int32]*ItemConfig, len(rows)),
	}
	for i := range rows {
		row := rows[i]
		if err := row.Validate(); err != nil {
			return nil, fmt.Errorf("tbitem[%d]: %w", i, err)
		}
		if _, dup := t.byID[row.ID]; dup {
			return nil, fmt.Errorf("tbitem: duplicate id %d", row.ID)
		}
		cp := row
		t.list = append(t.list, &cp)
		t.byID[row.ID] = &cp
	}
	return t, nil
}

func emptyShopTable() *ShopTable {
	return &ShopTable{
		list:  make([]*ShopConfig, 0),
		bySKU: make(map[string]*ShopConfig),
	}
}

func loadShop(loader func(string) ([]byte, error)) (*ShopTable, error) {
	raw, err := loader("tbshop")
	if err != nil {
		if errors.Is(err, errOptionalTable) {
			return emptyShopTable(), nil
		}
		return nil, fmt.Errorf("load tbshop: %w", err)
	}
	var rows []ShopConfig
	if err := json.Unmarshal(raw, &rows); err != nil {
		return nil, fmt.Errorf("parse tbshop: %w", err)
	}
	if len(rows) == 0 {
		return nil, fmt.Errorf("tbshop: empty")
	}
	t := &ShopTable{
		list:  make([]*ShopConfig, 0, len(rows)),
		bySKU: make(map[string]*ShopConfig, len(rows)),
	}
	for i := range rows {
		row := rows[i]
		row.SKU = strings.TrimSpace(row.SKU)
		if err := row.Validate(); err != nil {
			return nil, fmt.Errorf("tbshop[%d]: %w", i, err)
		}
		if _, dup := t.bySKU[row.SKU]; dup {
			return nil, fmt.Errorf("tbshop: duplicate sku %s", row.SKU)
		}
		cp := row
		t.list = append(t.list, &cp)
		t.bySKU[row.SKU] = &cp
	}
	return t, nil
}

func validateShopItems(items *ItemTable, shop *ShopTable) error {
	if shop == nil {
		return nil
	}
	for i, row := range shop.List() {
		if row == nil {
			continue
		}
		if items == nil || items.Get(row.ItemID) == nil {
			return fmt.Errorf("tbshop[%d] sku %s: unknown item_id %d", i, row.SKU, row.ItemID)
		}
	}
	return nil
}

func jsonLoader(dataDir string) func(string) ([]byte, error) {
	return func(table string) ([]byte, error) {
		name := table + ".json"
		path := filepath.Join(dataDir, name)
		raw, err := os.ReadFile(path)
		if err != nil {
			if os.IsNotExist(err) {
				return nil, fmt.Errorf("missing %s.json: %w", table, errMissingTable)
			}
			return nil, err
		}
		return raw, nil
	}
}
