import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import {
  createSseParser,
  openSseStream,
  streamBrainAnalyze,
  type SseEvent,
  type TokenDeltaEvent,
} from '../sse-client'

function sseStreamFromChunks(chunks: string[], delayBetweenMs = 0): ReadableStream<Uint8Array> {
  const encoder = new TextEncoder()
  return new ReadableStream<Uint8Array>({
    async start(controller) {
      for (const chunk of chunks) {
        if (delayBetweenMs > 0) {
          await new Promise((r) => setTimeout(r, delayBetweenMs))
        }
        controller.enqueue(encoder.encode(chunk))
      }
      controller.close()
    },
  })
}

function makeSseResponse(chunks: string[], status = 200): Response {
  return new Response(sseStreamFromChunks(chunks), {
    status,
    headers: { 'Content-Type': 'text/event-stream; charset=utf-8' },
  })
}

describe('createSseParser 帧解析器', () => {
  it('正确处理跨 chunk 拆分、CRLF、多行 data 与注释行', () => {
    const frames: Array<{ id: string; event: string; data: string; retry: number | null }> = []
    const parser = createSseParser((f) => frames.push(f))

    parser.feed(': keep-alive\r\n')
    parser.feed('id: 1\r\nevent: run_sta')
    parser.feed('rted\r\ndata: {"thread_id":"thr-1"}\r\n\r\n')
    parser.feed('event: token_delta\ndata: line1\ndata: line2\nretry: 1500\n\n')
    parser.end()

    expect(frames).toHaveLength(2)
    expect(frames[0]).toEqual({
      id: '1',
      event: 'run_started',
      data: '{"thread_id":"thr-1"}',
      retry: null,
    })
    expect(frames[1]).toEqual({
      id: '',
      event: 'token_delta',
      data: 'line1\nline2',
      retry: 1500,
    })
  })
})

describe('openSseStream / streamBrainAnalyze', () => {
  beforeEach(() => {
    vi.useFakeTimers()
  })

  afterEach(() => {
    vi.useRealTimers()
    vi.restoreAllMocks()
  })

  it('支持 POST JSON 请求体、50ms token_delta 批刷合并与完整生命周期事件顺序', async () => {
    const events: SseEvent[] = []
    const deltas: TokenDeltaEvent[] = []
    let capturedInit: RequestInit | undefined

    const fetchMock: typeof fetch = vi.fn(async (_input, init) => {
      capturedInit = init
      return makeSseResponse([
        'id: 1\nevent: run_started\ndata: {"thread_id":"thr-100","symbol":"600519.SH","mode":"deep"}\n\n',
        'id: 2\nevent: step_update\ndata: {"thread_id":"thr-100","stage":"facts","agent":"data_loader","tool":"market.load_pack","status":"ok","elapsed_ms":18}\n\n',
        'id: 3\nevent: token_delta\ndata: {"thread_id":"thr-100","channel":"summary","delta":"贵州"}\n\n',
        'id: 4\nevent: token_delta\ndata: {"thread_id":"thr-100","channel":"summary","delta":"茅台"}\n\n',
        'id: 5\nevent: token_delta\ndata: {"thread_id":"thr-100","channel":"summary","delta":"放量"}\n\n',
        'id: 6\nevent: missing_tasks\ndata: {"thread_id":"thr-100","items":[{"id":"m1","stage":"facts","tool":"lhb","reason":"no_data","retry_count":0,"recovered":false}]}\n\n',
        'id: 7\nevent: validation_result\ndata: {"thread_id":"thr-100","passed":true,"degraded":false,"failed_count":0,"checks":[{"id":"c1","kind":"price_match","field":"summary","claim":"1500","passed":true,"severity":"error","message":"ok"}]}\n\n',
        'id: 8\nevent: inline_cards\ndata: {"thread_id":"thr-100","cards":[{"id":"card1","type":"prefill_order_trial","title":"试算预填","symbol":"600519.SH","read_only_prefill":true,"auto_execute":true,"payload":{"price":1500}}]}\n\n',
        'id: 9\nevent: done\ndata: {"thread_id":"thr-100","status":"done","mode":"deep","symbol":"600519.SH","decision_id":42,"token_usage":{"total_tokens":320}}\n\n',
      ])
    })

    const handle = streamBrainAnalyze(
      { symbol: '600519.SH', mode: 'deep' },
      {
        throttleMs: 50,
        fetchImpl: fetchMock,
        onTokenDelta: (ev) => deltas.push(ev),
        onEvent: (ev) => events.push(ev),
      },
    )

    const terminal = await handle.done
    expect(capturedInit?.method).toBe('POST')
    expect(JSON.parse(String(capturedInit?.body))).toEqual({ symbol: '600519.SH', mode: 'deep' })
    expect(handle.threadId).toBe('thr-100')
    expect(handle.isActive()).toBe(false)

    // 3 条连续 token_delta 在 missing_tasks 到来前被 50ms 批刷合并为 1 条，顺序严格保持在 missing_tasks 之前
    expect(deltas).toHaveLength(1)
    expect(deltas[0]).toMatchObject({
      channel: 'summary',
      delta: '贵州茅台放量',
      batchCount: 3,
      threadId: 'thr-100',
    })

    expect(events.map((e) => e.event)).toEqual([
      'run_started',
      'step_update',
      'token_delta',
      'missing_tasks',
      'validation_result',
      'inline_cards',
      'done',
    ])

    // 安全红线：即使后端误传 auto_execute=true，客户端强制归一为 false
    const cardsEv = events.find((e) => e.event === 'inline_cards')
    expect(cardsEv?.event === 'inline_cards' && cardsEv.cards[0]?.autoExecute).toBe(false)

    expect(terminal?.event).toBe('done')
    if (terminal?.event === 'done') {
      expect(terminal.decisionId).toBe(42)
      expect(terminal.tokenUsage?.totalTokens).toBe(320)
      expect(terminal.tokenUsage?.promptTokens).toBeNull()
    }
  })

  it('50ms 定时器节流：短时间内多片 token_delta 只触发一次回调，满 50ms 才落 UI', async () => {
    const deltas: TokenDeltaEvent[] = []
    let pushChunk!: (text: string) => void
    let closeStream!: () => void
    const encoder = new TextEncoder()

    const fetchMock: typeof fetch = vi.fn(async () => {
      const stream = new ReadableStream<Uint8Array>({
        start(controller) {
          pushChunk = (t) => controller.enqueue(encoder.encode(t))
          closeStream = () => controller.close()
        },
      })
      return new Response(stream, { status: 200, headers: { 'Content-Type': 'text/event-stream' } })
    })

    const handle = openSseStream('/api/brain/ask/stream', {
      body: { symbol: '600519.SH', question: '资金面如何' },
      throttleMs: 50,
      fetchImpl: fetchMock,
      onTokenDelta: (ev) => deltas.push(ev),
    })

    await Promise.resolve()
    await Promise.resolve()

    pushChunk('event: token_delta\ndata: {"channel":"answer","delta":"主力"}\n\n')
    pushChunk('event: token_delta\ndata: {"channel":"answer","delta":"净流入"}\n\n')
    await vi.advanceTimersByTimeAsync(20)
    expect(deltas).toHaveLength(0)

    await vi.advanceTimersByTimeAsync(35)
    expect(deltas).toHaveLength(1)
    expect(deltas[0]!.delta).toBe('主力净流入')
    expect(deltas[0]!.batchCount).toBe(2)

    pushChunk('event: done\ndata: {"status":"done"}\n\n')
    closeStream()
    await handle.done
  })

  it('AbortController 秒停：调用 handle.abort() 立即中止 fetch 并清理活动状态', async () => {
    let observedSignal: AbortSignal | undefined
    const fetchMock: typeof fetch = vi.fn((_input, init) => {
      observedSignal = init?.signal ?? undefined
      return new Promise<Response>((_resolve, reject) => {
        init?.signal?.addEventListener('abort', () => {
          const err = new Error('Aborted')
          err.name = 'AbortError'
          reject(err)
        })
      })
    })

    const onFailed = vi.fn()
    const handle = streamBrainAnalyze(
      { symbol: '000001.SZ' },
      { fetchImpl: fetchMock, onFailed },
    )

    expect(handle.isActive()).toBe(true)
    handle.abort()
    const terminal = await handle.done

    expect(observedSignal?.aborted).toBe(true)
    expect(handle.isActive()).toBe(false)
    expect(terminal).toBeNull()
    // 主动 Abort 不应伪报 failed 错误
    expect(onFailed).not.toHaveBeenCalled()
  })

  it('流式读取中途 Abort：立即取消 reader、丢弃未冲刷的 delta 定时器且不再派发迟到事件', async () => {
    const encoder = new TextEncoder()
    let pushChunk!: (text: string) => void
    let cancelCalled = false
    const onTokenDelta = vi.fn()
    const onStepUpdate = vi.fn()
    const onDone = vi.fn()
    const onEvent = vi.fn()

    const fetchMock: typeof fetch = vi.fn(async () => {
      const stream = new ReadableStream<Uint8Array>({
        start(controller) {
          pushChunk = (t) => controller.enqueue(encoder.encode(t))
        },
        cancel() {
          cancelCalled = true
        },
      })
      return new Response(stream, { status: 200, headers: { 'Content-Type': 'text/event-stream' } })
    })

    const handle = streamBrainAnalyze(
      { symbol: '600519.SH' },
      {
        throttleMs: 50,
        fetchImpl: fetchMock,
        onTokenDelta,
        onStepUpdate,
        onDone,
        onEvent,
      },
    )

    await Promise.resolve()
    await Promise.resolve()

    // 先收到 run_started 与一条进入 50ms 缓冲的 token_delta
    pushChunk('event: run_started\ndata: {"thread_id":"thr-mid-abort"}\n\n')
    pushChunk('event: token_delta\ndata: {"channel":"summary","delta":"尚未冲刷的分片"}\n\n')
    await Promise.resolve()
    await Promise.resolve()

    expect(handle.threadId).toBe('thr-mid-abort')
    expect(onTokenDelta).not.toHaveBeenCalled()

    // 流读取期间立即 abort
    handle.abort()
    const terminal = await handle.done

    expect(cancelCalled).toBe(true)
    expect(terminal).toBeNull()
    expect(handle.isActive()).toBe(false)

    // 推进定时器超过 50ms，确认没有任何迟到的 delta / step / done 回调或泄漏定时器触发
    await vi.advanceTimersByTimeAsync(200)
    expect(onTokenDelta).not.toHaveBeenCalled()
    expect(onStepUpdate).not.toHaveBeenCalled()
    expect(onDone).not.toHaveBeenCalled()
    // 只有 abort 之前的 run_started 被派发过
    expect(onEvent).toHaveBeenCalledTimes(1)
  })

  it('中途断连后依据 thread_id 自动向 /checkpoints/:thread_id/resume 断点续连', async () => {
    const urls: string[] = []
    const reconnects: Array<{ threadId: string; attempt: number }> = []
    let callIdx = 0

    const fetchMock: typeof fetch = vi.fn(async (input) => {
      urls.push(String(input))
      callIdx += 1
      if (callIdx === 1) {
        // 首次连接发送 run_started 后提前 EOF（无终态帧）
        return makeSseResponse([
          'id: 1\nevent: run_started\ndata: {"thread_id":"thr-resume-9","symbol":"600519.SH"}\n\n',
        ])
      }
      // 重连后返回最终 done
      return makeSseResponse([
        'id: 2\nevent: done\ndata: {"thread_id":"thr-resume-9","status":"done","symbol":"600519.SH"}\n\n',
      ])
    })

    const handle = streamBrainAnalyze(
      { symbol: '600519.SH' },
      {
        fetchImpl: fetchMock,
        autoReconnect: true,
        reconnectDelayMs: 50,
        onReconnect: (info) => reconnects.push({ threadId: info.threadId, attempt: info.attempt }),
      },
    )

    await vi.advanceTimersByTimeAsync(200)
    const terminal = await handle.done

    expect(callIdx).toBe(2)
    expect(urls[0]).toContain('/api/brain/analyze/stream')
    expect(urls[1]).toContain('/api/brain/checkpoints/thr-resume-9/resume')
    expect(reconnects).toEqual([{ threadId: 'thr-resume-9', attempt: 1 }])
    expect(terminal?.event).toBe('done')
  })

  it('4xx 业务错误直接派发 failed 且不盲目重连', async () => {
    const failedEvents: string[] = []
    const fetchMock: typeof fetch = vi.fn(async () => {
      return new Response(JSON.stringify({ message: 'symbol 不能为空' }), {
        status: 400,
        headers: { 'Content-Type': 'application/json' },
      })
    })

    const handle = streamBrainAnalyze(
      { symbol: '' },
      {
        fetchImpl: fetchMock,
        autoReconnect: true,
        threadId: 'thr-400',
        onFailed: (ev) => failedEvents.push(ev.error),
      },
    )

    const terminal = await handle.done
    expect(fetchMock).toHaveBeenCalledTimes(1)
    expect(terminal?.event).toBe('failed')
    expect(failedEvents).toEqual(['symbol 不能为空'])
  })
})
