export type ExecutionLane = 'read' | 'mutate' | 'sensitive'

export const READ_ONLY_OPS = new Set([
 'observe', 'read_tab', 'list_tabs', 'read_title', 'read_headings', 'read_article',
 'read_links', 'read_tables', 'read_content', 'read_visible_text', 'find_controls',
 'find_elements', 'find_section', 'read_section', 'inspect_element', 'extract_structured',
 'check_playback', 'awareness_snapshot', 'capture_tab', 'capture_region', 'find_in_page',
 'wait_transition', 'tabs', 'status', 'controls', 'read', 'article', 'title', 'headings',
 'paragraphs', 'tables', 'links', 'section', 'inspect', 'awareness'
])

export function classifyLane(op: string, isSensitive = false): ExecutionLane {
 if (isSensitive) return 'sensitive'
 if (READ_ONLY_OPS.has(op)) return 'read'
 return 'mutate'
}

export type ActiveQueueCounts = {
 reads: number
 mutations: number
 sensitive: number
 total: number
}

/**
 * Independent execution lane scheduler:
 * - read: bounded parallel semaphore (default max 4 concurrent) so background tab reads overlap.
 * - mutate: strictly ordered FIFO per target tabKey so clicks/typing never interleave on the same tab.
 * - sensitive: globally serialized so confirmation/destructive ops execute one at a time.
 */
export class ExecutionQueues {
 private readonly maxParallelReads: number
 private activeReads = 0
 private activeMutations = 0
 private activeSensitive = 0
 private readWaiters: Array<() => void> = []
 private tabChains = new Map<number, Promise<void>>()
 private sensitiveChain: Promise<void> = Promise.resolve()
 private controllers = new Map<string, AbortController>()

 constructor(maxParallelReads = 6) {
  this.maxParallelReads = Math.max(1, maxParallelReads)
 }

 enqueue<T>(
  id: string,
  lane: ExecutionLane,
  tabKey: number,
  fn: (signal: AbortSignal) => Promise<T>
 ): Promise<T> {
  const controller = new AbortController()
  const existing = this.controllers.get(id)
  if (existing) existing.abort()
  this.controllers.set(id, controller)

  const cleanup = () => {
   if (this.controllers.get(id) === controller) this.controllers.delete(id)
  }

  if (lane === 'read') {
   return this.runRead(controller, fn).finally(cleanup)
  }
  if (lane === 'sensitive') {
   return this.runSensitive(controller, fn).finally(cleanup)
  }
  return this.runMutate(tabKey || 0, controller, fn).finally(cleanup)
 }

 cancel(id: string): boolean {
  const c = this.controllers.get(id)
  if (!c) return false
  c.abort()
  this.controllers.delete(id)
  return true
 }

 cancelAll(): number {
  const count = this.controllers.size
  for (const [, c] of this.controllers) {
   c.abort()
  }
  this.controllers.clear()
  // Wake queued read waiters so they observe abort and settle immediately.
  const waiters = this.readWaiters
  this.readWaiters = []
  for (const wake of waiters) wake()
  return count
 }

 activeCount(): ActiveQueueCounts {
  return {
   reads: this.activeReads,
   mutations: this.activeMutations,
   sensitive: this.activeSensitive,
   total: this.activeReads + this.activeMutations + this.activeSensitive
  }
 }

 private async acquireReadSlot(signal: AbortSignal): Promise<void> {
  signal.throwIfAborted()
  if (this.activeReads < this.maxParallelReads) {
   this.activeReads++
   return
  }
  await new Promise<void>((resolve, reject) => {
   const wake = () => {
    signal.removeEventListener('abort', onAbort)
    if (signal.aborted) {
     reject(signal.reason ?? new Error('Cancelled'))
     return
    }
    this.activeReads++
    resolve()
   }
   const onAbort = () => {
    const idx = this.readWaiters.indexOf(wake)
    if (idx >= 0) this.readWaiters.splice(idx, 1)
    reject(signal.reason ?? new Error('Cancelled'))
   }
   signal.addEventListener('abort', onAbort, { once: true })
   this.readWaiters.push(wake)
  })
 }

 private releaseReadSlot(): void {
  this.activeReads = Math.max(0, this.activeReads - 1)
  while (this.activeReads < this.maxParallelReads && this.readWaiters.length > 0) {
   const next = this.readWaiters.shift()!
   next()
  }
 }

 private async runRead<T>(controller: AbortController, fn: (signal: AbortSignal) => Promise<T>): Promise<T> {
  await this.acquireReadSlot(controller.signal)
  try {
   controller.signal.throwIfAborted()
   return await fn(controller.signal)
  } finally {
   this.releaseReadSlot()
  }
 }

 private runMutate<T>(tabKey: number, controller: AbortController, fn: (signal: AbortSignal) => Promise<T>): Promise<T> {
  const prev = this.tabChains.get(tabKey) ?? Promise.resolve()
  const result = prev.then(async () => {
   controller.signal.throwIfAborted()
   this.activeMutations++
   try {
    return await fn(controller.signal)
   } finally {
    this.activeMutations = Math.max(0, this.activeMutations - 1)
   }
  })
  const tail = result.then(() => undefined, () => undefined)
  this.tabChains.set(tabKey, tail)
  tail.finally(() => {
   if (this.tabChains.get(tabKey) === tail) this.tabChains.delete(tabKey)
  })
  return result
 }

 private runSensitive<T>(controller: AbortController, fn: (signal: AbortSignal) => Promise<T>): Promise<T> {
  const prev = this.sensitiveChain
  const result = prev.then(async () => {
   controller.signal.throwIfAborted()
   this.activeSensitive++
   try {
    return await fn(controller.signal)
   } finally {
    this.activeSensitive = Math.max(0, this.activeSensitive - 1)
   }
  })
  this.sensitiveChain = result.then(() => undefined, () => undefined)
  return result
 }
}

/**
 * Per-tab observation cache so parallel reads on tab B never overwrite or drop
 * the cached observation and control metadata needed by clicks/searches on tab A.
 */
export class TabObservationCache<T extends { observationId?: string; tabId?: number }> {
 private readonly byTab = new Map<number, T>()
 private activeFallback: T | undefined

 record(tabId: number, ev: T | undefined, isPrimaryTab: boolean): void {
  if (!ev?.observationId) return
  if (tabId > 0) {
   this.byTab.set(tabId, ev)
  }
  if (isPrimaryTab || !this.activeFallback) {
   this.activeFallback = ev
  }
 }

 get(tabId: number): T | undefined {
  if (tabId > 0) {
   return this.byTab.get(tabId)
  }
  return this.activeFallback
 }

 delete(tabId: number): void {
  this.byTab.delete(tabId)
  if (this.activeFallback?.tabId === tabId) {
   this.activeFallback = undefined
  }
 }

 clear(): void {
  this.byTab.clear()
  this.activeFallback = undefined
 }

 size(): number {
  return this.byTab.size
 }
}
