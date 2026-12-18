import * as AppGo from '../../../../wailsjs/go/wailsapp/App.js';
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
