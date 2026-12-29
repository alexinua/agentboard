import { buildAuthHeaders, type AgentEvent, type SessionCreds } from './client';

export interface SSEHandlers {
  onEvent: (event: AgentEvent) => void;
  onStatus: (state: 'connecting' | 'connected' | 'error') => void;
}

/**
 * Header-authenticated SSE client using fetch() + ReadableStream so Bearer tokens
 * and X-Admin-Key are never placed into URL query parameters.
 */
export function subscribeEvents(
  creds: SessionCreds,
  projectId: string | null,
  sinceSeq: number,
  handlers: SSEHandlers,
): () => void {
  const controller = new AbortController();
  let stopped = false;

  const basePath = projectId
    ? `/api/v1/projects/${encodeURIComponent(projectId)}/events/stream`
    : '/api/v1/events/stream';

  const run = async (cursor: number) => {
    while (!stopped) {
      handlers.onStatus('connecting');
      try {
        const resp = await fetch(`${basePath}?since_seq=${cursor}`, {
          method: 'GET',
          credentials: 'same-origin',
          headers: {
            ...buildAuthHeaders(creds),
            Accept: 'text/event-stream',
          },
          signal: controller.signal,
        });
        if (!resp.ok || !resp.body) {
          handlers.onStatus('error');
          if (resp.status === 401 || resp.status === 403) {
            return;
          }
          await sleep(2500);
          continue;
        }
        handlers.onStatus('connected');

        const reader = resp.body.getReader();
        const decoder = new TextDecoder();
        let buffer = '';

        while (!stopped) {
          const { value, done } = await reader.read();
          if (done) break;
          buffer += decoder.decode(value, { stream: true });

          const blocks = buffer.split('\n\n');
          buffer = blocks.pop() ?? '';

          for (const block of blocks) {
            let dataLine = '';
            for (const line of block.split('\n')) {
              if (line.startsWith('data:')) {
                dataLine += line.slice(5).trim();
              }
            }
            if (!dataLine) continue;
            try {
              const evt = JSON.parse(dataLine) as AgentEvent;
              if (typeof evt.seq === 'number' && evt.seq > cursor) {
                cursor = evt.seq;
              }
              handlers.onEvent(evt);
            } catch {
              // ignore non-JSON keepalive comments
            }
          }
        }
      } catch {
        if (stopped) return;
        handlers.onStatus('error');
        await sleep(2500);
      }
    }
  };

  void run(sinceSeq);

  return () => {
    stopped = true;
    controller.abort();
  };
}

function sleep(ms: number): Promise<void> {
  return new Promise((resolve) => setTimeout(resolve, ms));
}
