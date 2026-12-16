import { useEffect, useRef, useState } from 'react';
import { Bell, Pencil, Plus, Send, Trash2, Webhook, X } from 'lucide-react';
import {
  AccessError,
  metricInfo,
  metricLabel,
  metricValue,
  request,
  type Alerts,
  type Destination,
  type Rule,
} from './data';

type FormState = { item: Rule | Destination; mode: 'edit' | 'delete' | 'test' };

type SettingsProps = {
  rulesPage: boolean;
  repos: string[];
  refreshAt: number;
  onAccessError: (error: AccessError) => void;
};

export function AlertSettings({ rulesPage, repos, refreshAt, onAccessError }: SettingsProps) {
  const [data, setData] = useState<Alerts>();
  const [form, setForm] = useState<FormState>();
  const [error, setError] = useState(''),
    [notice, setNotice] = useState('');
  const [busy, setBusy] = useState(false);
  const [fetchError, setFetchError] = useState('');
  const requestNumber = useRef(0);
  const active = useRef(true);
  const dialog = useRef<HTMLDialogElement>(null);
  const endpoint = rulesPage ? '/api/rules' : '/api/destinations';
  const noun = rulesPage ? 'rule' : 'destination';
  useEffect(() => {
    active.current = true;
    return () => {
      active.current = false;
      requestNumber.current++;
    };
  }, []);
  function stopForAccessError(error: AccessError) {
    active.current = false;
    requestNumber.current++;
    onAccessError(error);
  }
  async function refresh() {
    if (!active.current) return;
    const current = ++requestNumber.current;
    try {
      const response = await request<Alerts>('/api/alerts');
      if (current !== requestNumber.current) return;
      setFetchError('');
      setData({
        ...response,
        rules: response.rules || [],
        destinations: response.destinations || [],
        targets: response.targets || [],
        metrics: response.metrics || [],
      });
    } catch (e) {
      if (current !== requestNumber.current) return;
      if (e instanceof AccessError) return stopForAccessError(e);
      setFetchError(e instanceof Error ? e.message : 'Could not fetch alert settings');
    }
  }
  useEffect(() => {
    refresh();
  }, [refreshAt]);
  function show(item: Rule | Destination, mode: FormState['mode'] = 'edit') {
    setForm({ item: { ...item }, mode });
    setError('');
    setNotice('');
    dialog.current?.showModal();
  }
  function close() {
    dialog.current?.close();
    setForm(undefined);
  }
  function add() {
    if (!data) return;
    show(
      rulesPage
        ? {
            id: 0,
            name: '',
            repo: '',
            metric: data.metrics[0] || 'queued',
            threshold: 5,
            enabled: true,
            destination: 0,
            firing: false,
          }
        : { id: 0, name: '', target: data.targets[0] || '', kind: 'webhook', status: '' },
    );
  }
  async function submit() {
    if (!active.current || !form || busy) return;
    setBusy(true);
    setError('');
    setNotice('');
    const { item, mode } = form;
    try {
      if (mode === 'delete') await request(endpoint + '/' + item.id, 'DELETE');
      else if (mode === 'test') await request(endpoint + '/' + item.id + '/test', 'POST');
      else await request(endpoint, 'POST', item);
      if (!active.current) return;
      close();
      setNotice(
        mode === 'test'
          ? 'Test delivery succeeded.'
          : (rulesPage ? 'Alert rule' : 'Destination') + (mode === 'delete' ? ' deleted.' : ' saved.'),
      );
    } catch (e) {
      if (!active.current) return;
      if (e instanceof AccessError) return stopForAccessError(e);
      setError(e instanceof Error ? e.message : 'Unable to update settings');
    }
    await refresh();
    if (active.current) setBusy(false);
  }
  function actions(item: Rule | Destination) {
    return (
      <div className="actions">
        {'target' in item && (
          <button className="btn" onClick={() => show(item, 'test')}>
            <Send size={14} />
            Test
          </button>
        )}
        <button className="btn" onClick={() => show(item)} aria-label={'Edit ' + item.name}>
          <Pencil size={14} />
          Edit
        </button>
        <button className="icon" aria-label={'Delete ' + item.name} onClick={() => show(item, 'delete')}>
          <Trash2 size={14} />
        </button>
      </div>
    );
  }
  const adding = !form?.item.id;
  const hasTargets = !!data?.targets.length;
  const item = form?.item;
  function change(fields: Partial<Rule> | Partial<Destination>) {
    if (form) setForm({ ...form, item: { ...form.item, ...fields } });
  }
  return (
    <>
      {!form && fetchError && (
        <div className="warning" role="alert">
          {fetchError}{' '}
          <button
            onClick={() => {
              setFetchError('');
              refresh();
            }}
          >
            Try again
          </button>
        </div>
      )}
      {notice && (
        <div className="notice" role="status">
          {notice}
        </div>
      )}
      {data && (
        <>
          {!rulesPage && !hasTargets && (
            <div className="warning">
              No webhook targets configured. Add a named target on the server before creating a destination.
            </div>
          )}
          <section className="card">
            <div className="sectionHead space">
              <h2 className="row">
                {rulesPage ? <Bell size={17} /> : <Webhook size={17} />}
                {rulesPage ? 'Threshold rules' : 'Webhook destinations'}
              </h2>
              <button className="btn primary" onClick={add} disabled={!rulesPage && !hasTargets}>
                <Plus size={16} />
                {rulesPage ? 'New rule' : 'New destination'}
              </button>
            </div>
            <div className="scroll">
              {rulesPage ? (
                <table>
                  <thead>
                    <tr>
                      <th>Rule</th>
                      <th>Repository</th>
                      <th>Condition</th>
                      <th>Delivery</th>
                      <th>Status</th>
                      <th>Actions</th>
                    </tr>
                  </thead>
                  <tbody>
                    {data.rules.map((r) => (
                      <tr key={r.id}>
                        <td>
                          <div className="truncate" title={r.name}>
                            {r.name}
                          </div>
                        </td>
                        <td>{r.repo || 'Any repository'}</td>
                        <td>
                          {metricLabel(r.metric)} ≥ {metricValue(r.metric, r.threshold)}
                        </td>
                        <td>
                          {r.destination
                            ? data.destinations.find((d) => d.id === r.destination)?.name || 'Unavailable'
                            : 'Dashboard only'}
                        </td>
                        <td>
                          <span
                            className={'badge ' + (!r.enabled ? 'other' : r.firing ? 'failed' : 'success')}
                          >
                            {!r.enabled ? 'Paused' : r.firing ? 'Firing' : 'Enabled'}
                          </span>
                        </td>
                        <td>{actions(r)}</td>
                      </tr>
                    ))}
                  </tbody>
                </table>
              ) : (
                <table>
                  <thead>
                    <tr>
                      <th>Name</th>
                      <th>Type</th>
                      <th>Target alias</th>
                      <th>Last delivery</th>
                      <th>Actions</th>
                    </tr>
                  </thead>
                  <tbody>
                    {data.destinations.map((d) => (
                      <tr key={d.id}>
                        <td>{d.name}</td>
                        <td>{d.kind === 'google_chat' ? 'Google Chat' : 'Webhook'}</td>
                        <td>{d.target}</td>
                        <td>{d.status || 'Never sent'}</td>
                        <td>{actions(d)}</td>
                      </tr>
                    ))}
                  </tbody>
                </table>
              )}
            </div>
            {!(rulesPage ? data.rules : data.destinations).length && (
              <div className="empty">
                {rulesPage
                  ? 'No rules yet. Create a rule to track a threshold.'
                  : 'No destinations yet. Webhook URLs stay on the server.'}
              </div>
            )}
          </section>
          {rulesPage && !data.destinations.length && (
            <small>
              Dashboard alerts work without a webhook.{' '}
              <a className="link" href="#destinations">
                Manage destinations
              </a>
            </small>
          )}
        </>
      )}
      <dialog
        ref={dialog}
        aria-labelledby="editor-title"
        onCancel={(e) => {
          if (busy) e.preventDefault();
          else {
            setError('');
            close();
          }
        }}
      >
        {form && item && data && (
          <>
            <div className="space">
              <h2 id="editor-title">
                {form.mode === 'edit'
                  ? adding
                    ? 'New'
                    : 'Edit'
                  : form.mode === 'delete'
                    ? 'Delete'
                    : 'Test'}{' '}
                {noun}
              </h2>
              <button
                className="icon"
                disabled={busy}
                aria-label="Close"
                onClick={() => {
                  setError('');
                  close();
                }}
              >
                <X size={16} />
              </button>
            </div>
            <form
              onSubmit={(e) => {
                e.preventDefault();
                submit();
              }}
            >
              {form.mode === 'edit' ? (
                <>
                  <label>
                    Name
                    <input
                      autoFocus
                      required
                      maxLength={80}
                      pattern=".*\S.*"
                      value={item.name}
                      onChange={(e) => change({ name: e.target.value })}
                      placeholder={rulesPage ? 'Long queue wait' : 'Build notifications'}
                    />
                  </label>
                  {'metric' in item ? (
                    <>
                      <label>
                        Repository
                        <select value={item.repo} onChange={(e) => change({ repo: e.target.value })}>
                          <option value="">Any repository</option>
                          {repos.map((r) => (
                            <option key={r}>{r}</option>
                          ))}
                        </select>
                      </label>
                      <label>
                        Metric
                        <select value={item.metric} onChange={(e) => change({ metric: e.target.value })}>
                          {data.metrics.map((m) => (
                            <option key={m} value={m}>
                              {metricLabel(m)}
                            </option>
                          ))}
                        </select>
                      </label>
                      <label>
                        Threshold ≥{metricInfo[item.metric]?.[1] === 's' ? ' (seconds)' : ''}
                        <input
                          type="number"
                          min="0"
                          step="any"
                          required
                          value={Number.isNaN(item.threshold) ? '' : item.threshold}
                          onChange={(e) => change({ threshold: e.target.valueAsNumber })}
                        />
                      </label>
                      <label>
                        Destination
                        <select
                          value={item.destination}
                          onChange={(e) => change({ destination: +e.target.value })}
                        >
                          <option value={0}>Dashboard only</option>
                          {data.destinations.map((d) => (
                            <option key={d.id} value={d.id}>
                              {d.name}
                            </option>
                          ))}
                        </select>
                      </label>
                      <label className="row">
                        <input
                          type="checkbox"
                          checked={item.enabled}
                          onChange={(e) => change({ enabled: e.target.checked })}
                        />
                        Enabled
                      </label>
                    </>
                  ) : (
                    <>
                      <label>
                        Type
                        <select
                          value={item.kind}
                          onChange={(e) => change({ kind: e.target.value as Destination['kind'] })}
                        >
                          <option value="webhook">Webhook</option>
                          <option value="google_chat">Google Chat</option>
                        </select>
                      </label>
                      <label>
                        Target alias
                        <select
                          required
                          value={item.target}
                          onChange={(e) => change({ target: e.target.value })}
                        >
                          {data.targets.map((t) => (
                            <option key={t}>{t}</option>
                          ))}
                        </select>
                      </label>
                      <p>
                        Only server-configured aliases are available. The webhook URL stays on the server.
                      </p>
                    </>
                  )}
                </>
              ) : (
                <p>
                  {form.mode === 'delete'
                    ? 'Permanently delete “' + item.name + '”?'
                    : 'Send a test notification to “' + item.name + '” now?'}
                </p>
              )}
              {error && (
                <div className="warning" role="alert">
                  {error}
                </div>
              )}
              <div className="actions">
                <button
                  type="button"
                  className="btn"
                  disabled={busy}
                  onClick={() => {
                    setError('');
                    close();
                  }}
                >
                  Cancel
                </button>
                <button
                  className={'btn ' + (form.mode === 'delete' ? 'danger' : 'primary')}
                  disabled={busy}
                >
                  {busy
                    ? 'Working…'
                    : form.mode === 'delete'
                      ? 'Delete'
                      : form.mode === 'test'
                        ? 'Send test'
                        : 'Save ' + noun}
                </button>
              </div>
            </form>
          </>
        )}
      </dialog>
    </>
  );
}
