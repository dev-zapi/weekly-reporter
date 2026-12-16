import http from 'node:http'

export interface ScriptedAI {
  url: string
  close(): Promise<void>
}

export interface ScriptedToolCall {
  name: string
  arguments: Record<string, unknown>
}

export type ScriptedStep =
  | {
    kind: 'stream'
    reasoning?: string
    text?: string
    toolCalls?: ScriptedToolCall[]
    requiredToolOutput?: string[]
    requiredRequestText?: string[]
    forbiddenRequestText?: string[]
    parameters?: { reasoning_effort?: string | null; temperature?: number | null }
    waitForCancel?: boolean
  }
  | {
    kind: 'truncated'
    reasoning?: string
    text?: string
  }
  | {
    kind: 'failure'
    message: string
    status?: number
  }

export interface ScriptedScenario {
  steps: ScriptedStep[]
  writingSteps?: ScriptedStep[]
}

interface OpenAIMessage {
  role?: string
  content?: unknown
  tool_calls?: unknown[]
}

interface OpenAIRequest {
  model?: string
  reasoning_effort?: string
  temperature?: number
  messages?: OpenAIMessage[]
  stream?: boolean
}

const SCRIPT_MARKER = /\[e2e-script:([A-Za-z0-9_-]+)]/

export const SCRIPTED_AI_PORT = 43191
export const SCRIPTED_AI_URL = `http://127.0.0.1:${SCRIPTED_AI_PORT}/v1`

/** Embeds a stateless provider script in the instruction sent by an E2E test. */
export function scriptedInstruction(instruction: string, scenario: ScriptedScenario): string {
  if (scenario.steps.length === 0) throw new Error('A scripted AI scenario requires at least one step')
  const encoded = Buffer.from(JSON.stringify(scenario)).toString('base64url')
  return `${instruction}\n\n[e2e-script:${encoded}]`
}

function messageText(message: OpenAIMessage): string {
  if (typeof message.content === 'string') return message.content
  if (!Array.isArray(message.content)) return ''
  return message.content.flatMap((part) => {
    if (!part || typeof part !== 'object') return []
    const text = (part as { text?: unknown }).text
    return typeof text === 'string' ? [text] : []
  }).join('')
}

function scriptedStep(input: OpenAIRequest): ScriptedStep | null {
  const messages = input.messages ?? []
  const markerIndex = messages.findLastIndex((message) => message.role === 'user' && SCRIPT_MARKER.test(messageText(message)))
  if (markerIndex < 0) return null
  const marker = messageText(messages[markerIndex]).match(SCRIPT_MARKER)
  if (!marker) return null

  let scenario: ScriptedScenario
  try {
    scenario = JSON.parse(Buffer.from(marker[1], 'base64url').toString('utf8')) as ScriptedScenario
  } catch {
    throw new Error('Invalid scripted AI scenario encoding')
  }
  if (!Array.isArray(scenario.steps) || scenario.steps.length === 0) {
    throw new Error('Invalid scripted AI scenario steps')
  }

  const relevant = messages.slice(markerIndex)
  const userTurns = relevant.filter((message) => message.role === 'user').length
  const completedToolSteps = relevant.filter((message) => message.role === 'assistant' && Array.isArray(message.tool_calls) && message.tool_calls.length > 0).length
  const stepIndex = userTurns - 1 + completedToolSteps
  const isolatedWriting = messageText(messages[markerIndex]).startsWith('Writing materials:\n')
  const steps = isolatedWriting && scenario.writingSteps ? scenario.writingSteps : scenario.steps
  const step = steps[stepIndex]
  if (!step) throw new Error(`Scripted AI scenario exhausted at step ${stepIndex + 1}`)
  if (step.kind === 'stream' && (step.requiredRequestText || step.forbiddenRequestText)) {
    const text = messages.map(messageText).join('\n')
    for (const expected of step.requiredRequestText ?? []) {
      if (!text.includes(expected)) throw new Error(`Scripted AI request omitted expected text: ${expected}`)
    }
    for (const forbidden of step.forbiddenRequestText ?? []) {
      if (text.includes(forbidden)) throw new Error(`Scripted AI request included out-of-scope text: ${forbidden}`)
    }
  }
  if (step.kind === 'stream' && step.requiredToolOutput) {
    const results = relevant.filter((message) => message.role === 'tool').map(messageText)
    for (const expected of step.requiredToolOutput) {
      if (!results.some((result) => result.includes(expected))) {
        throw new Error(`Scripted AI did not receive expected tool output at step ${stepIndex + 1}: ${expected}`)
      }
    }
  }
  if (step.kind === 'stream' && step.parameters) {
    for (const key of ['reasoning_effort', 'temperature'] as const) {
      if (key in step.parameters && (input[key] ?? null) !== step.parameters[key]) {
        throw new Error(`Scripted AI did not receive expected ${key} at step ${stepIndex + 1}`)
      }
    }
  }
  if (step.kind === 'stream' && step.toolCalls?.some((call) => call.arguments.receiptId === '$writingReceiptId')) {
    if (!isolatedWriting) throw new Error('Scripted writing receipt requires a scoped writing request')
    const material = messageText(messages[markerIndex]).split('\n\nUser request:\n', 1)[0].slice('Writing materials:\n'.length)
    const { receiptId } = JSON.parse(material) as { receiptId?: number }
    if (typeof receiptId !== 'number' || !Number.isSafeInteger(receiptId) || receiptId < 1) throw new Error('Scripted writing request did not receive a receipt ID')
    return {
      ...step,
      toolCalls: step.toolCalls.map((call) => call.arguments.receiptId === '$writingReceiptId'
        ? { ...call, arguments: { ...call.arguments, receiptId } }
        : call),
    }
  }
  return step
}

const defaultStep: ScriptedStep = {
  kind: 'stream',
  reasoning: '已核对原稿事实。',
  text: '已准备候选终版。',
  toolCalls: [{
    name: 'propose_final_report',
    arguments: {
      content: '# 本周完成\n\n- 完成确定性 E2E 验收\n\n## 下周计划\n\n- 保持验收夹具稳定',
      summary: ['保留原稿事实', '提交完整候选终版'],
    },
  }],
}

/** A tiny OpenAI-compatible protocol boundary used by application E2E tests. */
export async function startScriptedAI(port = 0): Promise<ScriptedAI> {
  const server = http.createServer(async (request, response) => {
    if (request.method === 'GET' && request.url?.endsWith('/models')) {
      response.setHeader('content-type', 'application/json')
      response.end(JSON.stringify({ data: [{ id: 'e2e-scripted' }] }))
      return
    }
    if (request.method !== 'POST' || !request.url?.endsWith('/chat/completions')) {
      response.writeHead(404).end()
      return
    }

    let body = ''
    for await (const chunk of request) body += chunk
    const input = JSON.parse(body) as OpenAIRequest
    if (!input.stream && request.url?.includes('/fail-score/')) {
      response.writeHead(503, { 'content-type': 'application/json' })
      response.end(JSON.stringify({ error: { message: 'scripted score failure', type: 'server_error' } }))
      return
    }
    if (!input.stream && request.url?.includes('/slow-score/')) {
      await new Promise((resolve) => setTimeout(resolve, 500))
    }
    const verification = input.model === 'e2e-verified-effort' && input.messages?.length === 1 &&
      messageText(input.messages[0]) === 'Reply with only OK.'
    if (verification && input.reasoning_effort !== 'medium') {
      response.writeHead(400, { 'content-type': 'application/json' })
      response.end(JSON.stringify({ error: { message: 'Invalid reasoning_effort', type: 'invalid_request_error' } }))
      return
    }
    let step: ScriptedStep
    try {
      step = verification ? { kind: 'stream', text: 'OK' } : scriptedStep(input) ?? defaultStep
    } catch (error) {
      response.writeHead(400, { 'content-type': 'application/json' })
      response.end(JSON.stringify({ error: { message: error instanceof Error ? error.message : String(error), type: 'invalid_request_error' } }))
      return
    }

    if (!input.stream) {
      response.setHeader('content-type', 'application/json')
      response.end(JSON.stringify({
        choices: [{ index: 0, message: { role: 'assistant', content: JSON.stringify({ score: { structure: 90, content: 80, value: 85, overall: 85 }, suggestions: [] }) } }],
      }))
      return
    }
    if (step.kind === 'failure') {
      response.writeHead(step.status ?? 502, { 'content-type': 'application/json' })
      response.end(JSON.stringify({ error: { message: step.message, type: 'server_error' } }))
      return
    }

    response.statusCode = 200
    response.setHeader('content-type', 'text/event-stream')
    response.setHeader('cache-control', 'no-cache')
    const emit = (value: unknown) => response.write(`data: ${JSON.stringify(value)}\n\n`)
    if (step.reasoning) emit({ choices: [{ index: 0, delta: { role: 'assistant', reasoning_content: step.reasoning } }] })
    if (step.text) emit({ choices: [{ index: 0, delta: { role: 'assistant', content: step.text } }] })
    if (step.kind === 'truncated') {
      response.end()
      return
    }
    if (step.waitForCancel) return
    if (step.toolCalls?.length) {
      emit({ choices: [{
        index: 0,
        delta: {
          tool_calls: step.toolCalls.map((toolCall, index) => ({
            index,
            id: `e2e-tool-${index + 1}`,
            type: 'function',
            function: { name: toolCall.name, arguments: JSON.stringify(toolCall.arguments) },
          })),
        },
      }] })
      emit({ choices: [{ index: 0, delta: {}, finish_reason: 'tool_calls' }] })
    } else {
      emit({ choices: [{ index: 0, delta: {}, finish_reason: 'stop' }] })
    }
    response.write('data: [DONE]\n\n')
    response.end()
  })
  await new Promise<void>((resolve) => server.listen(port, '127.0.0.1', resolve))
  const address = server.address()
  if (!address || typeof address === 'string') throw new Error('Scripted AI did not bind')
  return {
    url: `http://127.0.0.1:${address.port}/v1`,
    close: () => new Promise((resolve, reject) => server.close((error) => error ? reject(error) : resolve())),
  }
}
