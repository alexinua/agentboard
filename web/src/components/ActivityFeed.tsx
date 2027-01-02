import { useEffect, useState } from 'react';
import { api, type AgentEvent, type SessionCreds } from '../api/client';
import { subscribeEvents } from '../api/sse';

interface ActivityFeedProps {
  creds: SessionCreds;
  projectId: string | null;
}

export function ActivityFeed({ creds, projectId }: ActivityFeedProps) {
  const [events, setEvents] = useState<AgentEvent[]>([]);
  const [streamState, setStreamState] = useState<'connecting' | 'connected' | 'error'>('connecting');

  useEffect(() => {
    let active = true;
    const seen = new Set<number>();
    setEvents([]);

    const pushEvent = (evt: AgentEvent) => {
      if (!active || seen.has(evt.seq)) return;
      seen.add(evt.seq);
      setEvents((prev) => [evt, ...prev].slice(0, 150));
    };

    const start = async () => {
      let sinceSeq = 0;
      if (projectId) {
        try {
          const hist = await api.listProjectEvents(creds, projectId, 0);
          for (const e of hist.events) {
            pushEvent(e);
            if (e.seq > sinceSeq) sinceSeq = e.seq;
          }
        } catch {
          // continue straight to live stream
        }
      }
      if (!active) return;
      return subscribeEvents(creds, projectId, sinceSeq, {
        onEvent: pushEvent,
        onStatus: (st) => {
          if (active) setStreamState(st);
        },
      });
    };

    let unsub: (() => void) | undefined;
    void start().then((fn) => {
      unsub = fn;
    });

    return () => {
      active = false;
      unsub?.();
    };
  }, [projectId, creds.token, creds.adminKey]);

  return (
    <div>
      <header className="page-header">
        <div>
          <h1>Live Activity Feed</h1>
          <p className="page-desc">
            Append-only audit stream powered by PostgreSQL <code className="mono">LISTEN/NOTIFY</code>{' '}
            and header-authenticated SSE.
          </p>
        </div>
        <span
          className={`badge ${
            streamState === 'connected'
              ? 'badge-verified'
              : streamState === 'connecting'
                ? 'badge-warn'
                : 'badge-danger'
          }`}
        >
          <span
            className={`dot ${
              streamState === 'connected'
                ? 'dot-ok'
                : streamState === 'connecting'
                  ? 'dot-warn'
                  : 'dot-danger'
            }`}
          />
          {streamState}
        </span>
      </header>

      <section className="panel" style={{ padding: 0 }}>
        {events.length === 0 ? (
          <div className="empty-state">Waiting for events…</div>
        ) : (
          events.map((evt) => (
            <div key={evt.seq} className="event-row">
              <div className="event-head">
                <div className="inline-row">
                  <span className="chip">#{evt.seq}</span>
                  <span className="badge badge-info">{evt.event_type}</span>
                  <span style={{ fontSize: 12, color: 'var(--text-secondary)' }}>
                    {evt.entity_type}
                  </span>
                  {evt.client_name && (
                    <span className="chip" style={{ fontSize: 11 }}>
                      via {evt.client_name}
                    </span>
                  )}
                </div>
                <span className="mono" style={{ fontSize: 11.5, color: 'var(--text-muted)' }}>
                  {new Date(evt.created_at).toLocaleString()}
                </span>
              </div>
              <pre
                className="mono"
                style={{
                  margin: 0,
                  fontSize: 11.5,
                  color: 'var(--text-secondary)',
                  whiteSpace: 'pre-wrap',
                  wordBreak: 'break-word',
                }}
              >
                {JSON.stringify(evt.payload)}
              </pre>
            </div>
          ))
        )}
      </section>
    </div>
  );
}
