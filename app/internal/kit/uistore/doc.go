// Package uistore 提供面向 Go + MyGo 立即模式原生 GPU UI 的轻量全局数据流原语。
//
// 设计原则：
//   - 吸收 Pinia 的领域 Store、衍生缓存、跨 Store 事件解耦与异步竞态治理思想；
//   - 拒绝 Vue/Signal 响应式 Proxy 运行时与 Redux 全量深拷贝，保持零第三方依赖与热路径零分配；
//   - 与具体 UI 框架解耦，可被 workbench 及未来独立业务子模块直接复用。
package uistore
