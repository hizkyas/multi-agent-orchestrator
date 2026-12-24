import { useEffect, useState } from 'react';

interface RunRecord {
  run_id: string;
  prompt: string;
  status: string;
  current_state: string;
  retries: number;
  total_tokens: number;
  total_cost_usd: number;
  error_msg?: string;
  created_at: string;
  updated_at: string;
}

interface TransitionRecord {
  from_state: string;
  to_state: string;
  reason: string;
  timestamp: string;
}

interface TraceEvent {
  event_type: string;
  agent_role?: string;
  latency_ms?: number;
  tokens?: number;
  cost_usd?: number;
  prompt_hash?: string;
  response_hash?: string;
  timestamp: string;
}

interface FilePatch {
  summary?: string;
  files?: { path: string; content: string }[];
}

interface RunDetail {
  run: RunRecord;
  transitions: TransitionRecord[];
  events: TraceEvent[];
  artifacts: {
    SpecTicket?: Record<string, unknown>;
    DesignDoc?: Record<string, unknown>;
    BackendPatch?: FilePatch;
    FrontendPatch?: FilePatch;
    TestReport?: Record<string, unknown>;
    ReviewVerdict?: { verdict?: string; summary?: string };
  };
}

type ArtifactTab = 'patches' | 'SpecTicket' | 'DesignDoc' | 'TestReport' | 'ReviewVerdict';

export default function App() {
  const [runs, setRuns] = useState<RunRecord[]>([]);
  const [selectedId, setSelectedId] = useState<string>('');
  const [detail, setDetail] = useState<RunDetail | null>(null);
  const [activeTab, setActiveTab] = useState<ArtifactTab>('patches');
  const [note, setNote] = useState('');
  const [error, setError] = useState('');

  async function loadRuns() {
    try {
      const res = await fetch('/api/runs');
      if (!res.ok) throw new Error(`HTTP ${res.status}`);
      const data = await res.json();
      const list: RunRecord[] = data.runs ?? [];
      setRuns(list);
      if (!selectedId && list.length > 0) {
        setSelectedId(list[0].run_id);
      }
      setError('');
    } catch (e) {
      setError(`Failed to load runs: ${String(e)}`);
    }
  }

  async function loadDetail(runId: string) {
    if (!runId) return;
    try {
      const res = await fetch(`/api/runs/${encodeURIComponent(runId)}`);
      if (!res.ok) throw new Error(`HTTP ${res.status}`);
      setDetail(await res.json());
      setError('');
    } catch (e) {
      setError(`Failed to load run detail: ${String(e)}`);
    }
  }

  useEffect(() => {
    void loadRuns();
  }, []);

  useEffect(() => {
    if (!selectedId) return;
    void loadDetail(selectedId);

    const es = new EventSource(`/api/runs/${encodeURIComponent(selectedId)}/stream`);
    es.onmessage = (msg) => {
      try {
        const snap = JSON.parse(msg.data) as Partial<RunDetail>;
        setDetail((prev) =>
          prev
            ? {
                ...prev,
                run: snap.run ?? prev.run,
                transitions: snap.transitions ?? prev.transitions,
                events: snap.events ?? prev.events,
              }
            : prev
        );
      } catch {
        // Ignore malformed SSE chunks
      }
    };
    return () => es.close();
  }, [selectedId]);

  async function submitDecision(action: 'approve' | 'reject') {
    if (!selectedId) return;
    const res = await fetch(`/api/runs/${encodeURIComponent(selectedId)}/${action}`, {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ reviewer: 'human-ui', note }),
    });
    if (!res.ok) {
      setError(await res.text());
      return;
    }
    setNote('');
    await loadRuns();
    await loadDetail(selectedId);
  }

  const totalLatencyMs = (detail?.events ?? []).reduce((acc, ev) => acc + (ev.latency_ms ?? 0), 0);
  const patches = [
    ...(detail?.artifacts.BackendPatch?.files ?? []),
    ...(detail?.artifacts.FrontendPatch?.files ?? []),
  ];

  return (
    <div style={{ fontFamily: 'system-ui, sans-serif', padding: 24, maxWidth: 1200, margin: '0 auto' }}>
      <h1>Multi-Agent Orchestrator Inspector</h1>
      {error && <div style={{ background: '#fee2e2', color: '#991b1b', padding: 12, borderRadius: 6, marginBottom: 16 }}>{error}</div>}

      <div style={{ display: 'grid', gridTemplateColumns: '300px 1fr', gap: 24 }}>
        <aside>
          <h2>Runs</h2>
          <button onClick={() => void loadRuns()} style={{ marginBottom: 12 }}>Refresh</button>
          <ul style={{ listStyle: 'none', padding: 0, margin: 0 }}>
            {runs.map((r) => (
              <li key={r.run_id} style={{ marginBottom: 8 }}>
                <button
                  onClick={() => setSelectedId(r.run_id)}
                  style={{
                    width: '100%',
                    textAlign: 'left',
                    padding: 10,
                    borderRadius: 6,
                    border: r.run_id === selectedId ? '2px solid #2563eb' : '1px solid #d1d5db',
                    background: '#fff',
                  }}
                >
                  <div><strong>{r.run_id}</strong></div>
                  <div style={{ fontSize: 12, color: '#4b5563' }}>{r.current_state} · {r.total_tokens} tok</div>
                </button>
              </li>
            ))}
          </ul>
        </aside>

        <main>
          {detail ? (
            <>
              <section style={{ border: '1px solid #e5e7eb', borderRadius: 8, padding: 16, marginBottom: 16 }}>
                <h2>{detail.run.run_id} — {detail.run.current_state}</h2>
                <p>{detail.run.prompt}</p>
                <div style={{ display: 'flex', gap: 24, fontSize: 14 }}>
                  <span><strong>Tokens:</strong> {detail.run.total_tokens}</span>
                  <span><strong>Cost:</strong> ${detail.run.total_cost_usd.toFixed(4)}</span>
                  <span><strong>Latency:</strong> {totalLatencyMs} ms</span>
                  <span><strong>Retries:</strong> {detail.run.retries}</span>
                </div>

                {detail.run.current_state === 'NEEDS_HUMAN' && (
                  <div style={{ marginTop: 16, display: 'flex', gap: 8, alignItems: 'center' }}>
                    <input
                      value={note}
                      onChange={(e) => setNote(e.target.value)}
                      placeholder="Approval/rejection note..."
                      style={{ flex: 1, padding: 8 }}
                    />
                    <button onClick={() => void submitDecision('approve')} style={{ background: '#16a34a', color: '#fff', padding: '8px 14px', border: 0, borderRadius: 6 }}>
                      Approve
                    </button>
                    <button onClick={() => void submitDecision('reject')} style={{ background: '#dc2626', color: '#fff', padding: '8px 14px', border: 0, borderRadius: 6 }}>
                      Reject
                    </button>
                  </div>
                )}
              </section>

              <section style={{ marginBottom: 16 }}>
                <h3>FSM Timeline (Live SSE)</h3>
                <ol>
                  {(detail.transitions ?? []).map((t, idx) => (
                    <li key={idx} style={{ marginBottom: 6 }}>
                      <code>{t.from_state} → {t.to_state}</code>: {t.reason}
                    </li>
                  ))}
                </ol>
              </section>

              <section style={{ marginBottom: 16 }}>
                <h3>Token & Latency Metrics by Agent</h3>
                <table style={{ width: '100%', borderCollapse: 'collapse', fontSize: 14 }}>
                  <thead>
                    <tr style={{ textAlign: 'left', borderBottom: '1px solid #d1d5db' }}>
                      <th>Agent</th><th>Tokens</th><th>Latency (ms)</th><th>Prompt Hash</th>
                    </tr>
                  </thead>
                  <tbody>
                    {(detail.events ?? []).map((ev, i) => (
                      <tr key={i} style={{ borderBottom: '1px solid #f3f4f6' }}>
                        <td>{ev.agent_role ?? ev.event_type}</td>
                        <td>{ev.tokens ?? 0}</td>
                        <td>{ev.latency_ms ?? 0}</td>
                        <td><code>{(ev.prompt_hash ?? '').slice(0, 12)}</code></td>
                      </tr>
                    ))}
                  </tbody>
                </table>
              </section>

              <section>
                <div style={{ display: 'flex', gap: 8, marginBottom: 12 }}>
                  {(['patches', 'SpecTicket', 'DesignDoc', 'TestReport', 'ReviewVerdict'] as ArtifactTab[]).map((tab) => (
                    <button
                      key={tab}
                      onClick={() => setActiveTab(tab)}
                      style={{
                        padding: '6px 12px',
                        borderRadius: 6,
                        border: '1px solid #d1d5db',
                        background: activeTab === tab ? '#2563eb' : '#f9fafb',
                        color: activeTab === tab ? '#fff' : '#111827',
                      }}
                    >
                      {tab === 'patches' ? 'Patches / Diff' : tab}
                    </button>
                  ))}
                </div>

                {activeTab === 'patches' ? (
                  patches.length === 0 ? (
                    <p style={{ color: '#6b7280' }}>No file patches recorded yet.</p>
                  ) : (
                    patches.map((f, idx) => (
                      <div key={idx} style={{ marginBottom: 12 }}>
                        <div><strong>{f.path}</strong></div>
                        <pre style={{ background: '#111827', color: '#f9fafb', padding: 12, borderRadius: 6, overflowX: 'auto' }}>{f.content}</pre>
                      </div>
                    ))
                  )
                ) : (
                  <pre style={{ background: '#111827', color: '#f9fafb', padding: 12, borderRadius: 6, overflowX: 'auto' }}>
                    {JSON.stringify(detail.artifacts[activeTab] ?? { status: 'not yet generated' }, null, 2)}
                  </pre>
                )}
              </section>
            </>
          ) : (
            <p>Select a run to inspect timeline, metrics, and diffs.</p>
          )}
        </main>
      </div>
    </div>
  );
}
