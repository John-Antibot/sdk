// The process-wide memory of placed addresses: bounded, expiring, single flight, abort-aware.
import { test } from 'node:test'
import assert from 'node:assert/strict'
import { ExitCache } from '../src/index.ts'

const addr = (n: number) => `${1 + ((n >>> 24) & 0x7f)}.${(n >>> 16) & 255}.${(n >>> 8) & 255}.${n & 255}`
const fresh = (zone: string) => Buffer.from(zone).toString() // a new string, as a JSON decoder gives
const sleep = (ms: number) => new Promise<void>((r) => setTimeout(r, ms))

class Clock {
  t = 1_700_000_000_000
  now = () => this.t
  advance(ms: number) {
    this.t += ms
  }
}

const DAY = 24 * 3600 * 1000
const FIVE_MIN = 5 * 60 * 1000

/** An `ask` that counts its calls. */
const counted = (zone: string) => {
  const f = Object.assign(async () => (f.calls++, zone), { calls: 0 })
  return f
}

/**
 * A function that frees what can be freed and reports the live heap in bytes, or undefined where the runtime does not let a test
 * ask (node needs its collector exposed; Bun's `process.memoryUsage()` lags behind, so its own heap statistics are read).
 */
async function heapMeter(): Promise<(() => Promise<number>) | undefined> {
  const bun = (globalThis as { Bun?: { gc(sync: boolean): void } }).Bun
  if (bun) {
    const spec = 'bun:jsc'
    const jsc = (await import(spec)) as { heapStats(): { heapSize: number } }
    return async () => (await sleep(30), bun.gc(true), bun.gc(true), jsc.heapStats().heapSize)
  }
  try {
    const v8 = await import('node:v8')
    const vm = await import('node:vm')
    v8.setFlagsFromString('--expose_gc')
    const gc = vm.runInNewContext('gc') as () => void
    return async () => (await sleep(30), gc(), gc(), process.memoryUsage().heapUsed)
  } catch {
    return undefined
  }
}

test('answers come from memory and expire', async () => {
  const clock = new Clock()
  const cache = new ExitCache(64, clock.now)
  const a = addr(1)
  const b = addr(2)
  const london = counted('Europe/London')
  assert.equal(await cache.lookup(a, london), 'Europe/London')
  assert.equal(await cache.lookup(a, counted('never')), 'Europe/London')
  assert.equal(london.calls, 1)
  // "no service could place it" is kept, but only five minutes
  const miss = counted('')
  assert.equal(await cache.lookup(b, miss), '')
  assert.equal(await cache.lookup(b, miss), '')
  assert.equal(miss.calls, 1)
  clock.advance(FIVE_MIN - 1000)
  await cache.lookup(b, miss)
  assert.equal(miss.calls, 1)
  clock.advance(2000)
  assert.equal(await cache.lookup(b, counted('Asia/Tokyo')), 'Asia/Tokyo')
  // a found zone lasts a day, not an hour
  clock.advance(3600 * 1000)
  assert.equal(await cache.lookup(a, counted('never')), 'Europe/London')
  clock.advance(DAY - 3600 * 1000 - 600 * 1000)
  assert.equal(await cache.lookup(a, counted('never')), 'Europe/London')
  clock.advance(900 * 1000)
  assert.equal(await cache.lookup(a, counted('Europe/Dublin')), 'Europe/Dublin')
})

test('expired entries are dropped in both generations', async () => {
  const clock = new Clock()
  const cache = new ExitCache(4, clock.now) // two generations of 2
  for (let n = 0; n < 3; n++) await cache.lookup(addr(n), counted('Europe/Rome')) // the third rotates: 0 and 1 are old, 2 is current
  clock.advance(DAY + 1000)
  const ask = counted('Europe/Rome')
  for (let n = 0; n < 3; n++) await cache.lookup(addr(n), ask)
  assert.equal(ask.calls, 3)
  assert.ok(cache.size <= 4)
})

test('a full cache stays within its capacity, in entries and in bytes, whatever passes through', async () => {
  const cache = new ExitCache()
  const zones = ['America/New_York', 'Europe/London', 'Asia/Tokyo', 'America/Chicago']
  const run = async (from: number, n: number) => {
    for (let i = from; i < from + n; i++) await cache.lookup(addr(i), async () => fresh(zones[i % 4]))
  }
  const heap = await heapMeter()
  const empty = (await heap?.()) ?? 0
  await run(0, 20_000)
  const warm = (await heap?.()) ?? 0
  await run(20_000, 200_000) // 220,000 distinct addresses in all
  const after = (await heap?.()) ?? 0
  console.log(`a cache of ${cache.size} addresses: heap +${Math.round((after - empty) / 1024)} KB since the start (JIT and feedback included), ${Math.round((after - warm) / 1024)} KB over the last 200000 addresses (heap measured: ${!!heap})`)
  assert.ok(cache.size <= 4096, `${cache.size} addresses kept`)
  if (heap) {
    // the heap of a running JS engine moves with its JIT and feedback; an unbounded cache would hold 200000 more entries (tens of MB)
    assert.ok(after - warm < 4 * 1024 * 1024, `the heap grew by ${after - warm} bytes over 200000 more addresses`)
    assert.ok(after - empty < 8 * 1024 * 1024, `a full cache retains ${after - empty} bytes`)
  }
})

test('what is used stays and what is not falls out', async () => {
  const cache = new ExitCache(8) // two generations of 4
  const asked = new Map<number, number>()
  const look = (n: number) =>
    cache.lookup(addr(n), async () => {
      asked.set(n, (asked.get(n) ?? 0) + 1)
      return 'Europe/Paris'
    })
  await look(100)
  for (let n = 0; n < 40; n++) {
    await look(n) // many rotations; 100 is used all along
    await look(100)
  }
  assert.equal(asked.get(100), 1)
  await look(0) // long gone
  assert.equal(asked.get(0), 2)
  assert.ok(cache.size <= 8)
})

test('a miss never erases a fresh zone and a stale one is replaced', () => {
  const clock = new Clock()
  const cache = new ExitCache(64, clock.now)
  const a = addr(11)
  assert.equal(cache.learn(a, 'Europe/Paris'), 'Europe/Paris')
  assert.equal(cache.get(a), 'Europe/Paris')
  assert.equal(cache.learn(a, ''), 'Europe/Paris') // the services failing now do not erase what was found
  clock.advance(DAY + 1000)
  assert.equal(cache.learn(a, ''), '')
  // an aborted caller keeps nothing
  const ctl = new AbortController()
  ctl.abort()
  assert.equal(cache.learn(addr(12), 'Asia/Tokyo', ctl.signal), 'Asia/Tokyo')
  assert.equal(cache.get(addr(12)), undefined)
})

test('a hit is a map read: it asks nothing, starts no flight and holds nothing', async () => {
  const cache = new ExitCache(64)
  await cache.lookup(addr(5), counted('Europe/Rome'))
  const never = counted('unused')
  const first = cache.get(addr(5))
  for (let i = 0; i < 100_000; i++) assert.equal(cache.get(addr(5)), first)
  await cache.lookup(addr(5), never)
  assert.equal(never.calls, 0)
  assert.equal(cache.size, 1)
})

test('the zone name is held once, however many addresses point at it', async () => {
  const cache = new ExitCache(64)
  await cache.lookup(addr(1), async () => fresh('Europe/Berlin'))
  await cache.lookup(addr(2), async () => fresh('Europe/Berlin'))
  assert.equal(cache.get(addr(1)), cache.get(addr(2)))
  // the table of names cannot grow past its limit, whatever is fed to it: 3000 distinct names leave the cache working
  for (let n = 0; n < 3000; n++) await cache.lookup(addr(n + 10), async () => `Zone/${n}`)
  assert.ok(cache.size <= 64)
})

test('sixty concurrent callers of one address make one request', async () => {
  const cache = new ExitCache(64)
  let release!: () => void
  const gate = new Promise<void>((r) => (release = r))
  let calls = 0
  const ask = async () => {
    calls++
    await gate
    return 'Australia/Sydney'
  }
  const all = Promise.all(Array.from({ length: 60 }, () => cache.lookup(addr(7), ask)))
  await sleep(20)
  release()
  assert.deepEqual(await all, Array(60).fill('Australia/Sydney'))
  assert.equal(calls, 1)
  // the flight is gone: the answer is in memory and a new address starts a new flight
  assert.equal(cache.get(addr(7)), 'Australia/Sydney')
})

test('a leader whose signal aborted keeps nothing, and a waiter asks for itself', async () => {
  const cache = new ExitCache(64)
  const ctl = new AbortController()
  let release!: () => void
  const gate = new Promise<void>((r) => (release = r))
  const leader = cache.lookup(
    addr(9),
    async () => {
      await gate
      return 'Europe/Oslo'
    },
    ctl.signal,
  )
  await sleep(10)
  const own = counted('America/Denver')
  const waiter = cache.lookup(addr(9), own)
  await sleep(10)
  ctl.abort()
  release()
  assert.equal(await leader, '')
  assert.equal(await waiter, 'America/Denver')
  assert.equal(own.calls, 1)
  assert.equal(cache.get(addr(9)), 'America/Denver') // the waiter's real answer is what stays
})

test('a cancelled lookup alone leaves nothing behind', async () => {
  const cache = new ExitCache(64)
  const ctl = new AbortController()
  const answer = await cache.lookup(
    addr(4),
    async () => {
      ctl.abort()
      return 'Asia/Seoul'
    },
    ctl.signal,
  )
  assert.equal(answer, '')
  assert.equal(cache.size, 0)
  const again = counted('Asia/Seoul')
  await cache.lookup(addr(4), again)
  assert.equal(again.calls, 1) // the aborted answer was not remembered, and no flight is stuck
})

test('a waiter leaves when its own signal aborts, and the request goes on', async () => {
  const cache = new ExitCache(64)
  let release!: () => void
  const gate = new Promise<void>((r) => (release = r))
  const leader = cache.lookup(addr(6), async () => (await gate, 'Asia/Tokyo'))
  await sleep(10)
  const ctl = new AbortController()
  const never = counted('never')
  const waiter = cache.lookup(addr(6), never, ctl.signal)
  setTimeout(() => ctl.abort(), 20)
  assert.equal(await waiter, '')
  assert.equal(never.calls, 0)
  release()
  assert.equal(await leader, 'Asia/Tokyo')
  assert.equal(cache.get(addr(6)), 'Asia/Tokyo')
  // already aborted at the start: a hit still answers, a miss does not wait
  const gone = new AbortController()
  gone.abort()
  assert.equal(await cache.lookup(addr(6), never, gone.signal), 'Asia/Tokyo')
})

test('a request that throws ends its flight: the next caller is not stuck behind it', async () => {
  const cache = new ExitCache(64)
  await assert.rejects(
    cache.lookup(addr(3), async () => {
      throw new Error('boom')
    }),
    /boom/,
  )
  assert.equal(cache.size, 0)
  const next = await Promise.race([cache.lookup(addr(3), counted('Asia/Seoul')), sleep(2000).then(() => 'stuck')])
  assert.equal(next, 'Asia/Seoul')
})

test('a waiter whose leader threw asks for itself, once', async () => {
  const cache = new ExitCache(64)
  let fail!: () => void
  const gate = new Promise<void>((_, reject) => (fail = () => reject(new Error('the leader died'))))
  const leader = cache.lookup(addr(8), async () => (await gate, 'never'))
  await sleep(10)
  const own = counted('America/Denver')
  const waiter = cache.lookup(addr(8), own)
  await sleep(10)
  fail()
  await assert.rejects(leader, /the leader died/)
  assert.equal(await waiter, 'America/Denver')
  assert.equal(own.calls, 1)
})

test('many concurrent lookups, some aborted, keep the cache bounded and leave no flight', async () => {
  const cache = new ExitCache(256)
  const jobs: Promise<string>[] = []
  for (let g = 0; g < 16; g++) {
    for (let i = 0; i < 400; i++) {
      const ctl = new AbortController()
      if (i % 50 === 0) ctl.abort()
      jobs.push(cache.lookup(addr((g * 7 + i) % 700), async () => (await sleep(0), 'Europe/Madrid'), ctl.signal))
    }
  }
  await Promise.all(jobs)
  assert.ok(cache.size <= 256)
  const probe = counted('Europe/Madrid')
  for (let n = 0; n < 700; n++) await Promise.race([cache.lookup(addr(n), probe), sleep(2000).then(() => assert.fail('stuck behind a flight'))])
})
