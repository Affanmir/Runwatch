import test from 'node:test';
import assert from 'node:assert/strict';
import { comparison, periodLabel, segments, trendHours, trendsURL } from '../src/periods.ts';

const summary = {
  complete: true, pass: 80, duration: 82, wait: 15, execution: 30,
  runs: 10, durationSamples: 8, jobs: 6, waitSamples: 5, pending: 0,
};

test('range labels and filters match the history API', () => {
  assert.deepEqual(trendHours.map(periodLabel), ['1 hour', '6 hours', '24 hours', '7 days', '14 days']);
  assert.equal(trendsURL(24, ''), '/api/trends?hours=24');
  assert.equal(trendsURL(336, 'example/services'), '/api/trends?hours=336&repo=example%2Fservices');
});

test('higher pass rate and lower timing are improvements, including a zero-second wait', () => {
  const history = {
    previous: summary,
    current: { ...summary, pass: 90, duration: 88, wait: 0, execution: 25 },
  };
  assert.deepEqual(comparison('pass', history), { delta: 10, tone: 'better' });
  assert.deepEqual(comparison('duration', history), { delta: 6, tone: 'worse' });
  assert.deepEqual(comparison('wait', history), { delta: -15, tone: 'better' });
  assert.deepEqual(comparison('execution', history), { delta: -5, tone: 'better' });
  assert.equal(comparison('pass', { current: summary, previous: history.current }).tone, 'worse');
  assert.equal(comparison('duration', { current: summary, previous: summary }).tone, 'steady');
});

test('comparisons use per-metric sample counts and coverage of both periods', () => {
  for (const period of ['current', 'previous']) {
    const history = (fields) => ({ current: summary, previous: summary, [period]: { ...summary, ...fields } });
    for (const [metric, count] of Object.entries({
      pass: 'runs', duration: 'durationSamples', wait: 'waitSamples', execution: 'jobs',
    })) {
      assert.equal(comparison(metric, history({ complete: false })).reason, 'Partial history');
      assert.equal(comparison(metric, history({ [count]: 4 })).reason, 'Need 5 samples per period');
      assert.equal(comparison(metric, history({ [metric]: null })).delta, undefined);
      assert.equal(comparison(metric, history({ [count]: 5 })).tone, 'steady');
    }
    const missingJobs = history({ pending: 2 });
    assert.equal(comparison('wait', missingJobs).reason, 'Job details pending');
    assert.equal(comparison('execution', missingJobs).reason, 'Job details pending');
    assert.equal(comparison('pass', missingJobs).tone, 'steady');
    assert.equal(comparison('duration', missingJobs).tone, 'steady');
  }
});

test('gaps break chart paths while measured zeros and isolated readings remain visible', () => {
  const series = [null, 25, 0, null, 50].map((wait) => ({ wait }));
  assert.deepEqual(segments(series, 'wait', 50), [
    [{ x: 30, y: 50 }, { x: 50, y: 100 }],
    [{ x: 90, y: 0 }],
  ]);
  assert.deepEqual(segments([{ pass: null }], 'pass', 100), []);
});

test('partial job comparisons stay neutral and are hidden above five percent missing', () => {
  const current = { ...summary, wait: 18 };
  const previous = { ...summary, runs: 20, pending: 1 };
  assert.deepEqual(comparison('wait', { current, previous }), { delta: 3, tone: 'estimate' });
  assert.equal(comparison('execution', { current, previous: { ...previous, runs: 19 } }).reason, 'Job details pending');
  assert.equal(comparison('pass', { current, previous }).tone, 'steady');
});
