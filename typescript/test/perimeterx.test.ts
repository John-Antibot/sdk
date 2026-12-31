import { after, test } from 'node:test'
import assert from 'node:assert/strict'
import { ApiError, JobError, PerimeterX, isDeclined, isInsufficientBalance, type PerimeterXResult, type PerimeterXSensorInput } from '../src/index.ts'
import { closeAll, serve } from './server.ts'

after(closeAll)

const input: PerimeterXSensorInput = {
  pageUrl: 'https://shop.example.com/',
  proxy: 'http://user:pass@8.8.8.8:1080',
  scriptUrl: 'https://shop.example.com/px/PXAPP/init.js',
  userAgent: 'UA',
  session: 's1',
  cookies: { a: 'b' },
}

const result: PerimeterXResult = {
  task: 'sensor',
  cookies: { _px3: 'earned', _pxvid: 'v' },
  userAgent: 'UA',
  headers: { 'sec-ch-ua-mobile': '?0' },
  session: 's1',
}

test('solveSensor submits page and proxy, then polls to done', async () => {
  const srv = await serve((req) => (req.method === 'POST' ? { status: 202, body: { id: 'job_1', state: 'queued' } } : { body: { id: 'job_1', state: 'done', task: 'sensor', result } }))
  const px = new PerimeterX({ endpoint: srv.url, apiKey: 'key' })
  const got = await px.solveSensor(input)
  assert.deepEqual(got, result)
  assert.equal(srv.seen[0]?.method, 'POST')
  assert.equal(srv.seen[0]?.path, '/v1/perimeterx/sensor')
  assert.equal(srv.seen[0]?.headers['x-api-key'], 'key')
  assert.deepEqual(srv.seen[0]?.body, { pageUrl: input.pageUrl, proxy: input.proxy, scriptUrl: input.scriptUrl, userAgent: 'UA', session: 's1', cookies: { a: 'b' } })
  assert.equal(srv.seen[1]?.method, 'GET')
  assert.equal(srv.seen[1]?.path + srv.seen[1]?.query, '/v1/perimeterx/jobs/job_1?wait=25')
})

test('solveCaptcha uses its own route and waits through running', async () => {
  let n = 0
  const srv = await serve((req) => {
    if (req.method === 'POST') return { status: 202, body: { id: 'job_2', state: 'queued' } }
    n++
    return { body: n === 1 ? { id: 'job_2', state: 'running' } : { id: 'job_2', state: 'done', result: { ...result, task: 'captcha' } } }
  })
  const px = new PerimeterX({ endpoint: srv.url })
  const out = await px.solveCaptcha({ pageUrl: 'https://site/blocked', proxy: '8.8.8.8:1080', scriptUrl: 'https://site/captcha.js?u=1' })
  assert.equal(out.task, 'captcha')
  assert.equal(srv.seen[0]?.path, '/v1/perimeterx/captcha')
  assert.equal(srv.seen[0]?.body.scriptUrl, 'https://site/captcha.js?u=1')
})

test('failed and declined jobs throw JobError', async () => {
  let state = 'failed'
  const srv = await serve((req) =>
    req.method === 'POST'
      ? { status: 202, body: { id: 'job_3', state: 'queued' } }
      : { body: { id: 'job_3', state, error: 'the sensor chain ended without _px3' } },
  )
  const px = new PerimeterX({ endpoint: srv.url })
  await assert.rejects(px.solveSensor(input), (e) => e instanceof JobError && e.state === 'failed' && /_px3/.test(e.message))
  state = 'declined'
  await assert.rejects(px.solveSensor(input), (e) => isDeclined(e))
})

test('input is checked before any call', async () => {
  const srv = await serve()
  const px = new PerimeterX({ endpoint: srv.url })
  await assert.rejects(px.solveSensor({ pageUrl: 'https://site/', proxy: '' }), /needs pageUrl and a proxy/)
  await assert.rejects(px.solveCaptcha({ pageUrl: '', proxy: '8.8.8.8:1080' }), /needs pageUrl and a proxy/)
  assert.equal(srv.seen.length, 0)
})

test('API errors are ApiErrors with their status', async () => {
  const srv = await serve(() => ({ status: 402, body: { error: 'no balance' } }))
  const px = new PerimeterX({ endpoint: srv.url })
  await assert.rejects(px.solveSensor(input), (e) => e instanceof ApiError && e.status === 402 && e.message === 'no balance' && isInsufficientBalance(e))
})
