//go:build linux && cgo

package wailsapp

/*
#cgo pkg-config: gtk4
#include <gtk/gtk.h>

static void lumeterm_window_set_opacity(GtkWidget *widget, double opacity) {
	gtk_widget_set_opacity(widget, opacity);
}

static void lumeterm_window_set_dark_background(GtkWidget *widget) {
	// Exposed GtkWindow area uses the light theme background before WebKit repaints.
	gtk_widget_add_css_class(widget, "lumeterm-dark-window");
	GtkCssProvider *provider = gtk_css_provider_new();
#if GTK_CHECK_VERSION(4, 12, 0)
	gtk_css_provider_load_from_string(provider,
		"window.lumeterm-dark-window { background-color: rgb(8, 12, 20); }");
#else
	gtk_css_provider_load_from_data(provider,
		"window.lumeterm-dark-window { background-color: rgb(8, 12, 20); }", -1);
#endif
	gtk_style_context_add_provider_for_display(gdk_display_get_default(),
		GTK_STYLE_PROVIDER(provider), GTK_STYLE_PROVIDER_PRIORITY_APPLICATION);
	g_object_unref(provider);
}
*/
import "C"

import (
	"github.com/wailsapp/wails/v3/pkg/application"
)

// setWindowOpacity 设置原生窗口整体不透明度（必须在主线程调用；InvokeSync 可重入）。
func setWindowOpacity(w *application.WebviewWindow, opacity float64) {
	if w == nil {
		return
	}
	application.InvokeSync(func() {
		native := w.NativeWindow()
		if native == nil {
			return
		}
		C.lumeterm_window_set_opacity((*C.GtkWidget)(native), C.double(opacity))
	})
}

// setWindowDarkBackground 给主窗口设置与页面一致的深色 GTK 背景，避免缩放/最大化时闪白。
func setWindowDarkBackground(w *application.WebviewWindow) {
	if w == nil {
		return
	}
	application.InvokeSync(func() {
		native := w.NativeWindow()
		if native == nil {
			return
		}
		C.lumeterm_window_set_dark_background((*C.GtkWidget)(native))
	})
}
