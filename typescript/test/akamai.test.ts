import { after, test } from 'node:test'
import assert from 'node:assert/strict'
import { createHash } from 'node:crypto'
import { readFileSync } from 'node:fs'
import {
  Akamai,
  Kasada,
  ApiError,
  SecChallenge,
  isBadRequest,
  isInsufficientBalance,
  isScriptRequired,
  parsePixel,
  parsePixelScriptVar,
  parseSbsdScript,
  parseSecChallenge,
  parseSensorScript,
  scriptHash,
  type AkamaiSensorInput,
} from '../src/index.ts'
import { answerCount, powHit, powPayload } from '../src/sec-cpt.ts'
import { closeAll, keys, serve, type Reply } from './server.ts'

after(closeAll)

const vectors = JSON.parse(readFileSync(new URL('../../akamai/testdata/vectors.json', import.meta.url), 'utf8'))
const { chrome } = vectors

const ok = {
  body: { payload: '3;0;1;0;123;x;y', context: 'ctx2', headers: { 'sec-ch-ua-mobile': '?0' }, session: 'sess_1', userAgent: 'UA/1' },
}
const required: Reply = { status: 422, body: { error: 'script_required', session: 'sess_1' } }

const sensor: AkamaiSensorInput = {
  script: 'script body', pageUrl: 'https://www.example.com/', scriptUrl: 'https://www.example.com/a/b/c/d',
  ip: '203.0.113.1', acceptLanguage: 'en-US', abck: 'abck~-1~', bmsz: 'bmsz',
}

const stub = async (...replies: Reply[]) => serve((_, n) => replies[Math.min(n, replies.length) - 1])

test('a sensor sends the script and reads the result', async () => {
  const srv = await stub(ok)
  const out = await new Akamai({ noExitZone: true, endpoint: srv.url, apiKey: 'key', orgKey: 'org' }).generateSensor(sensor)
  assert.equal(srv.seen[0].path, '/v1/akamai/sensor')
  assert.equal(srv.seen[0].headers['x-api-key'], 'key')
  assert.equal(srv.seen[0].headers['x-org-key'], 'org')
  assert.deepEqual(keys(srv.seen[0].body), ['abck', 'acceptLanguage', 'bmsz', 'ip', 'pageUrl', 'script', 'scriptUrl'])
  assert.deepEqual(out, ok.body)
})

const named = (body: object) => keys(body).filter((k) => ['context', 'script', 'scriptHash'].includes(k))

test('how a chain names its script, and script_required', async () => {
  for (const [input, replies, want] of [
    [{ context: 'ctx' }, [ok], [['context']]],
    [{ context: 'ctx', scriptHash: 'hash' }, [ok], [['context']]],
    [{ scriptHash: 'hash' }, [ok], [['scriptHash']]],
    [{ context: 'ctx' }, [required, ok], [['context'], ['context', 'script']]],
    [{ scriptHash: 'hash' }, [required, ok], [['scriptHash'], ['script']]],
  ] as const) {
    const srv = await stub(...replies)
    await new Akamai({ noExitZone: true, endpoint: srv.url }).generateSensor({ ...sensor, ...input })
    assert.deepEqual(srv.seen.map((s) => named(s.body)), want, JSON.stringify(input))
  }
})

test('script_required is retried once, and only with a script to send', async () => {
  for (const [input, reply, calls] of [
    [{ script: '', context: 'ctx' }, required, 1],
    [{ context: 'ctx' }, required, 2],
    [{}, required, 1],
    [{ context: 'ctx' }, { status: 422, body: { error: 'something else' } }, 1],
  ] as const) {
    const srv = await stub(reply)
    const err = await new Akamai({ noExitZone: true, endpoint: srv.url }).generateSensor({ ...sensor, ...input }).catch((e) => e)
    assert.ok(err instanceof ApiError && err.status === 422)
    assert.equal(isScriptRequired(err), reply === required)
    assert.equal(srv.seen.length, calls, JSON.stringify(input))
  }
})

test('sbsd, telemetry and telemetry-params send their fields', async () => {
  const srv = await stub(ok)
  const akamai = new Akamai({ noExitZone: true, endpoint: srv.url })
  const page = { pageUrl: 'https://e/', scriptUrl: 'https://e/a' }
  const posting = { ip: '1.2.3.4', acceptLanguage: 'en' }
  await akamai.generateSbsd({ ...page, ...posting, script: 's', uuid: 'u', o: 'o~1', session: 'sess_1', pageHtml: '<html>', userAgent: 'UA' })
  await akamai.generateTelemetry({ ...page, ...posting, context: 'c', abck: 'a', bmsz: 'b', j: 'j', version: '3' })
  await akamai.telemetryParams({ ...page, scriptHash: 'h', userAgent: '' })
  assert.deepEqual(srv.seen.map((s) => [s.path, keys(s.body)]), [
    ['/v1/akamai/sbsd', ['acceptLanguage', 'ip', 'o', 'pageHtml', 'pageUrl', 'script', 'scriptUrl', 'session', 'userAgent', 'uuid']],
    ['/v1/akamai/telemetry', ['abck', 'acceptLanguage', 'bmsz', 'context', 'ip', 'j', 'pageUrl', 'scriptUrl', 'version']],
    ['/v1/akamai/telemetry-params', ['pageUrl', 'scriptHash', 'scriptUrl']],
  ])
})

test('pixel: a large script is gzipped, the result has a post URL', async () => {
  const srv = await stub({ body: { payload: 'ap=true', postUrl: 'https://e/akam/13/pixel_1', headers: {}, session: 's', userAgent: 'UA' } })
  const out = await new Akamai({ noExitZone: true, endpoint: srv.url }).generatePixel({
    script: 'x'.repeat(40 << 10), htmlVar: '1', scriptUrl: 'https://e/akam/13/1', pageUrl: 'https://e/', ip: '1.2.3.4', acceptLanguage: 'en',
  })
  assert.equal(out.postUrl, 'https://e/akam/13/pixel_1')
  assert.equal(srv.seen[0].path, '/v1/akamai/pixel')
  assert.equal(srv.seen[0].headers['content-encoding'], 'gzip')
  assert.deepEqual(keys(srv.seen[0].body), ['acceptLanguage', 'htmlVar', 'ip', 'pageUrl', 'script', 'scriptUrl'])
})

test('incomplete inputs are not sent, and refusals are told apart', async () => {
  const srv = await stub(ok)
  const akamai = new Akamai({ noExitZone: true, endpoint: srv.url })
  for (const gap of ['script', 'pageUrl', 'scriptUrl', 'ip', 'abck'] as const) {
    await assert.rejects(akamai.generateSensor({ ...sensor, [gap]: '' }), /akamai:/)
  }
  const none = {} as never
  for (const call of [akamai.generateSbsd(none), akamai.generateTelemetry(none), akamai.telemetryParams(none), akamai.generatePixel(none)]) {
    await assert.rejects(call, /akamai:/)
  }
  assert.equal(srv.seen.length, 0)
  for (const [status, check] of [[402, isInsufficientBalance], [400, isBadRequest]] as const) {
    const refusing = await stub({ status, body: { error: 'gateway: nope' } })
    const err = await new Akamai({ noExitZone: true, endpoint: refusing.url }).generateSensor(sensor).catch((e) => e)
    assert.ok(check(err), String(status))
  }
  await assert.rejects(new Akamai({ noExitZone: true, endpoint: (await stub({ body: {} })).url }).generateSensor(sensor), /without a payload/)
})

test('scriptHash is the SHA-256 of the bytes', () => {
  assert.equal(scriptHash('é☃'), createHash('sha256').update('é☃').digest('hex'))
})

/** Checks a payload the long way round, apart from the solver. */
function checkPayload(payload: string, c: SecChallenge, want: number) {
  assert.match(payload, new RegExp(`^\\{"token": "${c.token}", "answers": \\["0\\.[0-9a-f]{1,14}"(,"0\\.[0-9a-f]{1,14}")*\\]\\}$`))
  const { answers } = JSON.parse(payload)
  assert.equal(answers.length, want)
  const sec = chrome.cookie.split('~')[0]
  answers.forEach((a: string, i: number) => {
    const d = c.difficulty + i
    const digest = createHash('sha256').update(`${sec}${c.timestamp}${c.nonce}${d}${a}`).digest('hex')
    assert.equal(BigInt('0x' + digest) % BigInt(d), 0n, `answer ${i} ${a}`)
  })
}

test('the proof of work against the shared vectors', () => {
  const prefix = chrome.cookie.split('~')[0] + chrome.timestamp + chrome.nonce
  chrome.answers.forEach((a: string, i: number) => {
    const d = chrome.difficulty + i
    assert.ok(powHit(`${prefix}${d}${a}`, d), `the browser's answer ${a}`)
  })
  for (const h of vectors.hits) assert.equal(powHit(`${h.prefix}${h.d}${h.answer}`, h.d), h.hit, `${h.d} ${h.answer}`)
  assert.equal(powPayload(vectors.payload.token, vectors.payload.answers), vectors.payload.want)
  for (const b of vectors.bounds) {
    if (b.answers) assert.equal(answerCount(b.difficulty, b.count), b.answers)
    else assert.throws(() => answerCount(b.difficulty, b.count), /akamai:/, JSON.stringify(b))
  }
})

test('428 bodies in both forms become steps', async () => {
  for (const want of vectors.challenges) {
    const c = parseSecChallenge(want.body)
    assert.deepEqual([c.provider, c.token, c.difficulty, c.count], [want.provider, want.token, want.difficulty, want.count], want.name)
    const { payload, ...step } = await c.solve(chrome.cookie)
    assert.deepEqual(step, {
      provider: want.provider, postPath: want.postPath, verifyPath: want.verifyPath, brandingPath: want.brandingPath,
      waitSeconds: want.waitSeconds, sensors: want.sensors,
    }, want.name)
    if (want.answers) checkPayload(payload, c, want.answers)
    else assert.equal(payload, '')
  }
  for (const body of vectors.notChallenges) assert.throws(() => parseSecChallenge(body), /akamai:/, body)
})

test('a reply with a new token is another round', async () => {
  for (const round of vectors.rounds) {
    const next = parseSecChallenge(round.first).nextRound(round.reply)
    assert.equal(next !== undefined, round.next !== null, round.name)
    if (!next) continue
    const step = await next.solve(chrome.cookie)
    assert.deepEqual(
      [next.token, step.provider, step.postPath, step.waitSeconds],
      [round.next.token, round.next.provider, round.next.postPath, round.next.waitSeconds],
      round.name,
    )
    checkPayload(step.payload, next, round.next.answers)
  }
})

test('solve refuses bad input and ends with its signal', async () => {
  const c = parseSecChallenge(vectors.challenges[0].body)
  for (const cookie of vectors.badCookies) await assert.rejects(c.solve(cookie), /secCpt/)
  for (const bad of [{ token: '' }, { nonce: '' }, { timestamp: 0 }, { difficulty: 2 ** 40 }, { provider: '' }, { provider: 'x&y' }]) {
    await assert.rejects(new SecChallenge({ ...c, ...bad }).solve(chrome.cookie), /akamai:/, JSON.stringify(bad))
  }
  await assert.rejects(c.solve(chrome.cookie, { signal: AbortSignal.abort() }), { name: 'AbortError' })
  // aborted while it works: the event loop gets its turns
  const long = new SecChallenge({ ...c, difficulty: 90_000, count: 32 })
  await assert.rejects(long.solve(chrome.cookie, { signal: AbortSignal.timeout(20) }), { name: 'TimeoutError' })
})

test('page parsing against the shared vectors', () => {
  for (const p of vectors.pages) {
    assert.deepEqual(parseSensorScript(p.html, p.pageUrl) ?? null, p.sensor, p.name)
    assert.deepEqual(parseSbsdScript(p.html, p.pageUrl) ?? null, p.sbsd, p.name)
    assert.deepEqual(parsePixel(p.html, p.pageUrl) ?? null, p.pixel, p.name)
  }
  for (const p of vectors.pixelScripts) assert.equal(parsePixelScriptVar(p.script) ?? null, p.want, p.name)
})

test('a call without a timezone reports the zone of its ip', async () => {
  const asked: string[] = []
  const real = globalThis.fetch
  // By hand and not with t.mock, which Bun does not have.
  globalThis.fetch = (async (input: string | URL | Request, init?: RequestInit) => {
    const url = String(input)
    if (!url.startsWith('https://')) return real(input, init) // the mock API
    asked.push(url)
    const ip = url.match(/geo\/(.+)\.json$/)![1]
    return new Response(JSON.stringify({ ip, timezone: ip === '93.0.0.9' ? 'America/Los_Angeles' : 'Europe/London' }))
  }) as typeof fetch
  try {
    const srv = await stub(ok)
    const akamai = new Akamai({ endpoint: srv.url })
    const input = { ...sensor, ip: '93.0.0.9' }
    await akamai.generateSensor(input)
    await akamai.generateSensor({ ...input, timezone: 'Asia/Tokyo' })
    await new Akamai({ endpoint: srv.url, noExitZone: true }).generateSensor(input)
    await akamai.generatePixel({ script: 's', htmlVar: '1', scriptUrl: 'https://e/akam/13/1', pageUrl: 'https://e/', ip: '93.0.0.9', acceptLanguage: 'en' }).catch(() => {})
    await new Kasada({ endpoint: srv.url }).generatePayload({ script: 'ips', ipsLink: '/x', pageUrl: 'https://e/', ip: '93.0.0.9', acceptLanguage: 'en' }).catch(() => {})
    await akamai.telemetryParams({ script: 's', pageUrl: 'https://e/', scriptUrl: 'https://e/a' })
    // Kasada runs US zones only: a London exit sends none, and a given zone goes as it is.
    await new Kasada({ endpoint: srv.url }).generatePayload({ script: 'ips', ipsLink: '/x', pageUrl: 'https://e/', ip: '93.0.0.10', acceptLanguage: 'en' }).catch(() => {})
    await new Kasada({ endpoint: srv.url }).generatePayload({ script: 'ips', ipsLink: '/x', pageUrl: 'https://e/', ip: '93.0.0.10', acceptLanguage: 'en', timezone: 'America/Chicago' }).catch(() => {})
    assert.deepEqual(srv.seen.map((s) => s.body.timezone), [
      'America/Los_Angeles', 'Asia/Tokyo', undefined, 'America/Los_Angeles', 'America/Los_Angeles', undefined, undefined, 'America/Chicago',
    ])
    assert.deepEqual(asked, ['https://get.geojs.io/v1/ip/geo/93.0.0.9.json', 'https://get.geojs.io/v1/ip/geo/93.0.0.10.json']) // once per address
  } finally {
    globalThis.fetch = real
  }
})
