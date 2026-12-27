import assert from 'node:assert/strict'
import { until } from '../../ops/protection/processes.mjs'

// Role tokens exist in the disposable lab only. Never place them in
// command arguments, URLs, errors, captured request bodies or artifacts.
export function api(lab, user = 'admin', space = user === 'other' ? 'svc-other' : 'svc-lab') {
  assert.match(lab.origin, /^http:\/\/127\.0\.0\.1:[0-9]+$/)
  const headers = { 'X-Workspace': space, Origin: lab.origin, 'Content-Type': 'application/json' }
  if (lab.team) {
    const secret = lab.team.tokens.get(user)
    assert.ok(secret && secret.length === 64, 'missing temporary role')
    headers.Authorization = 'Bearer ' + secret
  }
  return async (
    path,
    body = undefined,
    expected = 200,
    method = body === undefined ? 'GET' : 'POST',
  ) => {
    assert.ok(path.startsWith('/') && !path.includes('..'))
    const response = await fetch(lab.origin + '/api/v1' + path, {
      headers,
      method,
      body: JSON.stringify(body),
      redirect: 'error',
      signal: AbortSignal.timeout(15000),
    })
    const data = await response.json()
    if (response.status !== expected) {
      const label = path
        .split('?')[0]
        .split('/')
        .map((t) => (t.length > 17 ? '[item]' : t))
        .join('/')
      const reason =
        response.status >= 400
          ? String(data.error || 'failure')
              .replace(/[0-9a-f]{24,}/g, '[reference]')
              .slice(0, 180)
          : 'unexpected success'
      throw new Error(
        [user, method, label, 'expected', expected, 'received', response.status, reason].join(' '),
      )
    }
    return data
  }
}

export const shop = '/services/shop'
export const notices = shop + '/notifications'
export const protection = shop + '/protection'

export async function createService(lab, id = 'shop', sourceIDs = ['nginx', 'app', 'linux']) {
  const send = api(lab)
  const { connectors } = await send('/services')
  const route = '/services/' + id
  await send('/services', {
    id,
    name: id === 'shop' ? 'Магазин' : 'Catalog',
    environment: 'production',
    owner: 'platform',
    domain: id + '.test',
    routes: ['/', '/api/login', '/api/orders'],
  })
  for (const name of sourceIDs) {
    const c = connectors.find((b) => b.service === id && b.source === name)
    assert.ok(c, 'missing operator binding: ' + name)
    await send(route + '/sources', {
      id: c.source,
      resource: c.resource,
      format: c.format,
      mode: 'live',
      trusted_request_id: ['app', 'nginx'].includes(c.format),
    })
  }
  if (sourceIDs.includes('nginx') && sourceIDs.includes('app')) {
    await send(route + '/sample', {})
    await until(async () => {
      const live = await send(route)
      return live.traffic.paired === 1 && live.traffic.requests === 1 && live
    }, 'paired request')
  }
}

export async function changeGrant(lab, actor, role) {
  const send = api(lab)
  const members = await send('/team/grants')
  const { revision } = members.find((m) => m.actor === actor)
  const changed = await send('/team/grants', {
    actor,
    role,
    revision,
    reason: 'Private exercise membership review',
  })
  assert.notEqual(changed.revision, revision)
}

export async function configure(lab) {
  const sender = api(lab)
  await sender(notices + '/configure', { receiver: 'duty', min_severity: 'medium', enabled: true })
  const state = await sender(notices)
  assert.equal(state.routes.length, 1)
  assert.ok(state.routes[0].enabled)
}

export function confirm(proposal) {
  return { id: proposal.id, revision: proposal.revision, confirm: true }
}

export async function proposal(lab, caseID) {
  const analyst = api(lab, 'analyst')
  const view = await analyst(protection + '?case=' + caseID)
  assert.equal(view.can_propose, true, 'proposing a reviewed open case must be enabled')
  assert.equal(view.policy.mode, 'observe')
  assert.equal(view.policy.verified, true)
  const result = await analyst(protection + '/propose', {
    case_id: caseID,
    policy_version: view.policy.version,
  })
  assert.equal(result.proposal.status, 'pending')
  assert.equal(result.proposal.proposer, lab.team ? 'analyst' : 'local')
  assert.equal(result.proposal.case_id, caseID)
  assert.equal(result.policy.mode, 'observe')
  return result.proposal
}
