package modules

// extraModules 由 make new-service 追加；默认空，新服务缺省开启。
// 若新服务依赖其他模块，在此填写 Requires；依赖关闭时启动失败，不会自动打开依赖。
var extraModules = []Spec{
	// scaffold:modules:begin
	// scaffold:modules:end
}
