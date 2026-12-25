/**
 * 应用自定义全局对象类型声明
 *
 * Wails v3 的绑定与运行时均为纯模块（frontend/bindings/ 与 @wailsio/runtime），
 * 不再挂载 window.go / window.runtime 全局。
 */
declare global {
  interface Window {
    /** 文件管理器/编辑器状态注入（App 调用处桥接，AI 上下文快照读取） */
    __luminEditorStates?: Record<string, { openFilePaths?: unknown; activeFilePath?: unknown }>;
    __luminFileManagerPaths?: Record<string, unknown>;
  }
}

export {};
