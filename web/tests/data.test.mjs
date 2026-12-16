import test from 'node:test';
import assert from 'node:assert/strict';
import { bins, summarise, seconds, percent, metricValue } from '../src/data.ts';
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
test('runner duration metrics are displayed with time units', () => {
  for (const key of ['longest', 'arc_startup_seconds', 'arc_execution_seconds'])
    assert.equal(metricValue(key, 70), '1m 10s');
});
test('small measured changes are distinct from zero and perfect results', () => {
  assert.equal(percent(100 * 2173 / 2174), '>99.9%');
  assert.equal(percent(0.01), '<0.1%');
  assert.equal(percent(100), '100%');
  assert.equal(percent(0), '0%');
  assert.equal(seconds(0.0001), '<1ms');
  assert.equal(seconds(0), '0s');
});
