import React, { useEffect, useState } from "react";
import { Activity, RefreshCw, RotateCcw } from "lucide-react";
import { apiFetch, type Session } from "../api/client";
import { CircuitStateBadge, ReasonDialog } from "../components/Common";

interface QueueRow {
  queue: string;
  weight: number;
  pending: number;
  active: number;
  archived: number;
}

export function OpsPortal({ session }: { session: Session }) {
  const [streamConnected, setStreamConnected] = useState(false);
  const [streamCounts, setStreamCounts] = useState<Record<string, number>>({});
  const [queues, setQueues] = useState<QueueRow[]>([]);
  const [lhdnHealth, setLhdnHealth] = useState<{ circuitState: string; rateLimitPerMin: number; mode: string }>({
    circuitState: "CLOSED",
    rateLimitPerMin: 60,
    mode: "MOCK_LHDN"
  });
  const [replayTask, setReplayTask] = useState<{ id: string; queue: string } | null>(null);

  const loadSnapshot = async () => {
    const [qRes, lRes, tRes] = await Promise.all([
      apiFetch<{ queues: QueueRow[] }>("/ops/queues", session.accessToken),
      apiFetch<{ circuitState: string; rateLimitPerMin: number; mode: string }>("/ops/lhdn", session.accessToken),
      apiFetch<{ countsByStatus: Record<string, number> }>("/ops/throughput", session.accessToken)
    ]);
    setQueues(qRes.queues);
    setLhdnHealth(lRes);
    setStreamCounts(tRes.countsByStatus);
  };

  useEffect(() => {
    void loadSnapshot();
    if (typeof EventSource === "undefined") {
      return;
    }
    const es = new EventSource(`/api/v1/ops/stream?token=${encodeURIComponent(session.accessToken)}`);
    es.addEventListener("ops", (ev) => {
      try {
        const parsed = JSON.parse((ev as MessageEvent).data) as { countsByStatus: Record<string, number> };
        setStreamCounts(parsed.countsByStatus || {});
        setStreamConnected(true);
      } catch {
        // ignore parse errors
      }
    });
    es.onerror = () => {
      setStreamConnected(false);
    };
    return () => es.close();
  }, [session.accessToken]);

  return (
    <div className="space-y-6">
      <div className="flex flex-wrap items-center justify-between gap-3">
        <div className="flex items-center gap-3">
          <h2 className="text-lg font-bold text-slate-900 flex items-center gap-2">
            <Activity className="h-5 w-5 text-indigo-600" />
            Platform Operations (SSE Stream)
          </h2>
          <span className={`rounded-full px-2.5 py-0.5 text-xs font-semibold ${streamConnected ? "bg-emerald-100 text-emerald-800" : "bg-amber-100 text-amber-800"}`}>
            {streamConnected ? "SSE Connected" : "Stream Degraded (Manual Refresh)"}
          </span>
        </div>

        <div className="flex items-center gap-3">
          <CircuitStateBadge state={lhdnHealth.circuitState} />
          <button
            type="button"
            onClick={() => void loadSnapshot()}
            className="inline-flex items-center gap-1.5 rounded-md border border-slate-300 bg-white px-3 py-1.5 text-xs font-medium text-slate-700 hover:bg-slate-50"
          >
            <RefreshCw className="h-3.5 w-3.5" />
            Manual Refresh
          </button>
        </div>
      </div>

      <div className="grid gap-4 sm:grid-cols-2 lg:grid-cols-4">
        {Object.entries(streamCounts).map(([st, cnt]) => (
          <div key={st} className="rounded-xl bg-white p-4 border border-slate-200 shadow-sm">
            <div className="text-xs text-slate-500">{st}</div>
            <div className="mt-1 text-2xl font-bold text-slate-900">{cnt}</div>
          </div>
        ))}
      </div>

      <div className="rounded-xl border border-slate-200 bg-white p-5 shadow-sm">
        <h3 className="text-sm font-bold text-slate-900 mb-3">Asynq Queues &amp; Dead-Letter Archive</h3>
        <div className="overflow-x-auto">
          <table className="w-full text-left text-xs">
            <thead className="bg-slate-100 text-slate-700">
              <tr>
                <th className="px-3 py-2">Queue</th>
                <th className="px-3 py-2">Weight</th>
                <th className="px-3 py-2">Pending</th>
                <th className="px-3 py-2">Active</th>
                <th className="px-3 py-2">Archived (DLQ)</th>
                <th className="px-3 py-2">Action</th>
              </tr>
            </thead>
            <tbody>
              {queues.map((q) => (
                <tr key={q.queue} className="border-t border-slate-100">
                  <td className="px-3 py-2 font-mono font-semibold">{q.queue}</td>
                  <td className="px-3 py-2">{q.weight}</td>
                  <td className="px-3 py-2">{q.pending}</td>
                  <td className="px-3 py-2">{q.active}</td>
                  <td className="px-3 py-2">{q.archived}</td>
                  <td className="px-3 py-2">
                    <button
                      type="button"
                      onClick={() => setReplayTask({ id: `latest-${q.queue}`, queue: q.queue })}
                      className="inline-flex items-center gap-1 rounded border border-slate-300 px-2 py-1 text-[11px] hover:bg-slate-50"
                    >
                      <RotateCcw className="h-3 w-3" /> Replay DLQ
                    </button>
                  </td>
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      </div>

      <ReasonDialog
        open={!!replayTask}
        title={`Replay Dead-Letter Task (${replayTask?.queue})`}
        auditConsequence="Replaying a dead-lettered task is logged with SRE actor identity and reason."
        onClose={() => setReplayTask(null)}
        onConfirm={async ({ reason }) => {
          if (!replayTask) return;
          await apiFetch(`/ops/dead-letter/${replayTask.id}:retry?queue=${replayTask.queue}`, session.accessToken, {
            method: "POST",
            body: JSON.stringify({ reason })
          });
          setReplayTask(null);
          await loadSnapshot();
        }}
      />
    </div>
  );
}
