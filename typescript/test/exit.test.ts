// The exit-zone lookup: resolved through the caller's own request function, once per exit, followed on rotation, optional.
import { after, test } from 'node:test'
import assert from 'node:assert/strict'
import {
  DataDome,
  EXIT_LOOKUP_TIMEOUT_MS,
  ExitCache,
  Session,
  lookupExit,
  publicAddress,
  usableZone,
  type ExitGetter,
  type GetReply,
  type SessionOptions,
} from '../src/index.ts'
import { sharedExitCache } from '../src/exit.ts'
import { Transport } from '../src/http.ts'
import { closeAll, serve } from './server.ts'

after(closeAll)

const OWN_WHO = 'https://ipwho.is/'
const OWN_GEO = 'https://get.geojs.io/v1/ip/geo.json'
const OWN_INFO = 'https://ipinfo.io/json'

const who = (ip: string, zone: string) => JSON.stringify({ ip, success: true, timezone: { id: zone } })
const plain = (ip: string, zone: string) => JSON.stringify({ ip, timezone: zone })

/** A fake network behind a request function: each URL answers what the test says; every request is kept. */
class Net {
  answers = new Map<string, string | GetReply | Error>()
  asked: string[] = []
  signals: AbortSignal[] = []
  hang = new Set<string>()
  constructor(init: Record<string, string | GetReply | Error> = {}) {
    for (const [k, v] of Object.entries(init)) this.answers.set(k, v)
  }
  get: ExitGetter = async (url, signal) => {
    this.asked.push(url)
    this.signals.push(signal)
    if (this.hang.has(url)) return new Promise<GetReply>(() => {}) // never answers, whatever the signal
    const a = this.answers.get(url)
    if (a instanceof Error) throw a
    if (a === undefined) return { status: 500, body: 'down' }
    return typeof a === 'string' ? { status: 200, body: a } : a
  }
}

async function tagsWire(session: ReturnType<DataDome['session']>, srv: Awaited<ReturnType<typeof serve>>) {
  await session.generateTags({ event: 'ch', cookie: 'c', siteKey: 'k', referer: 'https://www.seatgeek.com/' })
  return srv.seen[srv.seen.length - 1].body as Record<string, unknown>
}

// The memory of placed addresses is one per process; each test gets a cache of its own (the same one for the sessions of one test).
const service = async (exits = new ExitCache()) => {
  const srv = await serve(() => ({ body: { payload: 'jspl=x', session: 's1', userAgent: 'UA' } }))
  const http = new Transport('datadome', { endpoint: srv.url + '/', apiKey: 'key' }, 60_000)
  return { srv, exits, client: { session: (options: SessionOptions = {}) => new Session(http, options, {}, exits) } }
}

test('one request gives the address and the zone', async () => {
  const { srv, client } = await service()
  const net = new Net({ [OWN_GEO]: plain('81.2.69.142', 'Europe/London') })
  const session = client.session()
  let w = await tagsWire(session, srv)
  assert.equal(w.timezone, undefined)
  assert.equal(w.ip, undefined)
  await session.resolveExit(net.get, 't1')
  w = await tagsWire(session, srv)
  assert.deepEqual([w.timezone, w.ip], ['Europe/London', '81.2.69.142'])
  await session.resolveExit(net.get, 't1')
  assert.deepEqual(net.asked, [OWN_GEO]) // once per exit
})

test('the services are asked in order and a failure falls through', async () => {
  const { srv, client } = await service()
  const net = new Net({ [OWN_WHO]: JSON.stringify({ success: false }), [OWN_GEO]: new Error('reset'), [OWN_INFO]: plain('81.2.69.142', 'Europe/London') })
  const session = client.session()
  await session.resolveExit(net.get)
  assert.deepEqual(net.asked, [OWN_GEO, OWN_WHO, OWN_INFO])
  assert.equal((await tagsWire(session, srv)).timezone, 'Europe/London')
})

test('an explicit timezone wins and nothing is looked up', async () => {
  const { srv, client } = await service()
  const net = new Net({ [OWN_GEO]: plain('81.2.69.142', 'Europe/London') })
  const session = client.session({ timezone: 'Asia/Tokyo', ip: '81.2.69.142' })
  await session.resolveExit(net.get, 't1')
  const w = await tagsWire(session, srv)
  assert.deepEqual(net.asked, [])
  assert.deepEqual([w.timezone, w.ip], ['Asia/Tokyo', '81.2.69.142']) // the service skips its own lookup
})

test('the session ip is looked up by address and cached per address', async () => {
  const { srv, client } = await service()
  const net = new Net({ 'https://get.geojs.io/v1/ip/geo/81.2.69.142.json': plain('81.2.69.142', 'Europe/London') })
  const a = client.session({ ip: '81.2.69.142' })
  await a.resolveExit(net.get, 'ta')
  assert.deepEqual(net.asked, ['https://get.geojs.io/v1/ip/geo/81.2.69.142.json'])
  assert.equal((await tagsWire(a, srv)).timezone, 'Europe/London')
  const b = client.session({ ip: '81.2.69.142' })
  await b.resolveExit(net.get, 'tb')
  assert.equal(net.asked.length, 1) // per-address cache
  assert.equal((await tagsWire(b, srv)).timezone, 'Europe/London')
})

test('the zone follows the address', async () => {
  const { srv, client } = await service()
  const net = new Net({ 'https://get.geojs.io/v1/ip/geo/81.2.69.142.json': plain('81.2.69.142', 'Europe/London'), 'https://get.geojs.io/v1/ip/geo/87.2.3.4.json': plain('87.2.3.4', 'America/New_York') })
  const session = client.session({ ip: '81.2.69.142' })
  await session.resolveExit(net.get)
  assert.equal((await tagsWire(session, srv)).timezone, 'Europe/London')
  session.ip = '87.2.3.4' // moved, not resolved yet: the old zone is not sent for the new address
  let w = await tagsWire(session, srv)
  assert.equal(w.timezone, undefined)
  assert.equal(w.ip, '87.2.3.4')
  await session.resolveExit(net.get)
  w = await tagsWire(session, srv)
  assert.deepEqual([w.timezone, w.ip], ['America/New_York', '87.2.3.4'])
  session.ip = '9.9.9.9' // an address no service places: no zone, and the address goes for the service to place
  await session.resolveExit(net.get)
  w = await tagsWire(session, srv)
  assert.deepEqual([w.timezone, w.ip], [undefined, '9.9.9.9'])
})

test('exitChanged and a new key ask again, and a failure keeps no old zone', async () => {
  const { srv, client } = await service()
  const net = new Net({ [OWN_GEO]: plain('81.2.69.142', 'Europe/London') })
  const session = client.session()
  await session.resolveExit(net.get, 't1')
  net.answers.set(OWN_GEO, plain('87.2.3.4', 'America/New_York'))
  await session.resolveExit(net.get, 't2') // another transport
  assert.equal(net.asked.length, 2)
  let w = await tagsWire(session, srv)
  assert.deepEqual([w.timezone, w.ip], ['America/New_York', '87.2.3.4'])
  session.exitChanged()
  w = await tagsWire(session, srv)
  assert.deepEqual([w.timezone, w.ip], [undefined, undefined])
  net.answers.clear()
  await session.resolveExit(net.get, 't2')
  assert.equal(net.asked.length, 5) // the three services
  w = await tagsWire(session, srv)
  assert.deepEqual([w.timezone, w.ip], [undefined, undefined]) // not New York
  await session.resolveExit(net.get, 't2')
  assert.equal(net.asked.length, 5) // a failed exit is not asked again on every call
})

for (const ip of ['10.1.2.3', '127.0.0.1', '::1', 'fe80::2', '100.64.9.9', '224.0.0.1', '0.0.0.0', '240.0.0.1', 'garbage']) {
  test(`${ip} is neither looked up nor sent`, async () => {
    const { srv, client } = await service()
    const net = new Net()
    const session = client.session({ ip })
    await session.resolveExit(net.get)
    const w = await tagsWire(session, srv)
    assert.deepEqual(net.asked, [])
    assert.equal(w.ip, undefined)
    assert.equal(w.timezone, undefined)
  })
}

test('the lookup refuses what it cannot trust', async () => {
  // an answer about another address, a zone no tz database knows, and an own-address answer without a public address
  let net = new Net({
    'https://ipwho.is/81.2.69.142': who('8.8.8.8', 'America/Chicago'),
    'https://get.geojs.io/v1/ip/geo/81.2.69.142.json': plain('81.2.69.142', 'Mars/Olympus'),
    'https://ipinfo.io/81.2.69.142/json': plain('81.2.69.142', ''),
  })
  assert.deepEqual(await lookupExit(net.get, '81.2.69.142'), { ip: '81.2.69.142', zone: '' })
  net = new Net({ [OWN_WHO]: who('10.0.0.1', 'Europe/London'), [OWN_GEO]: plain('127.0.0.1', 'Europe/London'), [OWN_INFO]: plain('', 'Europe/London') })
  assert.deepEqual(await lookupExit(net.get), { ip: '', zone: '' })
  net = new Net({ [OWN_WHO]: who('81.2.69.142', 'Mars/Olympus'), [OWN_GEO]: plain('81.2.69.142', '') })
  assert.deepEqual(await lookupExit(net.get), { ip: '81.2.69.142', zone: '' }) // the address is learned on the way
  net = new Net({ [OWN_WHO]: 'not json', [OWN_GEO]: '[1,2]', [OWN_INFO]: { status: 200, body: new TextEncoder().encode(plain('81.2.69.142', 'Europe/Paris')) } })
  assert.deepEqual(await lookupExit(net.get), { ip: '81.2.69.142', zone: 'Europe/Paris' }) // byte bodies are fine
})

test('each service gets its timeout, even when its request function ignores the signal', async () => {
  assert.equal(EXIT_LOOKUP_TIMEOUT_MS, 3000) // the default bound of each service
  const net = new Net({ [OWN_INFO]: plain('81.2.69.142', 'Europe/London') })
  net.hang = new Set([OWN_WHO, OWN_GEO])
  const start = Date.now()
  const out = await lookupExit(net.get, '', undefined, 100)
  assert.deepEqual(out, { ip: '81.2.69.142', zone: 'Europe/London' })
  const took = Date.now() - start
  assert.ok(took >= 190 && took < 2000, `took ${took} ms`) // two hung services cost two timeouts
  assert.equal(net.signals.filter((s) => s.aborted).length, 2) // the hung requests were told to stop
})

test('a caller signal ends the whole lookup', async () => {
  const net = new Net()
  net.hang = new Set([OWN_GEO, OWN_WHO, OWN_INFO])
  const ctl = new AbortController()
  const done = lookupExit(net.get, '', ctl.signal)
  setTimeout(() => ctl.abort(), 20)
  assert.deepEqual(await done, { ip: '', zone: '' })
  assert.equal(net.asked.length, 1)
})

test('addresses and zones', () => {
  assert.equal(publicAddress('81.2.69.142'), '81.2.69.142')
  assert.equal(publicAddress(' ::ffff:81.2.69.142 '), '81.2.69.142')
  assert.equal(publicAddress('[2001:4860:4860:0:0:0:0:8888]'), '2001:4860:4860::8888')
  assert.equal(publicAddress('2001:4860:4860::8888'), '2001:4860:4860::8888')
  assert.equal(publicAddress('::ffff:10.0.0.1'), undefined)
  for (const bad of ['fe80::1%en0', '', 'fc00::1', 'ff02::1', '::', '172.16.0.1', '172.32.0.1x', '1.2.3', '256.1.1.1', '1::2::3', 'example.com']) {
    if (bad === '172.32.0.1x') assert.equal(publicAddress(bad), undefined)
    else assert.equal(publicAddress(bad), undefined, bad)
  }
  assert.equal(publicAddress('172.32.0.1'), '172.32.0.1')
  assert.ok(usableZone('Europe/London') && usableZone('America/Argentina/Buenos_Aires') && usableZone('UTC'))
  assert.ok(!usableZone('') && !usableZone('Local') && !usableZone('Mars/Olympus') && !usableZone('+01:00') && !usableZone('../etc/passwd') && !usableZone('Europe/' + 'L'.repeat(100)))
})

// ---- the memory of placed addresses is one per process

test('clients and transports share one memory and the address is the key', async () => {
  const srv = await serve(() => ({ body: { payload: 'jspl=x', session: 's1', userAgent: 'UA' } }))
  const net = new Net({ 'https://get.geojs.io/v1/ip/geo/93.184.216.34.json': plain('93.184.216.34', 'America/New_York') })
  const zones: unknown[] = []
  for (const [i, ip] of ['93.184.216.34', ' ::ffff:93.184.216.34 ', '93.184.216.34'].entries()) {
    const client = new DataDome({ endpoint: srv.url + '/', apiKey: 'key' }) // a new client each time, another transport key each time
    const session = client.session({ ip })
    await session.resolveExit(net.get, `proxy-${i}`)
    zones.push((await tagsWire(session, srv)).timezone)
  }
  assert.deepEqual(zones, ['America/New_York', 'America/New_York', 'America/New_York'])
  assert.deepEqual(net.asked, ['https://get.geojs.io/v1/ip/geo/93.184.216.34.json']) // one request for one address
  assert.equal(sharedExitCache.get('93.184.216.34'), 'America/New_York') // in the one memory of the process
})

test('the address found by asking the exit is kept for later sessions', async () => {
  const { srv, client } = await service()
  const net = new Net({ [OWN_GEO]: plain('81.2.69.142', 'Europe/London') })
  await client.session().resolveExit(net.get, 't1')
  await client.session().resolveExit(net.get, 't2')
  assert.deepEqual(net.asked, [OWN_GEO, OWN_GEO]) // the address is unknown until the exit says it: one request per session
  const c = client.session({ ip: '81.2.69.142' })
  await c.resolveExit(net.get, 't3')
  assert.equal(net.asked.length, 2) // a session that knows the address asks nothing
  const w = await tagsWire(c, srv)
  assert.deepEqual([w.timezone, w.ip], ['Europe/London', '81.2.69.142'])
})

test('a discovery without a zone keeps the zone found before', async () => {
  const { srv, client } = await service()
  await client.session({ ip: '81.2.69.142' }).resolveExit(new Net({ 'https://get.geojs.io/v1/ip/geo/81.2.69.142.json': plain('81.2.69.142', 'Europe/London') }).get)
  const blind = new Net({ [OWN_GEO]: plain('81.2.69.142', 'Mars/Olympus') })
  const s = client.session()
  await s.resolveExit(blind.get)
  const w = await tagsWire(s, srv)
  assert.deepEqual([w.timezone, w.ip], ['Europe/London', '81.2.69.142'])
})

test('exitChanged does not clear the memory', async () => {
  const { srv, client } = await service()
  const net = new Net({ 'https://get.geojs.io/v1/ip/geo/81.2.69.142.json': plain('81.2.69.142', 'Europe/London') })
  const session = client.session({ ip: '81.2.69.142' })
  await session.resolveExit(net.get)
  session.exitChanged()
  assert.equal((await tagsWire(session, srv)).timezone, undefined) // the session forgot its exit
  await session.resolveExit(net.get)
  assert.equal(net.asked.length, 1) // the memory did not
  assert.equal((await tagsWire(session, srv)).timezone, 'Europe/London')
})

test('service errors are a miss kept five minutes and nothing escapes', async () => {
  let now = 1_700_000_000_000
  const { srv, client } = await service(new ExitCache(4096, () => now))
  const net = new Net({
    'https://ipwho.is/81.2.69.142': new Error('reset'),
    'https://get.geojs.io/v1/ip/geo/81.2.69.142.json': new Error('timeout'),
    'https://ipinfo.io/81.2.69.142/json': new Error('refused'),
  })
  for (let i = 0; i < 3; i++) {
    const s = client.session({ ip: '81.2.69.142' })
    await s.resolveExit(net.get)
    const w = await tagsWire(s, srv)
    assert.deepEqual([w.timezone, w.ip], [undefined, '81.2.69.142'])
  }
  assert.equal(net.asked.length, 3) // three services, once for three sessions
  now += 301_000
  net.answers.clear()
  net.answers.set('https://get.geojs.io/v1/ip/geo/81.2.69.142.json', plain('81.2.69.142', 'Europe/London'))
  const s = client.session({ ip: '81.2.69.142' })
  await s.resolveExit(net.get)
  assert.equal((await tagsWire(s, srv)).timezone, 'Europe/London')
})

test('an explicit timezone never touches the memory', async () => {
  const { srv, client, exits } = await service()
  const net = new Net({ [OWN_GEO]: plain('81.2.69.142', 'Europe/London') })
  const session = client.session({ timezone: 'Asia/Tokyo', ip: '81.2.69.142' })
  await session.resolveExit(net.get)
  assert.deepEqual(net.asked, [])
  assert.equal(exits.size, 0)
  assert.equal((await tagsWire(session, srv)).timezone, 'Asia/Tokyo')
})

test('fifty sessions of one address make one request', async () => {
  const { srv, client } = await service()
  let release!: () => void
  const gate = new Promise<void>((r) => (release = r))
  const asked: string[] = []
  const get: ExitGetter = async (url) => {
    asked.push(url)
    await gate
    return { status: 200, body: plain('81.2.69.142', 'Europe/London') }
  }
  const sessions = Array.from({ length: 50 }, () => client.session({ ip: '81.2.69.142' }))
  const all = Promise.all(sessions.map((s) => s.resolveExit(get)))
  await new Promise((r) => setTimeout(r, 20))
  release()
  await all
  assert.equal(asked.length, 1)
  for (const s of sessions) assert.equal((await tagsWire(s, srv)).timezone, 'Europe/London')
})

test('a lookup that ends because the signal aborted is kept nowhere', async () => {
  const { srv, client, exits } = await service()
  const ctl = new AbortController()
  const dying: ExitGetter = async (_url, signal) => {
    ctl.abort()
    await new Promise((_, reject) => signal.addEventListener('abort', () => reject(new Error('aborted'))))
    return { status: 500, body: '' }
  }
  const s = client.session({ ip: '81.2.69.142' })
  await s.resolveExit(dying, undefined, ctl.signal)
  assert.equal(exits.size, 0)
  assert.equal((await tagsWire(s, srv)).timezone, undefined)
  const net = new Net({ 'https://get.geojs.io/v1/ip/geo/81.2.69.142.json': plain('81.2.69.142', 'Europe/London') })
  await s.resolveExit(net.get) // the session was not marked resolved: the next call asks again
  assert.equal(net.asked.length, 1)
  assert.equal((await tagsWire(s, srv)).timezone, 'Europe/London')

  // asking the exit itself, aborted after the answer arrived, keeps nothing either
  const late = new AbortController()
  const arriving: ExitGetter = async () => {
    queueMicrotask(() => late.abort())
    return { status: 200, body: who('87.2.3.4', 'America/New_York') }
  }
  const d = client.session()
  await d.resolveExit(arriving, undefined, late.signal)
  assert.equal(exits.get('87.2.3.4'), undefined)
  assert.equal((await tagsWire(d, srv)).timezone, undefined)
})
