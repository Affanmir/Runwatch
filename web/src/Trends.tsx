import { useEffect, useEffectEvent, useState } from 'react';
import { ArrowDown, ArrowUp, CheckCircle2, Hourglass, Info, Timer, Workflow } from 'lucide-react';
import { AccessError, number, percent, request, seconds } from './data';
import { comparison, periodLabel, samples, segments, trendsURL, type History, type Measure } from './periods';
import './trends.css';

const charts = [
  ['pass', 'Workflow pass rate', 'Includes observed retries. Excludes canceled and skipped runs.', CheckCircle2, 'green'],
  ['duration', 'Workflow duration', 'Average creation to finish for successful first attempts', Workflow, 'violet'],
  ['wait', 'Job pickup time', 'Average time from job creation to start', Hourglass, 'blue'],
  ['execution', 'Job runtime', 'Average from job start to completion', Timer, 'violet'],
] as const;

function format(key: Measure, value: number | null) {
  if (value === null) return '—';
  return key === 'pass' ? percent(value) : seconds(value);
}

function Change({ data, metric }: { data: History; metric: Measure }) {
  const change = comparison(metric, data);
  if (change.reason) return <small>{change.reason}</small>;
  const { delta, tone } = change;
  if (!delta) return <span className="trendChange steady">{tone === 'estimate' ? 'Similar · Estimate' : 'Unchanged'}</span>;
  const Arrow = delta > 0 ? ArrowUp : ArrowDown;
  const amount = Math.abs(delta);
  const size = metric === 'pass'
    ? (amount < 0.1 ? '<0.1' : number(amount)) + ' pp'
    : seconds(amount);
  return (
    <span className={'trendChange ' + tone}>
      <Arrow size={14} aria-hidden />
      <span className="sr">{delta > 0 ? 'Up' : 'Down'}</span>
      {size} · {tone === 'estimate' ? 'Estimate' : tone === 'better' ? 'Better' : 'Worse'}
    </span>
  );
}

const day = new Intl.DateTimeFormat(undefined, { day: 'numeric', month: 'short' });
const time = new Intl.DateTimeFormat(undefined, { hour: '2-digit', minute: '2-digit', hourCycle: 'h23' });

function Plot({ data, metric, title }: { data: History; metric: Measure; title: string }) {
  const [cursor, setCursor] = useState<number>();
  const { buckets } = data;
  const start = Date.parse(data.start);
  const end = Date.parse(data.end);
  const ticks = end - start > 86400000 ? day : time;
  const top = metric === 'pass' ? 100 : Math.max(1, ...buckets.map((b) => b[metric] ?? 0));
  const lines = segments(buckets, metric, top);
  if (!lines.length) return <div className="empty trendBlank">No samples in this period</div>;

  const count = buckets.length;
  const selected = Math.min(cursor ?? count - 1, count - 1);
  const bucket = buckets[selected];
  const from = Date.parse(bucket.at);
  const to = selected + 1 < count ? Date.parse(buckets[selected + 1].at) : end;
  const interval = day.format(from) + ' ' + time.format(from) + ' – ' +
    (day.format(from) === day.format(to) ? '' : day.format(to) + ' ') + time.format(to);
  const detail = interval + ' · ' + (bucket[metric] === null ? 'No samples' : format(metric, bucket[metric]));
  const total = data.current[samples[metric]];
  const unit = metric === 'pass' || metric === 'duration' ? 'attempt' : 'job';
  const caption = number(total) + ' ' + unit + (total === 1 ? '' : 's') +
    (metric === 'pass' ? ' · ' + number(data.current.failures) + ' failed' : ' timed');
  const move = (e: React.PointerEvent<HTMLDivElement>) => {
    const { left, width } = e.currentTarget.getBoundingClientRect();
    setCursor(Math.max(0, Math.min(count - 1, Math.floor(count * (e.clientX - left) / width))));
  };
  return (
    <div className="trendArea">
      <div
        className="trendPlot"
        role="slider"
        tabIndex={0}
        aria-label={title + ' by time interval'}
        aria-valuemin={0}
        aria-valuemax={count - 1}
        aria-valuenow={selected}
        aria-valuetext={detail}
        onPointerDown={move}
        onPointerMove={move}
        onPointerLeave={(e) => {
          if (e.pointerType === 'mouse' && !e.currentTarget.matches(':focus-visible')) setCursor(undefined);
        }}
        onFocus={() => setCursor((v) => v ?? count - 1)}
        onBlur={() => setCursor(undefined)}
        onKeyDown={(e) => {
          const positions: Record<string, number> = {
            ArrowLeft: selected - 1, ArrowRight: selected + 1, ArrowUp: selected + 1,
            ArrowDown: selected - 1, Home: 0, End: count - 1,
          };
          if (positions[e.key] === undefined) return;
          e.preventDefault();
          setCursor(Math.max(0, Math.min(count - 1, positions[e.key])));
        }}
      >
        {[0, 0.5, 1].map((scale) => (
          <div key={scale} className="trendTick" style={{ bottom: scale * 100 + '%' }}>
            <span>{format(metric, scale * top)}</span>
          </div>
        ))}
        <svg aria-hidden width="100%" height="100%" viewBox="0 0 100 100" preserveAspectRatio="none">
          <defs>
            <linearGradient id={'fade-' + metric} x2="0" y2="1">
              <stop stopColor="currentColor" stopOpacity=".19" />
              <stop offset="1" stopColor="currentColor" stopOpacity=".02" />
            </linearGradient>
          </defs>
          {lines.map((line) => {
            const path = 'M' + line.map(({ x, y }) => x + ',' + y).join(' L');
            return (
              <g key={line[0].x}>
                <path d={path + ' V100 H' + line[0].x + ' Z'} fill={'url(#fade-' + metric + ')'} />
                <path d={path} fill="none" stroke="currentColor" strokeWidth={2.25}
                  strokeLinejoin="round" strokeLinecap="round" vectorEffect="non-scaling-stroke" />
              </g>
            );
          })}
        </svg>
        {cursor !== undefined && (
          <i className="trendCursor" style={{ left: 100 * (selected + 0.5) / count + '%' }} />
        )}
        {lines.flat().map(({ x, y }) => (
          <i key={x} className="trendDot" style={{ left: x + '%', top: y + '%' }} />
        ))}
      </div>
      <div className="trendDates">
        {[0, 0.5, 1].map((part) => <span key={part}>{ticks.format(start + (end - start) * part)}</span>)}
      </div>
      <small className="trendDetail">{cursor === undefined ? caption : detail}</small>
    </div>
  );
}

type Props = {
  hours: number;
  repo: string;
  refreshAt: number;
  onAccessError: (e: AccessError) => void;
};

export function Trends({ hours, repo, refreshAt, onAccessError }: Props) {
  const [data, setData] = useState<History>();
  const [error, setError] = useState(false);
  const [retry, setRetry] = useState(0);
  const accessLost = useEffectEvent(onAccessError);
  useEffect(() => {
    const controller = new AbortController();
    request<History>(trendsURL(hours, repo), 'GET', undefined, controller.signal).then((history) => {
      if (controller.signal.aborted) return;
      setData(history);
      setError(false);
    }).catch((e) => {
      if (controller.signal.aborted) return;
      if (e instanceof AccessError) return accessLost(e);
      setError(true);
    });
    return () => controller.abort();
  }, [hours, repo, refreshAt, retry]);

  if (error) return (
    <div className="warning" role="alert">
      Couldn’t load trends.{' '}
      <button className="link" onClick={() => { setError(false); setData(undefined); setRetry(retry + 1); }}>
        Try again
      </button>
    </div>
  );
  if (!data) return <div className="empty" role="status">Loading trends…</div>;
  const { current, previous } = data;
  const pending = current.pending + previous.pending;
  return (
    <>
      <div className="trendIntro">
        <b>CI health</b> · Compared with the previous {periodLabel(hours)}. Select a point for details.
      </div>
      {(!current.complete || !previous.complete || pending > 0) && (
        <div className="sampling" role="status">
          <Info size={16} />
          <span>
            {!current.complete
              ? 'Only part of this period has been observed. Comparisons are paused. '
              : !previous.complete && 'Waiting for a full previous period to compare. '}
            {pending > 0 && 'Job data is incomplete. Timing comparisons are estimates or paused until more jobs arrive.'}
          </span>
        </div>
      )}
      <div className="trendGrid">
        {charts.map(([key, title, hint, Icon, color]) => (
          <section className={'card trendCard ' + color} key={key}>
            <h2 className="row"><Icon size={17} />{title}</h2>
            <div className="space">
              <strong>{format(key, current[key])}</strong>
              <Change data={data} metric={key} />
            </div>
            <small>{hint}</small>
            <Plot data={data} metric={key} title={title} />
          </section>
        ))}
      </div>
      <small>
        Intervals use the workflow’s final update as its finish time. Times are local. Gaps mean no samples.
        Job timings include successful jobs only. Pass rate changes use percentage points (pp).
      </small>
    </>
  );
}
