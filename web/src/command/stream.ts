import { AccessError, streamHeaders } from '../api'

type Progress = { model: string; route_id: string; chunks: number; bytes: number }
type Trial = {
  model: string
  route_id: string
  status: string
  verified: boolean
  usage: { elapsed_ms: number; input_tokens: number; output_tokens: number; usage_known: boolean }
}

export async function streamTrial(
  choice: { id: string; model: string },
  approve: boolean,
  signal: AbortSignal,
  update: (data: Progress) => void,
) {
  const response = await fetch('/api/v1/providers/stream', {
    method: 'POST',
    redirect: 'error',
    signal: AbortSignal.any([signal, AbortSignal.timeout(45000)]),
    headers: { ...streamHeaders(), Accept: 'application/x-ndjson', 'Content-Type': 'application/json' },
    body: JSON.stringify({ choice, approve_external_synthetic: approve }),
  })
  if (response.status === 401 || response.status === 403)
    throw new AccessError('Check workspace permissions.')
  if (!response.ok || !response.body || response.headers.get('content-type') !== 'application/x-ndjson')
    throw Error('Stream unavailable. Check provider support and budget.')
  const reader = response.body.pipeThrough(new TextDecoderStream()).getReader()
  let rest = '',
    trial: Trial | undefined,
    chunks = 0
  try {
    for (;;) {
      const { done, value } = await reader.read()
      if (done) break
      const rows = (rest + value).split('\n')
      rest = rows.pop()!
      if (rest.length > 65536) throw Error('Invalid stream')
      for (const row of rows) {
        const message = JSON.parse(row) as { progress?: Progress; trial?: Trial }
        const item = message.progress || message.trial
        if (trial || !item || item.model !== choice.model || item.route_id !== choice.id)
          throw Error('Unexpected stream route')
        if (message.progress) {
          if (message.progress.chunks !== ++chunks) throw Error('Stream interrupted')
          update(message.progress)
        } else trial = message.trial
      }
    }
    if (!trial || rest) throw Error('Stream interrupted. No result was accepted.')
    return trial
  } finally {
    await reader.cancel().catch(() => {})
  }
}
