import { after, test } from 'node:test'
import assert from 'node:assert/strict'
import { ApiError, PerimeterX, isScriptRequired, type PerimeterXRoundResult, type PerimeterXSensorInput } from '../src/index.ts'
import { closeAll, serve } from './server.ts'

after(closeAll)

const round: PerimeterXSensorInput = {
  script: 'SCRIPT',
  pageUrl: 'https://shop.example.com/',
  scriptUrl: 'https://shop.example.com/px/PXAPP/init.js',
  ip: '203.0.113.9',
  acceptLanguage: 'en-US',
}

const reply: PerimeterXRoundResult = {
  requests: [
    { id: 'r1', n: 1, role: 'collector', kind: 'xhr', method: 'POST', url: 'https://c.example.net/api/v2/collector', body: 'payload=A', atMs: 16, await: true },
  ],
  done: false,
  suspended: true,
  context: 'next',
  cookies: { _pxvid: 'v' },
  headers: { 'sec-ch-ua-mobile': '?0' },
  session: 's1',
  userAgent: 'UA',
  appId: 'PXAPP',
}

test('sensor sends the round to its path', async () => {
  const srv = await serve(() => ({ body: reply }))
  const px = new PerimeterX({ endpoint: srv.url, apiKey: 'key' })
  const got = await px.sensor(round)
  assert.deepEqual(got, reply)
  assert.equal(got.requests[0]?.await, true)
  assert.equal(srv.seen[0]?.method, 'POST')
  assert.equal(srv.seen[0]?.path, '/v1/perimeterx/sensor')
  assert.equal(srv.seen[0]?.headers['x-api-key'], 'key')
  assert.deepEqual(srv.seen[0]?.body, { script: 'SCRIPT', pageUrl: round.pageUrl, scriptUrl: round.scriptUrl, ip: round.ip, acceptLanguage: 'en-US' })
})

test('captcha sends the round to its own path, answers as given', async () => {
  const srv = await serve(() => ({ body: { ...reply, done: true } }))
  const px = new PerimeterX({ endpoint: srv.url })
  const answers = [
    { n: 0, status: 200, body: '{"do":null}', contentType: 'application/json' },
    { url: 'https://c.example.net/main.min.js', body: 'JS' },
  ]
  const out = await px.captcha({ ...round, context: 'ctx', uuid: 'u1', dwellMs: 15_000, answers })
  assert.equal(out.done, true)
  assert.equal(srv.seen[0]?.path, '/v1/perimeterx/captcha')
  assert.deepEqual(srv.seen[0]?.body.answers, answers)
  assert.equal(srv.seen[0]?.body.uuid, 'u1')
  assert.equal(srv.seen[0]?.body.dwellMs, 15_000)
})

test('the script is named by the context, else the hash, else the body', async () => {
  const srv = await serve(() => ({ body: reply }))
  const px = new PerimeterX({ endpoint: srv.url })
  await px.sensor({ ...round, scriptHash: 'H', context: 'ctx' })
  await px.sensor({ ...round, scriptHash: 'H' })
  await px.sensor(round)
  const named = srv.seen.map((s) => [s.body.context, s.body.scriptHash, s.body.script])
  assert.deepEqual(named, [['ctx', undefined, undefined], [undefined, 'H', undefined], [undefined, undefined, 'SCRIPT']])
})

test('the script is sent only when the API asks for it', async () => {
  for (const scriptHash of [undefined, 'HASH']) {
    const srv = await serve((_, n) => (n === 1 ? { status: 422, body: { error: 'script_required' } } : { body: reply }))
    const px = new PerimeterX({ endpoint: srv.url })
    const out = await px.sensor({ ...round, context: 'ctx', scriptHash })
    assert.equal(out.context, 'next')
    assert.equal(srv.seen.length, 2)
    assert.equal('script' in srv.seen[0]!.body, false)
    assert.equal(srv.seen[0]?.body.context, 'ctx')
    assert.equal(srv.seen[1]?.body.script, 'SCRIPT')
    assert.equal(srv.seen[1]?.body.context, 'ctx')
    assert.equal('scriptHash' in srv.seen[1]!.body, false)
  }
})

test('script_required is asked once', async () => {
  const srv = await serve(() => ({ status: 422, body: { error: 'script_required' } }))
  const px = new PerimeterX({ endpoint: srv.url })
  await assert.rejects(px.sensor(round), (e) => isScriptRequired(e)) // the body already went
  assert.equal(srv.seen.length, 1)
  await assert.rejects(px.captcha({ ...round, context: 'ctx' }), (e) => isScriptRequired(e))
  assert.equal(srv.seen.length, 3)
})

test('the reply needs a context', async () => {
  const srv = await serve(() => ({ body: { requests: [], done: true } }))
  const px = new PerimeterX({ endpoint: srv.url })
  await assert.rejects(px.sensor(round), /without a context/)
})

test('a round without its fields is refused before any call', async () => {
  const srv = await serve()
  const px = new PerimeterX({ endpoint: srv.url })
  const { script: _, ...noScript } = round
  await assert.rejects(px.sensor(noScript as PerimeterXSensorInput), /needs script, scriptHash or context/)
  for (const field of ['pageUrl', 'scriptUrl', 'ip', 'acceptLanguage'] as const) {
    await assert.rejects(px.captcha({ ...round, [field]: '' }), new RegExp(`needs pageUrl, scriptUrl, ip and acceptLanguage`))
  }
  assert.equal(srv.seen.length, 0)
})

test('API errors are ApiErrors with their status', async () => {
  const srv = await serve(() => ({ status: 403, body: { error: 'site not approved' } }))
  const px = new PerimeterX({ endpoint: srv.url })
  await assert.rejects(px.sensor(round), (e) => e instanceof ApiError && e.status === 403 && e.message === 'site not approved' && !isScriptRequired(e))
})
