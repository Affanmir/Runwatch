import test from 'node:test';
import assert from 'node:assert/strict';
import { AccessError, loadDashboard, request, visiblePages } from '../src/data.ts';

const pages = [['overview'], ['metrics'], ['rules'], ['destinations']];

test('a viewer receives monitoring pages only, including on direct configuration links', async (t) => {
  const fetch = t.mock.method(globalThis, 'fetch', async () =>
    Response.json({ repos: ['example/demo'] }, { headers: { 'X-Runwatch-Role': 'viewer' } }),
  );
  const dashboard = await loadDashboard();
  assert.deepEqual(dashboard.repos, ['example/demo']);
  assert.deepEqual(visiblePages(pages, dashboard), [['overview'], ['metrics']]);
  assert.deepEqual(visiblePages(pages, undefined), [['overview'], ['metrics']]);
  assert.deepEqual(fetch.mock.calls.map((call) => call.arguments[0]), ['/api/dashboard?view=summary']);
});

test('administrators and existing password-based installations retain configuration access', async (t) => {
  for (const headers of [{ 'X-Runwatch-Role': 'admin' }, {}]) {
    const fetch = t.mock.method(globalThis, 'fetch', async () => Response.json({}, { headers }));
    const dashboard = await loadDashboard();
    assert.deepEqual(visiblePages(pages, dashboard), pages);
    fetch.mock.restore();
  }
});

test('unknown roles do not grant configuration access', async (t) => {
  t.mock.method(globalThis, 'fetch', async () =>
    Response.json({ canConfigure: true }, { headers: { 'X-Runwatch-Role': 'unknown' } }),
  );
  assert.deepEqual(visiblePages(pages, await loadDashboard()), [['overview'], ['metrics']]);
});

test('an expired sign-in offers manual recovery without following or retrying a redirect', async (t) => {
  for (const response of [
    new Response('', { status: 401 }),
    { type: 'opaqueredirect' },
    new Response('<html>Login page</html>', { headers: { 'Content-Type': 'text/html' } }),
  ]) {
    const fetch = t.mock.method(globalThis, 'fetch', async () => response);
    await assert.rejects(loadDashboard(), { name: AccessError.name, message: /reload.*sign in/i });
    assert.equal(fetch.mock.calls.length, 1);
    assert.equal(fetch.mock.calls[0].arguments[1].redirect, 'manual');
    fetch.mock.restore();
  }
});

test('access denied and server errors are distinct from an expired login', async (t) => {
  const fetch = t.mock.method(globalThis, 'fetch', async () => new Response('', { status: 403 }));
  await assert.rejects(request('/api/alerts'), /access denied/i);
  fetch.mock.mockImplementation(async () => Response.json({ error: 'Retry later' }, { status: 503 }));
  await assert.rejects(loadDashboard(), /Retry later/);
});

test('expired alert reads and writes report access loss without retrying', async (t) => {
  const fetch = t.mock.method(globalThis, 'fetch', async () => new Response('', { status: 401 }));
  for (const [url, method] of [
    ['/api/alerts', 'GET'],
    ['/api/rules', 'POST'],
    ['/api/destinations/1', 'DELETE'],
  ]) {
    await assert.rejects(request(url, method), AccessError);
  }
  assert.equal(fetch.mock.calls.length, 3);
});

test('changing the range can cancel a pending history request', async (t) => {
  const controller = new AbortController();
  const fetch = t.mock.method(globalThis, 'fetch', async () => Response.json({}));
  await request('/api/trends?hours=1', 'GET', undefined, controller.signal);
  const signal = fetch.mock.calls[0].arguments[1].signal;
  assert.equal(signal.aborted, false);
  controller.abort();
  assert.equal(signal.aborted, true);
});
