import { after, test } from 'node:test'
import assert from 'node:assert/strict'
import {
  Amazon,
  ApiError,
  isBadRequest,
  isChallengeUnsupported,
  isInsufficientBalance,
  isRateLimited,
  isScriptRequired,
  isScriptUnsupported,
  isSiteNotApproved,
  scriptHash,
  type AmazonMetadataInput,
  type AmazonWafInput,
} from '../src/index.ts'
import { closeAll, keys, serve, type Reply } from './server.ts'

after(closeAll)

const metadataReply = {
  body: { metadata1: 'ECdITeCs:abc', waitMs: 4120, session: 'acct-17', headers: { 'sec-ch-ua-mobile': '?0' } },
}
const wafReply = {
  body: { path: 'mp_verify', contentType: 'multipart/form-data; boundary=x', body: 'LS14DQo=', waitMs: 900, session: 'acct-17', headers: { dpr: '2' } },
}
const required: Reply = { status: 422, body: { error: 'script_required', session: 'acct-17' } }

const metadataInput: AmazonMetadataInput = { script: 'fwcim', pageUrl: 'https://www.example.com/ap/signin' }
const wafInput: AmazonWafInput = {
  pageUrl: 'https://www.example.com/', script: 'challenge', goku: { key: 'k', iv: 'i', context: 'c' },
  inputs: { challenge: { input: 'x', region: 'us-east-1' }, difficulty: 1 },
}

const stub = async (...replies: Reply[]) => serve((_, n) => replies[Math.min(n, replies.length) - 1])

test('metadata sends the page and reads the result', async () => {
  const srv = await stub(metadataReply)
  const out = await new Amazon({ endpoint: srv.url, apiKey: 'key', orgKey: 'org' }).metadata({
    session: 'acct-17', userAgent: 'UA', timezone: 'America/Los_Angeles', ip: '', pageUrl: 'https://www.example.com/ap/signin',
    referrer: 'https://www.example.com/', script: 'fwcim', scripts: { urls: ['https://m.example.com/a.js'], inlineHashes: [-314038750] },
    fields: [
      { id: 'ap_email_login', length: 16, checksum: '616DF5A1' },
      { id: 'ap_otp_code', type: 'tel', length: 6 },
      { id: 'auth-credential-autofill-hint', length: 0 },
    ],
    loadedAt: 1798257113880,
  })
  assert.equal(srv.seen[0].path, '/v1/amazon/metadata')
  assert.equal(srv.seen[0].headers['x-api-key'], 'key')
  assert.equal(srv.seen[0].headers['x-org-key'], 'org')
  assert.deepEqual(keys(srv.seen[0].body), ['fields', 'loadedAt', 'pageUrl', 'referrer', 'script', 'scripts', 'session', 'timezone', 'userAgent'])
  assert.deepEqual(srv.seen[0].body.fields, [
    { id: 'ap_email_login', length: 16, checksum: '616DF5A1' },
    { id: 'ap_otp_code', type: 'tel', length: 6 },
    { id: 'auth-credential-autofill-hint', length: 0 },
  ])
  assert.equal(srv.seen[0].body.loadedAt, 1798257113880)
  assert.deepEqual(out, metadataReply.body)
})

test('metadata sends empty lists when there is nothing', async () => {
  const srv = await stub(metadataReply)
  await new Amazon({ endpoint: srv.url }).metadata(metadataInput)
  assert.deepEqual(keys(srv.seen[0].body), ['fields', 'pageUrl', 'script', 'scripts'])
  assert.deepEqual(srv.seen[0].body.scripts, { urls: [], inlineHashes: [] })
  assert.deepEqual(srv.seen[0].body.fields, [])
})

test('waf sends the challenge and decodes the body to post', async () => {
  const srv = await stub(wafReply)
  const out = await new Amazon({ endpoint: srv.url }).waf(wafInput)
  assert.equal(srv.seen[0].path, '/v1/amazon/waf')
  assert.deepEqual(keys(srv.seen[0].body), ['goku', 'inputs', 'pageUrl', 'script'])
  assert.deepEqual(srv.seen[0].body.inputs, wafInput.inputs)
  assert.equal(new TextDecoder().decode(out.body), '--x\r\n')
  assert.equal(out.path, 'mp_verify')
  assert.equal(out.waitMs, 900)
  assert.deepEqual(out.headers, { dpr: '2' })
})

test('rxc sends the page and reads where to go', async () => {
  const reply = { body: { url: 'https://www.example.com/next?__rxc=a', waitMs: 300, session: 'acct-17' } }
  const srv = await stub(reply)
  const amazon = new Amazon({ endpoint: srv.url })
  const out = await amazon.rxc({ session: 'acct-17', userAgent: 'UA', pageUrl: 'https://www.example.com/nojavascript', script: 'rx' })
  assert.equal(srv.seen[0].path, '/v1/amazon/rxc')
  assert.deepEqual(keys(srv.seen[0].body), ['pageUrl', 'script', 'session', 'userAgent'])
  assert.deepEqual(out, reply.body)
  await assert.rejects(amazon.rxc({ pageUrl: '', script: 'rx' }))
  await assert.rejects(amazon.rxc({ pageUrl: 'https://e/' }))
  assert.equal(srv.seen.length, 1)
  // A page that runs the check itself sends its key and zone, and gets its cookie's value.
  const value = await stub({ body: { value: 'AAB', waitMs: 1200, session: 'acct-17' } })
  const cookie = await new Amazon({ endpoint: value.url }).rxc({
    session: 'acct-17', userAgent: 'UA', timezone: 'America/Los_Angeles', ip: '203.0.113.1',
    pageUrl: 'https://www.example.com/ax/claim', key: '9f3a01c2', script: 'rx',
  })
  assert.deepEqual(keys(value.seen[0].body), ['ip', 'key', 'pageUrl', 'script', 'session', 'timezone', 'userAgent'])
  assert.equal(value.seen[0].body.key, '9f3a01c2')
  assert.deepEqual(cookie, { value: 'AAB', waitMs: 1200, session: 'acct-17' })
  const changed = await stub({ status: 422, body: { error: 'script_unsupported' } })
  const err = await new Amazon({ endpoint: changed.url }).rxc({ pageUrl: 'https://e/', script: 'rx' }).catch((e) => e)
  assert.ok(isScriptUnsupported(err) && !isScriptRequired(err))
  const empty = await stub({ body: { waitMs: 1 } })
  await assert.rejects(new Amazon({ endpoint: empty.url }).rxc({ pageUrl: 'https://e/', script: 'rx' }), /without a url or a value/)
})

test('rxc with cmc keeps the request id and the cmc held to itself', async () => {
  const rid = 'ABCDEFGHIJ0123456789'
  const srv = await stub({ body: { value: 'AAB', cmc: btoa(`time1|${'\0'.repeat(20)}|rest`), waitMs: 4000, session: 's' } })
  const page = { key: '9f3a01c2', requestId: rid, pageType: 'Detail', openMs: 4000, previous: 'held' }
  const out = await new Amazon({ endpoint: srv.url }).rxc({ pageUrl: 'https://e/', script: 'rx', cmc: page })
  assert.deepEqual(srv.seen[0].body.cmc, { key: '9f3a01c2', pageType: 'Detail', openMs: 4000, had: true })
  assert.equal(out.cmc, btoa(`time1|${rid}|rest`))
  // The order list sets no rxc, and a page left at once keeps the cmc held.
  const list = await stub({ body: { noValue: true, waitMs: 900, session: 's' } })
  const amazon = new Amazon({ endpoint: list.url })
  const kept = await amazon.rxc({ pageUrl: 'https://e/', script: 'rx', cmc: { key: '9f3a01c2', requestId: rid, previous: 'held' } })
  assert.deepEqual([kept.cmc, kept.noValue, list.seen[0].body.cmc], ['held', true, { key: '9f3a01c2', had: true }])
  await assert.rejects(amazon.rxc({ pageUrl: 'https://e/', script: 'rx', cmc: { key: '9f3a01c2', requestId: 'short' } }), /ue_id/)
  assert.equal(list.seen.length, 1)
})

const named = (body: object) => keys(body).filter((k) => k === 'script' || k === 'scriptHash').join('+')

test('a script is sent once, and again when the API asks', async () => {
  const srv = await stub(metadataReply, metadataReply, required, metadataReply)
  const amazon = new Amazon({ endpoint: srv.url })
  for (let i = 0; i < 3; i++) await amazon.metadata(metadataInput)
  assert.deepEqual(srv.seen.map((s) => named(s.body)), ['script', 'scriptHash', 'scriptHash', 'script'])
  assert.equal(srv.seen[1].body.scriptHash, scriptHash('fwcim'))
})

test('script_required is retried once, and only with a script to send', async () => {
  for (const [input, replies, sent] of [
    [{ scriptHash: 'ab' }, [required, wafReply], ['scriptHash', 'script']],
    [{ script: undefined, scriptHash: 'ab' }, [required], ['scriptHash']],
    [{ scriptHash: 'ab' }, [required], ['scriptHash', 'script']],
    [{}, [required], ['script']],
  ] as const) {
    const srv = await stub(...replies)
    const err = await new Amazon({ endpoint: srv.url }).waf({ ...wafInput, ...input }).catch((e) => e)
    assert.equal(isScriptRequired(err), replies.length === 1, JSON.stringify(input))
    assert.deepEqual(srv.seen.map((s) => named(s.body)), sent, JSON.stringify(input))
  }
})

test('a large script is compressed', async () => {
  const srv = await stub(wafReply)
  await new Amazon({ endpoint: srv.url }).waf({ ...wafInput, script: 'x'.repeat(40 << 10) })
  assert.equal(srv.seen[0].headers['content-encoding'], 'gzip')
})

test('missing inputs are refused before the call', async () => {
  const srv = await stub(metadataReply)
  const amazon = new Amazon({ endpoint: srv.url })
  await assert.rejects(amazon.metadata({ script: 's' } as AmazonMetadataInput))
  await assert.rejects(amazon.metadata({ pageUrl: 'https://e/' }))
  for (const drop of [{ pageUrl: '' }, { script: '' }, { goku: { key: 'k', iv: 'i', context: '' } }, { inputs: undefined }]) {
    await assert.rejects(amazon.waf({ ...wafInput, ...drop } as AmazonWafInput))
  }
  assert.equal(srv.seen.length, 0)
})

test('refusals', async () => {
  for (const [status, is] of [[400, isBadRequest], [402, isInsufficientBalance], [403, isSiteNotApproved], [429, isRateLimited]] as const) {
    const srv = await stub({ status, body: { error: 'no' } })
    const err = await new Amazon({ endpoint: srv.url }).metadata(metadataInput).catch((e) => e)
    assert.ok(err instanceof ApiError && is(err) && err.message === 'no', `${status}`)
  }
  const unsupported = await stub({ status: 422, body: { error: 'challenge_unsupported' } })
  const err = await new Amazon({ endpoint: unsupported.url }).waf(wafInput).catch((e) => e)
  assert.ok(isChallengeUnsupported(err) && !isScriptRequired(err))
  const empty = await stub({ body: {} })
  await assert.rejects(new Amazon({ endpoint: empty.url }).metadata(metadataInput), /without metadata1/)
  await assert.rejects(new Amazon({ endpoint: empty.url }).waf(wafInput), /without a body/)
})
