import test from 'node:test';
import assert from 'node:assert/strict';
import { bins, summarise, seconds, metricBins, metricValue } from '../src/data.ts';
const run = (when, conclusion, duration = 60) => ({
  created: new Date(when).toISOString(),
  conclusion,
  duration,
  status: conclusion ? 'completed' : 'queued',
});
test('valid zero seconds count toward the mean, missing time does not', () => {
  const zero = run(1, 'success', 0);
  const stats = summarise([{ ...zero, measured: true }, { ...zero, measured: false }, run(2, 'success', 20)]);
  assert.equal(stats.duration, '10s');
});
test('bins include the end boundary once and exclude out of range', () => {
  const entries = bins(
    [
      run(1, 'success'),
      run(2, 'failure'),
      run(3, 'success'),
      run(4, null),
      run(5, 'cancelled'),
      run(6, 'success'),
    ],
    2,
    5,
    3,
  );
  assert.deepEqual(
    entries.map((x) => x.total),
    [1, 1, 2],
  );
  assert.equal(entries[2].other, 1);
  assert.equal(entries[2].active, 1);
});
test('cancelled and queued attempts are excluded from success rate and duration', () => {
  const stats = summarise([
    run(100, 'cancelled'),
    run(200, 'success', 32),
    run(300, 'timed_out'),
    run(400, null),
  ]);
  assert.equal(stats.rate, '50%');
  assert.equal(stats.duration, '32s');
  assert.equal(summarise([]).duration, '—');
  assert.equal(seconds(59.9), '1m 0s');
});
test('successful retries affect the pass rate but not first-attempt duration', () => {
  const stats = summarise([
    { ...run(100, 'success', 15), attempt: 1 },
    { ...run(200, 'success', 30), attempt: 2 },
  ]);
  assert.equal(stats.rate, '100%');
  assert.equal(stats.duration, '15s');
});
test('history covers the full selected window, retaining gaps, zero readings and peak values', () => {
  const hour = 3600000;
  const point = (t, n) => ({ at: new Date(t).toISOString(), metrics: { queued: n } });
  const rows = [point(-1, 3), point(0, 9), point(hour, 0), point(24 * hour + 1, 100)];
  for (let i = 0; i <= 180; i++) rows.push(point(21 * hour + i * 60000, i));
  const series = metricBins(rows, 'queued', 0, 24 * hour);
  assert.equal(series.length, 48);
  assert.equal(series[0].peak, 9);
  assert.equal(series[1].samples, 0);
  assert.equal(series[2].samples, 1);
  assert.equal(series[2].peak, 0);
  assert.equal(series[47].peak, 180);
  assert.equal(
    series.reduce((a, b) => a + b.samples, 0),
    183,
  );
  assert.equal(metricBins(rows, 'wait', 0, hour).length, 30);
});
test('runner duration metrics are displayed with time units', () => {
  for (const key of ['longest', 'arc_startup_seconds', 'arc_execution_seconds'])
    assert.equal(metricValue(key, 70), '1m 10s');
});
