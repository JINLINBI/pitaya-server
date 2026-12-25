package cfg

import "fmt"

// NewTablesFromFiles 从内存中的 JSON 表加载（文件名含或不含 .json 均可）。
// 解析或校验失败时返回 error，调用方不得覆盖正在使用的快照。
func NewTablesFromFiles(files map[string][]byte) (*Tables, error) {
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
	return newTablesFromLoader(loader)
}
