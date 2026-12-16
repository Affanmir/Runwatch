import { useState } from 'react';
import { ArrowUpRight, CheckCircle2, CircleX, Clock3, Workflow } from 'lucide-react';
import { bins, number, seconds, summarise, type Run, type Pool } from './data';

const categories = ['success', 'failed', 'active', 'other'] as const;
const titles = ['Succeeded', 'Failed', 'Active', 'Other'];
const clock = (t: number) =>
  new Date(t).toLocaleTimeString([], { hour12: false, hour: '2-digit', minute: '2-digit' });

function Spark({ values }: { values: number[] }) {
  const max = Math.max(1, ...values);
  const path = values
    .map((n, i) => (i ? 'L' : 'M') + (100 * i) / (values.length - 1) + ',' + (30 - (n * 26) / max))
    .join(' ');
  return (
    <svg className="spark" viewBox="0 0 100 34" aria-hidden="true">
      <path d={path + ' L100,34 L0,34 Z'} fill="currentColor" opacity=".09" />
      <path
        d={path}
        fill="none"
        strokeWidth="2"
        strokeLinecap="round"
        strokeLinejoin="round"
        stroke="currentColor"
      />
    </svg>
  );
}

export function Activity({
  runs,
  start,
  end,
  pools,
  workloadMissing,
}: {
  runs: Run[];
  start: number;
  end: number;
  pools: Pool[];
  workloadMissing: boolean;
}) {
  const [duration, setDuration] = useState(false);
  const [focus, setFocus] = useState<number>();
  const summary = summarise(runs);
  const groups = bins(runs, start, end, 24);
  const max = Math.max(
    4,
    ...groups.map((b) => (duration ? (b.measured ? b.elapsed / b.measured : 0) : b.total)),
  );
  const step = Math.ceil(max / 4);
  const stats = [
    {
      label: 'Workflow runs',
      value: number(runs.length),
      icon: Workflow,
      values: groups.map((b) => b.total),
      color: 'violet',
      title: 'Runs created in the selected period',
    },
    {
      label: 'Success rate',
      value: summary.rate,
      icon: CheckCircle2,
      values: groups.map((b) => (b.success + b.failed ? b.success / (b.success + b.failed) : 0)),
      color: 'green',
      title: 'Succeeded divided by succeeded and failed runs',
    },
    {
      label: 'Failed runs',
      value: number(summary.failed),
      icon: CircleX,
      values: groups.map((b) => b.failed),
      color: 'red',
      title: 'Failures, timeouts, stale runs and action required',
    },
    {
      label: 'Avg. duration',
      value: summary.duration,
      icon: Clock3,
      values: groups.map((b) => (b.measured ? b.elapsed / b.measured : 0)),
      color: 'blue',
      title: 'Mean duration of successful first attempts with measured time',
    },
  ];
  const distribution = Object.entries(
    pools.reduce(
      (a, p) => {
        a[p.name] = (a[p.name] || 0) + p.running + p.queued;
        return a;
      },
      {} as Record<string, number>,
    ),
  ).sort((a, b) => b[1] - a[1]);
  const count = distribution.reduce((a, b) => a + b[1], 0);
  const queued = pools.reduce((n, p) => n + p.queued, 0);
  const colors = ['#6359e9', '#31b69d', '#f1ac4a', '#698fdf', '#e56882', '#83a6b6'];
  let offset = 0;
  return (
    <>
      <section className="kpis">
        {stats.map((s) => (
          <div key={s.label} title={s.title} className={'card kpi ' + s.color}>
            <div className="row">
              <s.icon size={17} />
              {s.label}
            </div>
            <div className="stat">
              <strong>{s.value}</strong>
              <Spark values={s.values} />
            </div>
          </div>
        ))}
      </section>
      <section className="charts">
        <div className="card activity">
          <div className="space">
            <h2>Workflow activity</h2>
            <div className="switch">
              {['Runs', 'Duration'].map((v, i) => (
                <button key={v} aria-pressed={duration === !!i} onClick={() => setDuration(!!i)}>
                  {v}
                </button>
              ))}
            </div>
          </div>
          <div className="legend">
            {duration ? (
              <span>
                <i className="dot active" />
                Mean successful run duration
              </span>
            ) : (
              categories.map((k, i) => (
                <span key={k}>
                  <i className={'dot ' + k} />
                  {titles[i]}
                </span>
              ))
            )}
          </div>
          {runs.length === 0 ? (
            <div className="empty">No runs in this period</div>
          ) : (
            <div className="plot">
              {[4, 3, 2, 1, 0].map((n) => (
                <div key={n} className="gridline" style={{ bottom: n * 25 + '%' }}>
                  <span>{duration ? seconds(n * step) : n * step}</span>
                </div>
              ))}
              <div className="columns" onMouseLeave={() => setFocus(undefined)}>
                {groups.map((b, i) => {
                  const d = b.measured ? b.elapsed / b.measured : 0;
                  return (
                    <button
                      type="button"
                      key={i}
                      className="column"
                      onMouseEnter={() => setFocus(i)}
                      onFocus={() => setFocus(i)}
                      onBlur={() => setFocus(undefined)}
                      onClick={() => setFocus(i)}
                      aria-label={clock(b.start) + ' ' + (duration ? seconds(d) : b.total + ' runs')}
                    >
                      <span
                        className="stack"
                        style={{ height: (100 * (duration ? d : b.total)) / (4 * step) + '%' }}
                      >
                        {duration ? (
                          <span className="active" style={{ flex: 1 }} />
                        ) : (
                          categories.map((k) => <span className={k} style={{ flex: b[k] }} key={k} />)
                        )}
                      </span>
                      {focus === i && (
                        <span
                          className="tooltip"
                          style={
                            i < 8
                              ? { left: 0 }
                              : i >= 16
                                ? { right: 0 }
                                : { left: '50%', transform: 'translateX(-50%)' }
                          }
                        >
                          <b>
                            {clock(b.start)} – {clock(b.end)}
                          </b>
                          {duration ? (
                            <span>{b.measured ? seconds(d) : 'No samples'}</span>
                          ) : (
                            categories.map((k, j) => (
                              <span key={k}>
                                {titles[j]} <strong>{b[k]}</strong>
                              </span>
                            ))
                          )}
                        </span>
                      )}
                    </button>
                  );
                })}
              </div>
              <div className="axis">
                {[0, 1, 2, 3, 4].map((n) => (
                  <span key={n}>{clock(start + ((end - start) * n) / 4)}</span>
                ))}
              </div>
            </div>
          )}
        </div>
        <div className="card workload">
          <div className="space">
            <h2>Runner workload</h2>
            <a href="#pools" aria-label="See all runner pools">
              <ArrowUpRight size={18} />
            </a>
          </div>
          {workloadMissing ? (
            <div className="empty">Runner workload unavailable</div>
          ) : (
            <>
              <div className="ringGroup">
                <div className="ring" aria-label={count + ' active jobs'}>
                  <svg viewBox="0 0 120 120" aria-hidden="true">
                    <circle cx="60" cy="60" r="50" fill="none" stroke="#edf0f5" strokeWidth="13" />
                    {distribution.map(([name, n], i) => {
                      const share = count ? (n / count) * 100 : 0;
                      const start = offset;
                      offset += share;
                      return (
                        <circle
                          key={name}
                          cx="60"
                          cy="60"
                          r="50"
                          pathLength={100}
                          fill="none"
                          stroke={colors[i % colors.length]}
                          strokeWidth="13"
                          strokeDasharray={Math.max(0, share - (share === 100 ? 0 : 0.65)) + ' 100'}
                          strokeDashoffset={-start}
                          transform="rotate(-90 60 60)"
                        />
                      );
                    })}
                  </svg>
                  <div>
                    <strong>{count}</strong>
                    <span>Active jobs</span>
                  </div>
                </div>
                <div className="distribution">
                  {distribution.slice(0, 6).map(([name, n], i) => (
                    <div className="row" key={name}>
                      <i className="dot" style={{ backgroundColor: colors[i % colors.length] }} />
                      <span title={name}>{name}</span>
                      <b>{n}</b>
                    </div>
                  ))}
                  {!distribution.length && <small>No pools reported</small>}
                </div>
              </div>
              <div className="ringFoot">
                <div>
                  <i className="dot success" />
                  Running <b>{count - queued}</b>
                </div>
                <div>
                  <i className="dot amber" />
                  Queued <b>{queued}</b>
                </div>
              </div>
            </>
          )}
        </div>
      </section>
    </>
  );
}
