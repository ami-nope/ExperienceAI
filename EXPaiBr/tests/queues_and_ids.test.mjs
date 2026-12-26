import test from 'node:test'
import assert from 'node:assert/strict'
import {ExecutionQueues, TabObservationCache, classifyLane} from '../src/background/queues.ts'
import {step} from '../src/browser/schema.ts'

const delay = ms => new Promise(resolve => setTimeout(resolve, ms))

test('classifyLane separates parallel reads, per-tab mutations, and sensitive ops', () => {
 assert.equal(classifyLane('read_tab', false), 'read')
 assert.equal(classifyLane('observe', false), 'read')
 assert.equal(classifyLane('awareness_snapshot', false), 'read')
 assert.equal(classifyLane('capture_region', false), 'read')
 assert.equal(classifyLane('click_element', false), 'mutate')
 assert.equal(classifyLane('insert_text', false), 'mutate')
 assert.equal(classifyLane('click_element', true), 'sensitive')
 assert.equal(classifyLane('observe', true), 'sensitive')
})

test('ExecutionQueues runs 3 concurrent reads in parallel without rejecting', async () => {
 const q = new ExecutionQueues(4)
 let peak = 0
 let active = 0
 const started = performance.now()
 const results = await Promise.all([1, 2, 3].map(id =>
  q.enqueue(`read-${id}`, 'read', id, async () => {
   active++
   peak = Math.max(peak, active)
   await delay(60)
   active--
   return id * 10
  })
 ))
 const elapsed = performance.now() - started
 assert.deepEqual(results, [10, 20, 30])
 assert.equal(peak, 3, `expected 3 parallel reads, got peak=${peak}`)
 assert.ok(elapsed < 160, `expected parallel overlap (<160ms), took ${elapsed.toFixed(1)}ms`)
})

test('ExecutionQueues orders mutations FIFO per tab and allows different tabs concurrently', async () => {
 const q = new ExecutionQueues(4)
 const tab1Order = []
 const p1 = q.enqueue('m1', 'mutate', 101, async () => { tab1Order.push('start-1'); await delay(30); tab1Order.push('end-1') })
 const p2 = q.enqueue('m2', 'mutate', 101, async () => { tab1Order.push('start-2'); await delay(10); tab1Order.push('end-2') })
 const p3 = q.enqueue('m3', 'mutate', 202, async () => { tab1Order.push('tab2') })
 await Promise.all([p1, p2, p3])
 assert.ok(tab1Order.indexOf('end-1') < tab1Order.indexOf('start-2'), `tab 1 mutations must serialize: ${tab1Order.join(',')}`)
})

test('ExecutionQueues serializes sensitive operations globally', async () => {
 const q = new ExecutionQueues(4)
 let peak = 0
 let active = 0
 await Promise.all([1, 2].map(i =>
  q.enqueue(`s-${i}`, 'sensitive', i, async () => {
   active++
   peak = Math.max(peak, active)
   await delay(25)
   active--
  })
 ))
 assert.equal(peak, 1)
})

test('ExecutionQueues cancelAll aborts active tasks under 50ms', async () => {
 const q = new ExecutionQueues(4)
 const jobs = [1, 2, 3].map(i =>
  q.enqueue(`slow-${i}`, 'read', i, async signal => {
   await new Promise((resolve, reject) => {
    const t = setTimeout(resolve, 5000)
    signal.addEventListener('abort', () => { clearTimeout(t); reject(new Error('Aborted')) }, { once: true })
   })
  }).catch(err => err.message)
 )
 await delay(10)
 const start = performance.now()
 const count = q.cancelAll()
 const outcomes = await Promise.all(jobs)
 const elapsed = performance.now() - start
 assert.equal(count, 3)
 assert.deepEqual(outcomes, ['Aborted', 'Aborted', 'Aborted'])
 assert.ok(elapsed < 50, `emergency cancel took ${elapsed.toFixed(1)}ms (>50ms)`)
})

test('schema accepts awareness_snapshot and capture_region ops', () => {
 assert.deepEqual(step.parse({ op: 'awareness_snapshot' }), { op: 'awareness_snapshot' })
 assert.deepEqual(
  step.parse({ op: 'capture_region', rect: { x: 10, y: 20, width: 100, height: 50 } }),
  { op: 'capture_region', rect: { x: 10, y: 20, width: 100, height: 50 } }
 )
})

test('ExecutionQueues runs 3 concurrent mutations on 3 different tabs in parallel', async () => {
 const q = new ExecutionQueues(6)
 let peak = 0
 let active = 0
 const started = performance.now()
 const results = await Promise.all([101, 202, 303].map(tabId =>
  q.enqueue(`mut-${tabId}`, 'mutate', tabId, async () => {
   active++
   peak = Math.max(peak, active)
   await delay(60)
   active--
   return tabId
  })
 ))
 const elapsed = performance.now() - started
 assert.deepEqual(results, [101, 202, 303])
 assert.equal(peak, 3, `expected 3 parallel tab mutations, got peak=${peak}`)
 assert.ok(elapsed < 160, `expected parallel overlap (<160ms), took ${elapsed.toFixed(1)}ms`)
})

test('ExecutionQueues runs 3 open_tab operations concurrently with unique negative keys', async () => {
 const q = new ExecutionQueues(6)
 let peak = 0
 let active = 0
 await Promise.all([-1, -2, -3].map(key =>
  q.enqueue(`open-${key}`, 'mutate', key, async () => {
   active++
   peak = Math.max(peak, active)
   await delay(50)
   active--
  })
 ))
 assert.equal(peak, 3)
})

test('TabObservationCache isolates observations per tab so parallel reads do not drop click controls', () => {
 const cache = new TabObservationCache()
 const obsA = { observationId: 'obs-a', tabId: 11, controls: [{ id: 'el_1', name: 'Search' }] }
 const obsB = { observationId: 'obs-b', tabId: 22, controls: [{ id: 'el_9', name: 'Play' }] }
 cache.record(11, obsA, true)
 cache.record(22, obsB, false)
 assert.equal(cache.get(11)?.observationId, 'obs-a')
 assert.equal(cache.get(22)?.observationId, 'obs-b')
 assert.equal(cache.get(0)?.observationId, 'obs-a')
 assert.equal(cache.size(), 2)
 cache.delete(22)
 assert.equal(cache.get(22), undefined)
 assert.equal(cache.get(11)?.observationId, 'obs-a')
 cache.clear()
 assert.equal(cache.size(), 0)
})
