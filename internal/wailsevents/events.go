// Package wailsevents 提供 Wails v3 事件发射辅助。
// 各内部包（sshmanager/config/ai 等）通过 application.Get().Event.Emit 向前端广播事件；
// 收敛到独立小包避免重复判空，并在应用未启动（Get() 返回 nil）时静默丢弃事件。
package wailsevents

import "github.com/wailsapp/wails/v3/pkg/application"

// Emit 向前端广播一个自定义事件。
func Emit(name string, data ...any) {
	if app := application.Get(); app != nil {
		app.Event.Emit(name, data...)
	}
}
