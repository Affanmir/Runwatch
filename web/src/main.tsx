import { useState, useEffect, useRef } from 'react';
import { createRoot } from 'react-dom/client';
import {
  Activity as Pulse,
  ArrowRight,
  ArrowUpRight,
  Bell,
  CalendarDays,
  CheckCircle2,
  ChevronDown,
  ChevronRight,
  CircleDashed,
  CircleX,
  ExternalLink,
  GitBranch,
  Info,
  LayoutDashboard,
  Menu,
  Radio,
  RefreshCw,
  Search,
  Server,
  TriangleAlert,
  Webhook,
  Workflow,
  X,
} from 'lucide-react';
import { Activity } from './Charts';
import { AlertSettings } from './Settings';
import {
  AccessError,
  loadDashboard,
  visiblePages,
  result,
  seconds,
  human,
  relative,
  metricBins,
  metricLabel,
  metricValue,
  number,
  type Dashboard,
  type Run,
  type Point,
} from './data';
import './style.css';

const pages = [
  ['overview', 'Overview', LayoutDashboard],
  ['runs', 'Workflow runs', Workflow],
  ['pools', 'Runner pools', Server],
  ['metrics', 'Metrics', Pulse],
  ['findings', 'Findings', TriangleAlert],
  ['rules', 'Alert rules', Bell],
  ['destinations', 'Destinations', Webhook],
] as const;

function RunTable({ runs, preview = false }: { runs: Run[]; preview?: boolean }) {
  const [filter, setFilter] = useState(''),
    [query, setQuery] = useState(''),
    [limit, setLimit] = useState(25);
  const list = preview
    ? runs
    : runs.filter(
        (r) =>
          (!filter || result(r) === filter) &&
          (r.repo + ' ' + r.workflow + ' ' + r.id).toLowerCase().includes(query.toLowerCase()),
      );
  return (
    <section className="card">
      <div className="sectionHead space">
        <h2>
          {preview ? 'Recent runs' : 'All runs'} <small>{list.length}</small>
        </h2>
        {preview ? (
          <a className="link" href="#runs">
            View all <ArrowRight size={15} />
          </a>
        ) : (
          <div className="row filters">
            <label className="search">
              <Search size={15} />
              <input
                type="search"
                placeholder="Search runs"
                aria-label="Search runs"
                value={query}
                onChange={(e) => setQuery(e.target.value)}
              />
            </label>
            <select aria-label="Run status" value={filter} onChange={(e) => setFilter(e.target.value)}>
              <option value="">All statuses</option>
              <option value="success">Succeeded</option>
              <option value="failed">Failed</option>
              <option value="active">Active</option>
              <option value="other">Other</option>
            </select>
          </div>
        )}
      </div>
      <div className="scroll">
        <table>
          <thead>
            <tr>
              <th>Workflow</th>
              <th>Repository</th>
              <th>Status</th>
              <th>Duration</th>
              <th>Created</th>
              <th>
                <span className="sr">Open run</span>
              </th>
            </tr>
          </thead>
          <tbody>
            {list.slice(0, preview ? 6 : limit).map((r) => {
              const status = result(r);
              const Icon = { success: CheckCircle2, active: Radio, failed: CircleX, other: CircleDashed }[
                status
              ];
              return (
                <tr key={r.repo + r.id + '-' + r.attempt}>
                  <td>
                    <div className="truncate" title={r.workflow}>
                      {r.workflow || 'Run #' + r.id}
                    </div>
                    {r.attempt > 1 && <small>Attempt {r.attempt}</small>}
                  </td>
                  <td className="muted">{r.repo.split('/').pop()}</td>
                  <td>
                    <span className={'badge ' + status}>
                      <Icon size={13} />
                      {human(r.conclusion || r.status)}
                    </span>
                  </td>
                  <td>{(r.measured ?? r.duration > 0) ? seconds(r.duration) : '—'}</td>
                  <td title={new Date(r.created).toLocaleString()} className="muted">
                    {relative(r.created)}
                  </td>
                  <td>
                    <a
                      aria-label={'Open workflow run ' + r.id}
                      href={'https://github.com/' + r.repo + '/actions/runs/' + r.id}
                      target="_blank"
                      rel="noreferrer"
                    >
                      <ExternalLink size={15} />
                    </a>
                  </td>
                </tr>
              );
            })}
          </tbody>
        </table>
      </div>
      {!list.length && <div className="empty">No matching workflow runs</div>}
      {!preview && list.length > limit && (
        <button className="more" onClick={() => setLimit(limit + 25)}>
          Show more runs
        </button>
      )}
    </section>
  );
}

function MetricHistory({ points, start, end }: { points: Point[]; start: number; end: number }) {
  const [key, setKey] = useState('queued');
  const [hover, setHover] = useState<{ repo: string; column: number }>();
  const keys = [...new Set(points.flatMap((p) => Object.keys(p.metrics)))];
  const names = [...new Set(points.map((p) => p.repo))];
  const metric = keys.includes(key) ? key : keys[0];
  const top = Math.max(0, ...points.map((p) => p.metrics[metric] || 0)) || 1;
  const time = (at: number) =>
    new Date(at).toLocaleTimeString([], { hour: '2-digit', minute: '2-digit', hour12: false });
  return (
    <>
      <section className="card">
        <div className="sectionHead space">
          <div>
            <h2>Collection history</h2>
            <small>Peak per interval · Blank intervals have no samples</small>
          </div>
          {keys.length > 0 && (
            <select value={metric} aria-label="History metric" onChange={(e) => setKey(e.target.value)}>
              {keys.map((k) => (
                <option key={k} value={k}>
                  {metricLabel(k)}
                </option>
              ))}
            </select>
          )}
        </div>
        {names.map((name) => {
          const rows = points.filter((p) => p.repo === name && Number.isFinite(p.metrics[metric]));
          const series = metricBins(rows, metric, start, end);
          const current = hover?.repo === name ? series[hover.column] : undefined;
          const label = (b: (typeof series)[number]) =>
            time(b.start) +
            ' – ' +
            time(b.end) +
            ' · ' +
            (b.samples ? metricValue(metric, b.peak) : 'No samples');
          return (
            <div key={name} className="history">
              <div className="space">
                <b>{name}</b>
                <small>{rows.length} samples</small>
              </div>
              <div className="samples" onMouseLeave={() => setHover(undefined)}>
                {series.map((b, i) => (
                  <button
                    key={i}
                    aria-label={label(b)}
                    onClick={() => setHover({ repo: name, column: i })}
                    onMouseEnter={() => setHover({ repo: name, column: i })}
                    onFocus={() => setHover({ repo: name, column: i })}
                    onBlur={() => setHover(undefined)}
                  >
                    {b.samples > 0 && <span style={{ height: Math.max(4, (100 * b.peak) / top) + '%' }} />}
                  </button>
                ))}
              </div>
              <div className="space">
                <small>{time(start)}</small>
                <small>
                  {current
                    ? label(current)
                    : rows.length
                      ? 'Last sample · ' + metricValue(metric, rows.at(-1)!.metrics[metric])
                      : 'No samples'}
                </small>
                <small>{time(end)}</small>
              </div>
            </div>
          );
        })}
        {!points.length && <div className="empty">No samples for this period</div>}
      </section>
      {names.map((name) => (
        <div className="card" key={name}>
          <div className="sectionHead">
            <h2>{name}</h2>
          </div>
          <div className="signals">
            {Object.entries(points.filter((p) => p.repo === name).at(-1)!.metrics).map(([k, v]) => (
              <div key={k}>
                <small>{metricLabel(k)}</small>
                <b>{metricValue(k, v)}</b>
              </div>
            ))}
          </div>
        </div>
      ))}
    </>
  );
}

function App() {
  const [raw, setRaw] = useState<Dashboard>(),
    [error, setError] = useState<Error>(),
    [loading, setLoading] = useState(false);
  const [repo, setRepo] = useState(''),
    [hours, setHours] = useState(24),
    [hash, setHash] = useState(location.hash),
    [open, setOpen] = useState(false);
  const [end, setEnd] = useState(Date.now());
  const refreshing = useRef(false);
  const accessLost = useRef(false);
  const needsLogin = error instanceof AccessError;
  function onAccessError(e: AccessError) {
    // A settings request can expire while a dashboard poll is in flight.
    accessLost.current = true;
    setRaw(undefined);
    setError(e);
    setLoading(false);
  }
  async function refresh() {
    if (accessLost.current || refreshing.current) return;
    refreshing.current = true;
    setLoading(true);
    try {
      const d = await loadDashboard();
      if (accessLost.current) return;
      setRaw(d);
      setError(undefined);
      setEnd(Date.now());
    } catch (e) {
      if (accessLost.current) return;
      if (e instanceof AccessError) return onAccessError(e);
      setError(e instanceof Error ? e : new Error('Unable to load dashboard'));
    } finally {
      refreshing.current = false;
      setLoading(false);
    }
  }
  useEffect(() => {
    const navigate = () => {
      setHash(location.hash);
      setOpen(false);
      window.scrollTo(0, 0);
    };
    window.addEventListener('hashchange', navigate);
    return () => window.removeEventListener('hashchange', navigate);
  }, []);
  useEffect(() => {
    if (needsLogin) return;
    refresh();
    const id = window.setInterval(refresh, 30000);
    return () => window.clearInterval(id);
  }, [needsLogin]);
  const navigation = visiblePages(pages, raw);
  const [page, title] = navigation.find((p) => '#' + p[0] === hash) ?? pages[0];
  const start = end - 3600000 * hours;
  const match = (item: { repo: string }) => !repo || repo === item.repo;
  const latest = new Map((raw?.points || []).filter(match).map((p) => [p.repo, p.metrics]));
  const pending = Array.from(latest.values()).reduce((sum, m) => sum + (m.backfill || 0), 0);
  const hasSample = raw?.updated && Date.parse(raw.updated) > 0;
  const stale = hasSample && Date.now() - Date.parse(raw.updated) > 360000;
  const available = (item: { repo: string }) => hasSample && !stale && match(item) && !latest.get(item.repo)?.stale;
  const pools = (raw?.pools || []).filter(available);
  const runs = (raw?.runs || [])
    .filter((r) => match(r) && Date.parse(r.created) >= start && Date.parse(r.created) <= end)
    .sort((a, b) => Date.parse(b.created) - Date.parse(a.created));
  const points = (raw?.points || []).filter(
    (p) => match(p) && Date.parse(p.at) >= start && Date.parse(p.at) <= end,
  );
  const findings = (raw?.findings || []).filter(available);
  const errors = Object.entries(raw?.errors || {}).filter(([name, e]) => e && match({ repo: name }));
  const service = stale ? 'unknown' : raw?.service || 'unknown';
  const settings = page === 'rules' || page === 'destinations';
  const missing = !hasSample || stale || errors.some(([name]) => !latest.has(name) || latest.get(name)?.stale);
  return (
    <>
      {open && <button className="shade" onClick={() => setOpen(false)} aria-label="Close navigation" />}
      <aside className={open ? 'open' : ''}>
        <a href="#overview" className="brand" onClick={() => setOpen(false)}>
          <span>
            <Pulse size={22} strokeWidth={2.5} />
          </span>
          Runwatch
        </a>
        <nav>
          {navigation.map(([id, label, Icon], i) => (
            <div key={id}>
              {(i === 0 || i === 5) && <h3>{i === 0 ? 'Monitor' : 'Configure'}</h3>}
              <a
                href={'#' + id}
                aria-current={id === page ? 'page' : undefined}
                onClick={() => setOpen(false)}
              >
                <Icon size={17} />
                {label}
                {id === 'findings' && findings.length > 0 && <b>{findings.length}</b>}
              </a>
            </div>
          ))}
        </nav>
        <div className="service">
          <b>GitHub Actions</b>
          <span className="row">
            <i
              className={
                'dot ' + (service === 'operational' ? 'success' : service === 'unknown' ? 'other' : 'amber')
              }
            />
            {human(service)}
          </span>
        </div>
      </aside>
      <main>
        <header className="space">
          <div className="row">
            <button aria-label="Menu" className="mobile" onClick={() => setOpen(!open)}>
              {open ? <X /> : <Menu />}
            </button>
            <span className="muted">{settings ? 'Configure' : 'Monitor'}</span>
            <ChevronRight size={14} color="#a0a6b3" />
            <b>{title}</b>
          </div>
          <div className="row">
            <span className="sync">
              <i className={'dot ' + (error || errors.length || stale ? 'amber' : 'success')} />
              {needsLogin ? 'Access required' : raw?.mode === 'demo'
                ? 'Demo data'
                : error
                  ? 'Offline'
                  : stale
                    ? 'Stale'
                    : hasSample
                      ? 'Updated ' + relative(raw.updated).toLowerCase()
                      : 'Connecting'}
            </span>
            <button
              title="Refresh dashboard"
              className="icon"
              aria-label="Refresh dashboard"
              onClick={refresh}
              disabled={loading || needsLogin}
            >
              <RefreshCw className={loading ? 'spin' : ''} size={15} />
            </button>
          </div>
        </header>
        <div className="content">
          <div className="heading space">
            <h1>{title}</h1>
            {!settings && (
              <div className="row filters">
                <label className="choice">
                  <GitBranch size={15} />
                  <select aria-label="Repository" value={repo} onChange={(e) => setRepo(e.target.value)}>
                    <option value="">All repositories</option>
                    {(raw?.repos || []).map((r) => (
                      <option value={r} key={r}>
                        {r}
                      </option>
                    ))}
                  </select>
                  <ChevronDown size={14} />
                </label>
                {page !== 'pools' && page !== 'findings' && (
                  <label className="choice">
                    <CalendarDays size={15} />
                    <select
                      aria-label="Time range"
                      value={hours}
                      onChange={(e) => setHours(+e.target.value)}
                    >
                      {[1, 6, 12, 24].map((v) => (
                        <option value={v} key={v}>
                          Last {v} hour{v === 1 ? '' : 's'}
                        </option>
                      ))}
                    </select>
                    <ChevronDown size={14} />
                  </label>
                )}
              </div>
            )}
          </div>
          {error && (
            <div role="alert" className="warning">
              {error.message}{' '}
              {needsLogin ? (
                <button className="link" onClick={() => location.reload()}>Reload page</button>
              ) : (
                <button onClick={refresh} disabled={loading}>Try again</button>
              )}
            </div>
          )}
          {raw && !raw.canConfigure && (hash === '#rules' || hash === '#destinations') && (
            <div role="status" className="sampling">
              <Info size={16} />
              <span>Read-only access. Only administrators can manage alerts and destinations.</span>
            </div>
          )}
          {errors.map(([name, reason]) => (
            <div key={name} role="alert" className="warning">
              <b>{name}</b> · {reason}
              {(!latest.has(name) || Boolean(latest.get(name)?.stale)) &&
                ' · Live workload and findings unavailable.'}
            </div>
          ))}
          {pending > 0 && !settings && (
            <div role="status" className="sampling">
              <Info size={16} />
              <span>
                <b>Sampled history</b> · Job details pending for {number(pending)}{' '}
                {pending === 1 ? 'run' : 'runs'}. Timing and failure counts may change.
              </span>
            </div>
          )}
          {stale && (
            <div role="alert" className="warning">
              The latest sample is over six minutes old. Values may be stale.
            </div>
          )}
          {raw && !hasSample && !error && !errors.length && !settings && (
            <div role="status" className="notice">
              Waiting for the first collection. Data will appear automatically.
            </div>
          )}
          {!raw && loading && <div className="empty">Loading workflow data…</div>}
          {raw && page === 'overview' && (
            <>
              <Activity
                runs={runs}
                start={start}
                end={end}
                pools={pools}
                workloadMissing={missing && !pools.length}
              />
              <RunTable runs={runs} preview />
            </>
          )}
          {raw && page === 'runs' && <RunTable runs={runs} />}
          {raw && page === 'metrics' && <MetricHistory points={points} start={start} end={end} />}
          {raw && page === 'pools' && (
            <>
              <section className="card">
                <div className="sectionHead">
                  <h2>Current workload</h2>
                </div>
                <div className="scroll">
                  <table>
                    <thead>
                      <tr>
                        {[
                          'Pool',
                          'Repository',
                          'Running',
                          'Queued',
                          'Oldest wait',
                          'Mean wait',
                          'Mean execution',
                          'Longest active',
                        ].map((t) => (
                          <th key={t}>{t}</th>
                        ))}
                      </tr>
                    </thead>
                    <tbody>
                      {pools.map((p) => (
                        <tr key={p.name + p.repo}>
                          <td>{p.name}</td>
                          <td>{p.repo.split('/').pop()}</td>
                          <td>{p.running}</td>
                          <td>{p.queued}</td>
                          <td>{seconds(p.oldest)}</td>
                          <td>{p.waitSamples ? seconds(p.wait) : "—"}</td>
                          <td>{p.samples ? seconds(p.execution) : "—"}</td>
                          <td>{seconds(p.longest)}</td>
                        </tr>
                      ))}
                    </tbody>
                  </table>
                </div>
                {!pools.length && (
                  <div className="empty">
                    {missing ? 'Runner workload unavailable' : 'No runner pools reported'}
                  </div>
                )}
              </section>
              <section className="card">
                <div className="sectionHead">
                  <h2>Actions Runner Controller</h2>
                  <small>All connected sources</small>
                </div>
                {stale ? (
                  <div className="empty">Controller metrics are stale</div>
                ) : !Object.keys(raw.arc || {}).length ? (
                  <div className="empty">No controller metrics connected</div>
                ) : (
                  <div className="signals">
                    {Object.entries(raw.arc).map(([k, v]) => (
                      <div key={k}>
                        <small>{human(k)}</small>
                        <b>{k.endsWith('_seconds') ? seconds(v) : number(v)}</b>
                      </div>
                    ))}
                  </div>
                )}
              </section>
            </>
          )}
          {raw && page === 'findings' && (
            <section className="card">
              <div className="sectionHead">
                <h2>
                  Current findings <small>{findings.length}</small>
                </h2>
              </div>
              <div className="scroll">
                <table>
                  <thead>
                    <tr>
                      <th>Finding</th>
                      <th>Repository</th>
                      <th>Pool</th>
                      <th>Observed</th>
                      <th>Baseline</th>
                      <th>Run</th>
                    </tr>
                  </thead>
                  <tbody>
                    {findings.map((f, i) => (
                      <tr key={i}>
                        <td>{human(f.kind)}</td>
                        <td>{f.repo.split('/').pop()}</td>
                        <td>{f.pool || '—'}</td>
                        <td>
                          {f.value
                            ? ['backlog', 'queue_growth'].includes(f.kind)
                              ? number(f.value)
                              : seconds(f.value)
                            : '—'}
                        </td>
                        <td>{f.baseline ? seconds(f.baseline) : '—'}</td>
                        <td>
                          {f.runId ? (
                            <a
                              className="link"
                              href={
                                'https://github.com/' +
                                f.repo +
                                '/actions/runs/' +
                                f.runId +
                                (f.jobId ? '/job/' + f.jobId : '')
                              }
                              target="_blank"
                              rel="noreferrer"
                            >
                              Open <ArrowUpRight size={14} />
                            </a>
                          ) : (
                            '—'
                          )}
                        </td>
                      </tr>
                    ))}
                  </tbody>
                </table>
              </div>
              {!findings.length && (
                <div className="empty">
                  {missing
                    ? 'Findings unavailable for affected repositories'
                    : 'No findings in this selection'}
                </div>
              )}
            </section>
          )}
          {settings && raw?.canConfigure && (
            <AlertSettings
              key={page}
              rulesPage={page === 'rules'}
              repos={raw.repos}
              refreshAt={end}
              onAccessError={onAccessError}
            />
          )}
        </div>
      </main>
    </>
  );
}

createRoot(document.getElementById('root')!).render(<App />);
