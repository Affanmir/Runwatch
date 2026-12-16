export const trendHours = [1, 6, 24, 168, 336];

export function periodLabel(hours: number) {
  return hours > 24 ? hours / 24 + ' days' : hours + (hours === 1 ? ' hour' : ' hours');
}

export function trendsURL(hours: number, repo: string) {
  const params = new URLSearchParams({ hours: String(hours) });
  if (repo) params.set('repo', repo);
  return '/api/trends?' + params;
}

export type Measure = 'pass' | 'duration' | 'wait' | 'execution';
export type Bucket = Record<Measure, number | null> & {
  at: string;
  runs: number;
  durationSamples: number;
  failures: number;
  waitSamples: number;
  jobs: number;
  pending: number;
};
type Summary = Bucket & { complete: boolean };
export type History = {
  start: string;
  end: string;
  buckets: Bucket[];
  current: Summary;
  previous: Summary;
};

export const samples = { pass: 'runs', duration: 'durationSamples', wait: 'waitSamples', execution: 'jobs' } as const;

export function comparison(key: Measure, { current, previous }: History) {
  const value = current[key];
  const prior = previous[key];
  if (!current.complete || !previous.complete) return { reason: 'Partial history' } as const;
  const timing = key === 'wait' || key === 'execution';
  if (timing && [current, previous].some((period) => period.pending > period.runs * 0.05)) {
    return { reason: 'Job details pending' } as const;
  }
  const count = samples[key];
  if (value === null || prior === null || current[count] < 5 || previous[count] < 5) {
    return { reason: 'Need 5 samples per period' } as const;
  }
  const delta = value - prior;
  if (timing && (current.pending || previous.pending)) return { delta, tone: 'estimate' } as const;
  const better = key === 'pass' ? delta > 0 : delta < 0;
  return { delta, tone: delta === 0 ? 'steady' : better ? 'better' : 'worse' } as const;
}

// Center each measurement in its interval. Missing samples break the line.
export function segments(buckets: Bucket[], key: Measure, top: number) {
  const lines: { x: number; y: number }[][] = [];
  buckets.forEach((bucket, i) => {
    const v = bucket[key];
    if (v === null) return;
    if (!i || buckets[i - 1][key] === null) lines.push([]);
    lines[lines.length - 1].push({ x: 100 * (i + 0.5) / buckets.length, y: 100 * (1 - v / top) });
  });
  return lines;
}
