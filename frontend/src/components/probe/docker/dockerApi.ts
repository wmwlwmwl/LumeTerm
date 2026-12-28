import * as AppGo from '../../../../bindings/lumeterm/internal/wailsapp/app';
import type { DockerEngineKind } from './dockerEngine.ts';
import { withDockerOperationPending } from './dockerOperationState.ts';
import type { DockerPayload } from './dockerTypes.ts';

async function invoke(call: Promise<unknown>): Promise<DockerPayload> {
  try {
    return ((await call) || {}) as DockerPayload;
  } catch (error) {
    return { success: false, message: String(error || '') };
  }
}

export function listDockerResources(sessionId: string, kind: string): Promise<DockerPayload> {
  return invoke(AppGo.ListDockerResources(sessionId, kind));
}

export function inspectDockerResource(sessionId: string, kind: string, ref: string): Promise<DockerPayload> {
  return invoke(AppGo.InspectDockerResource(sessionId, kind, ref));
}

export function runDockerOperation(
  sessionId: string,
  action: string,
  params: Record<string, unknown>,
  expectedEngine?: DockerEngineKind,
): Promise<DockerPayload> {
  const requestParams = expectedEngine ? { ...params, expectedEngine } : params;
  return withDockerOperationPending(
    sessionId,
    action,
    () => invoke(AppGo.DockerOperation(sessionId, action, requestParams)),
  );
}

export function readDockerCompose(sessionId: string, filePath: string): Promise<DockerPayload> {
  return invoke(AppGo.ReadDockerCompose(sessionId, filePath));
}

export function browseDockerPath(sessionId: string, path: string): Promise<DockerPayload> {
  return invoke(AppGo.DockerOperation(sessionId, 'compose.browse', { path }));
}

export function searchDockerHub(query: string, page: number): Promise<DockerPayload> {
  return invoke(AppGo.SearchDockerHub(query, page));
}

export function listPopularDockerHub(page: number): Promise<DockerPayload> {
  return invoke(AppGo.ListPopularDockerHub(page));
}

export function fetchDockerStats(sessionId: string): Promise<DockerPayload> {
  return invoke(AppGo.DockerOperation(sessionId, 'container.stats', {}));
}

export function fetchDockerEngine(sessionId: string): Promise<DockerPayload> {
  return invoke(AppGo.DockerOperation(sessionId, 'engine.info', {}));
}

export function selectDockerEngine(sessionId: string, engine: 'auto' | 'docker' | 'podman'): Promise<DockerPayload> {
  return invoke(AppGo.DockerOperation(sessionId, 'engine.select', { engine }));
}

// 终端换了 id（重连后由剩下的标签页顶替根终端）时，把旧 id 上明确选择的引擎偏好转到新 id。
// 只是后端登记簿的整理：不探测引擎，也不计入进行中的变更操作。
export function transferDockerEnginePreference(sessionId: string, fromTerminalId: string): Promise<DockerPayload> {
  return invoke(AppGo.DockerOperation(sessionId, 'engine.transfer', { from: fromTerminalId }));
}

// 回收已经退役的终端 id（终端自己结束、重连时未能重开）留下的引擎偏好与探测缓存。
// 这些终端已经不在，不需要断开；也不能走 DisconnectAndForgetSSH，那会连带清掉所属连接的
// 重连记录。同样只是登记簿的整理；DockerOperation 的会话 id 参数不参与这个动作。
export function forgetDockerEngineState(terminalIds: string[]): Promise<DockerPayload> {
  const ids = terminalIds.map((id) => id.trim()).filter(Boolean);
  if (ids.length === 0) {
    return Promise.resolve({ success: true });
  }
  return invoke(AppGo.DockerOperation(ids[0], 'engine.forget', { ids }));
}
