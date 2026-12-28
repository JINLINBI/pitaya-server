package cfg

import (
	"errors"
	"fmt"
)

// errMissingTable 某张 JSON 表在快照/目录中不存在。
var errMissingTable = errors.New("missing table")

// errOptionalTable 缺失的表所属模块已关闭，加载为空表。
var errOptionalTable = errors.New("optional table missing")

// moduleTables 记录表所属的可开关模块。模块开启时缺表拒绝加载，关闭时允许缺失。
var moduleTables = map[string]string{
	"tbshop": "shop",
	// scaffold:module-tables:begin
	// scaffold:module-tables:end
}

type loadOptions struct {
	disabled map[string]bool
}

// LoadOption 调整 Tables 的加载规则。
type LoadOption func(*loadOptions)

// AllowMissingModuleTables 允许已关闭模块对应的表缺失，缺失时加载为空表。
// 表存在但为空或非法时仍然拒绝。
func AllowMissingModuleTables(modules ...string) LoadOption {
	return func(o *loadOptions) {
		if o.disabled == nil {
			o.disabled = make(map[string]bool, len(modules))
		}
		for _, m := range modules {
			o.disabled[m] = true
		}
	}
}

// NewTables 从 data 目录加载 JSON 表（与 Luban data_json 布局一致）。
func NewTables(dataDir string, opts ...LoadOption) (*Tables, error) {
	return newTablesFromLoader(jsonLoader(dataDir), opts...)
}

// NewTablesFromFiles 从内存中的 JSON 表加载（文件名含或不含 .json 均可）。
// 解析或校验失败时返回 error，调用方不得覆盖正在使用的快照。
func NewTablesFromFiles(files map[string][]byte, opts ...LoadOption) (*Tables, error) {
	if len(files) == 0 {
		return nil, fmt.Errorf("empty cfg files")
	}
	loader := func(table string) ([]byte, error) {
		if raw, ok := files[table+".json"]; ok {
			return raw, nil
		}
		if raw, ok := files[table]; ok {
			return raw, nil
		}
		return nil, fmt.Errorf("missing %s.json: %w", table, errMissingTable)
	}
	return newTablesFromLoader(loader, opts...)
}

func newTablesFromLoader(loader func(string) ([]byte, error), opts ...LoadOption) (*Tables, error) {
	var o loadOptions
	for _, opt := range opts {
		if opt != nil {
			opt(&o)
		}
	}
	if len(o.disabled) > 0 {
		base := loader
		loader = func(table string) ([]byte, error) {
			raw, err := base(table)
			if err != nil && errors.Is(err, errMissingTable) {
				if mod, ok := moduleTables[table]; ok && o.disabled[mod] {
					return nil, errOptionalTable
				}
			}
			return raw, err
		}
	}

	g, err := loadGlobal(loader)
	if err != nil {
		return nil, err
	}
	items, err := loadItems(loader)
	if err != nil {
		return nil, err
	}
	shop, err := loadShop(loader)
	if err != nil {
		return nil, err
	}
	if err := validateShopItems(items, shop); err != nil {
		return nil, err
	}
	tables := &Tables{TbGlobalConfig: g, TbItem: items, TbShop: shop}
	// scaffold:load-tables:begin
	// scaffold:load-tables:end
	return tables, nil
}
