export type Run = {
  repo: string;
  id: number;
  workflow: string;
  status: string;
  conclusion: string;
  created: string;
  duration: number;
  measured?: boolean;
  attempt: number;
};
export type Pool = {
  repo: string;
  name: string;
  queued: number;
  running: number;
  wait: number;
  waitSamples: number;
  samples: number;
  execution: number;
  oldest: number;
  longest: number;
};
export type Point = { at: string; repo: string; metrics: Record<string, number> };
export type Finding = {
  repo: string;
  kind: string;
  pool: string;
  runId: number;
  jobId: number;
  value: number;
  baseline: number;
};
export type Dashboard = {
  canConfigure: boolean;
  mode: string;
  updated: string;
  repos: string[];
  points: Point[];
  pools: Pool[];
  runs: Run[];
  findings: Finding[];
  errors: Record<string, string>;
  service: string;
  arc: Record<string, number>;
};
export type Rule = {
  id: number;
  name: string;
  repo: string;
  metric: string;
  threshold: number;
  enabled: boolean;
  destination: number;
  firing: boolean;
};
export type Destination = {
  id: number;
  name: string;
  kind: 'google_chat' | 'webhook';
  target: string;
  status: string;
};
export type Alerts = { rules: Rule[]; destinations: Destination[]; targets: string[]; metrics: string[] };

export const number = (n: number) => n.toLocaleString(undefined, { maximumFractionDigits: 1 });
export function seconds(s: number) {
  if (!Number.isFinite(s) || s < 0) return '—';
  if (s > 0 && s < 1) return Math.round(s * 1000) + 'ms';
  const v = Math.round(s);
  if (v < 60) return v + 's';
  if (v < 3600) return Math.floor(v / 60) + 'm ' + (v % 60) + 's';
  return Math.floor(v / 3600) + 'h ' + Math.floor((v % 3600) / 60) + 'm';
}
export function human(s: string) {
  return s.replaceAll('_', ' ').replace(/^./, (v) => v.toUpperCase());
}
export function relative(iso: string) {
  const delta = Date.now() - Date.parse(iso);
  if (!Number.isFinite(delta)) return '—';
  if (delta < 60000) return 'Just now';
  if (delta < 3600000) return Math.floor(delta / 60000) + 'm ago';
  if (delta < 86400000) return Math.floor(delta / 3600000) + 'h ago';
  return Math.floor(delta / 86400000) + 'd ago';
}
export type Result = 'success' | 'failed' | 'active' | 'other';
export function result(run: Run): Result {
  if (run.status !== 'completed') return 'active';
  if (run.conclusion === 'success') return 'success';
  if (['failure', 'timed_out', 'action_required', 'startup_failure', 'stale'].includes(run.conclusion))
    return 'failed';
  return 'other';
}
export function bins(runs: Run[], from: number, to: number, count: number) {
  const interval = (to - from) / count;
  const out = Array.from({ length: count }, (_, i) => ({
    start: from + i * interval,
    end: from + (i + 1) * interval,
    success: 0,
    failed: 0,
    active: 0,
    other: 0,
    total: 0,
    elapsed: 0,
    measured: 0,
  }));
  for (const run of runs) {
    const timestamp = Date.parse(run.created);
    if (!Number.isFinite(timestamp) || timestamp < from || timestamp > to) continue;
    const b = out[Math.min(count - 1, Math.floor((timestamp - from) / interval))];
    b[result(run)]++;
    b.total++;
    if (run.attempt !== undefined && run.attempt > 1) continue;
    if ((run.measured ?? run.duration > 0) && result(run) === 'success') {
      b.elapsed += run.duration;
      b.measured++;
    }
  }
  return out;
}
export function summarise(runs: Run[]) {
  const [b] = bins(runs, 0, Date.now() + 60000, 1);
  const completed = b.success + b.failed;
  return {
    ...b,
    rate: completed ? number((100 * b.success) / completed) + '%' : '—',
    duration: b.measured ? seconds(b.elapsed / b.measured) : '—',
  };
}
export function metricBins(points: Point[], metric: string, from: number, to: number) {
  // Keep gaps visible even when the first sample is well into the selected period.
  const count = Math.min(48, Math.max(1, Math.ceil((to - from) / 120000)));
  const width = (to - from) / count;
  const out = Array.from({ length: count }, (_, i) => ({
    start: from + i * width,
    end: from + (i + 1) * width,
    samples: 0,
    peak: 0,
  }));
  for (const p of points) {
    const time = Date.parse(p.at);
    const value = p.metrics[metric];
    if (!Number.isFinite(time) || !Number.isFinite(value) || time < from || time > to) continue;
    const b = out[Math.min(count - 1, Math.floor((time - from) / width))];
    b.samples++;
    b.peak = Math.max(b.peak, value);
  }
  return out;
}
export const metricInfo: Record<string, [string, string]> = {
  longest: ['Longest execution', 's'],
  arc_pending: ['Pending ARC runners', ''],
  arc_failed: ['Failed ARC runners', ''],
  arc_scrape_failures: ['ARC scrape failures', ''],
  arc_startup_seconds: ['ARC startup', 's'],
  arc_execution_seconds: ['ARC execution', 's'],
  queued: ['Queued jobs', ''],
  running: ['Running jobs', ''],
  wait: ['Mean wait', 's'],
  execution: ['Mean execution', 's'],
  duration: ['Mean workflow duration', 's'],
  oldest: ['Oldest queue age', 's'],
  failed: ['Failed jobs', ''],
  stuck: ['Stuck items', ''],
  success_rate: ['Success rate', '%'],
  active: ['Active workflows', ''],
  gaps: ['Coverage gaps', ''],
  approval: ['Awaiting approval', ''],
  regressions: ['Regressions', ''],
  api_latency: ['GitHub API latency', 's'],
  rate_remaining: ['API requests left', ''],
  service_issue: ['GitHub incident', ''],
  stale: ['Stale collection', ''],
};
export function metricLabel(k: string) {
  return metricInfo[k]?.[0] || human(k);
}
export function metricValue(k: string, v: number) {
  return metricInfo[k]?.[1] === 's' ? seconds(v) : number(v) + (metricInfo[k]?.[1] || '');
}
export class AccessError extends Error {
  name = 'AccessError';
}

async function apiResponse(url: string, method = 'GET', body?: unknown) {
  const response = await fetch(url, {
    method,
    redirect: 'manual',
    headers: { 'X-Runwatch': '1', 'Content-Type': 'application/json', Accept: 'application/json' },
    body: body ? JSON.stringify(body) : undefined,
    signal: AbortSignal.timeout(15000),
  });
  if (response.status === 403) {
    throw new AccessError('Access denied. Check your account permissions.');
  }
  if (
    response.type === 'opaqueredirect' ||
    response.status === 401 ||
    (response.ok && response.headers.get('Content-Type')?.includes('text/html'))
  ) {
    throw new AccessError('Your session may have expired. Reload the page to sign in again.');
  }
  if (!response.ok) {
    const payload = await response.json().catch(() => ({}));
    throw new Error(payload.error || 'Request failed (' + response.status + ')');
  }
  return response;
}

export async function request<T>(url: string, method = 'GET', body?: unknown): Promise<T> {
  return (await apiResponse(url, method, body)).json();
}

export async function loadDashboard(): Promise<Dashboard> {
  const response = await apiResponse('/api/dashboard');
  const role = response.headers.get('X-Runwatch-Role');
  // Standalone installations have no role header. The API enforces permissions on every request.
  return { ...(await response.json()), canConfigure: role === null || role === 'admin' };
}

export function visiblePages<T extends readonly [string, ...unknown[]]>(
  pages: readonly T[],
  dashboard?: Dashboard,
) {
  return pages.filter(([id]) => dashboard?.canConfigure || (id !== 'rules' && id !== 'destinations'));
}
