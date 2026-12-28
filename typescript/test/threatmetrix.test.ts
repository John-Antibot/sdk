import { after, test } from 'node:test'
import assert from 'node:assert/strict'
import { JobError, ThreatMetrix, isDeclined } from '../src/index.ts'
import { closeAll, serve } from './server.ts'

after(closeAll)

test('solveSession submits, then polls until done', async () => {
  const srv = await serve((req) =>
    req.method === 'POST'
      ? { status: 202, body: { id: 'job_1', state: 'queued' } }
      : { body: { id: 'job_1', state: 'done', result: { sessionId: 's', cookies: { 'tmx.example.com': { thx_guid: 'g' } } } } },
  )
  const tm = new ThreatMetrix({ endpoint: srv.url, apiKey: 'key' })
  const got = await tm.solveSession({ pageUrl: 'https://example.com/login', proxy: 'u:p@8.8.8.8:80' })
  assert.equal(got.sessionId, 's')
  assert.equal(got.cookies['tmx.example.com']?.thx_guid, 'g')
  assert.equal(srv.seen[0]?.path, '/v1/threatmetrix/session')
  assert.deepEqual(srv.seen[0]?.body, { pageUrl: 'https://example.com/login', proxy: 'u:p@8.8.8.8:80' })
  assert.equal(srv.seen[1]?.query, '?wait=25')
})

test('a declined job is a JobError', async () => {
  const srv = await serve(() => ({ status: 202, body: { id: 'job_1', state: 'declined', error: 'no embed' } }))
  const tm = new ThreatMetrix({ endpoint: srv.url })
  await assert.rejects(tm.solveSession({ pageUrl: 'https://example.com/', proxy: 'p' }), (e) => e instanceof JobError && isDeclined(e))
})

test('profile sends the script only when the API asks for it', async () => {
  const srv = await serve((_, n) => (n === 1 ? { status: 422, body: { error: 'script_required' } } : { body: { context: 'next', done: true, requests: [] } }))
  const tm = new ThreatMetrix({ endpoint: srv.url })
  const out = await tm.profile({ script: 'SCRIPT', context: 'ctx', pageUrl: 'https://example.com/', scriptUrl: 'https://t.example.com/a.js', ip: '203.0.113.9', acceptLanguage: 'en-US' })
  assert.equal(out.done, true)
  assert.equal('script' in srv.seen[0]!.body, false)
  assert.equal(srv.seen[1]?.body.script, 'SCRIPT')
  assert.equal(srv.seen[1]?.body.context, 'ctx')
})
