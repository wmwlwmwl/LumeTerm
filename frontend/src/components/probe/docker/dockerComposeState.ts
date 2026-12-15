export type DockerComposeState = 'running' | 'partial' | 'stopped' | 'unbuilt' | 'unknown';

type ComposeContainerState = { State?: string };

export function dockerComposeState(
  containers: ComposeContainerState[],
  rawStatus?: string,
  containersKnown = true,
): DockerComposeState {
  if (!containersKnown) return 'unknown';
  const total = containers.length;
  const running = containers.filter((row) => String(row.State || '').toLowerCase() === 'running').length;
  if (total === 0) {
    const status = String(rawStatus || '').toLowerCase();
    return status.includes('exited') || status.includes('stopped') ? 'stopped' : 'unbuilt';
  }
  if (running === 0) return 'stopped';
  if (running < total) return 'partial';
  return 'running';
}
