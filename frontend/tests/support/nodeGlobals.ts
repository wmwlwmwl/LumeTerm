// Node 单测环境垫片：列宽测量模块初始化时调用 document.createElement('canvas')。
// 必须在导入 fileListMeasure 之前导入本模块。
let measureCalls = 0;
const measureContext = {
  font: '',
  measureText: (text: string) => {
    measureCalls += 1;
    return { width: text.length * 7 + 1 };
  },
};

(globalThis as unknown as { document: unknown }).document = {
  createElement: () => ({ getContext: () => measureContext }),
};

export function getMeasureCalls() {
  return measureCalls;
}
