// Synthetic contract-driven component journeys. Every request is fulfilled in
// memory. Use the private lab for independent reader and gateway verification.
import assert from 'node:assert/strict'
import { existsSync } from 'node:fs'
import { mkdir } from 'node:fs/promises'
import { join } from 'node:path'
import { build } from 'esbuild'
import { fileConsent, fileScope, fileStatus, fileEvidence } from './services-file.mjs'
import { chromium } from 'playwright-core'
import { analysisEvidence, modelChoice } from './services-analysis.mjs'
import { apiTimeline, apiScope } from './services-api.mjs'
import { edgeImport, edgeRecords, edgeReport, edgeOnly, exportIntervals } from './services-edge.mjs'
import { pairGuide } from './services-pair-guide.mjs'
import {
  sourceHistory,
  coverageHistory,
  sourceReadOnly,
  sourceDelayed,
  atomicSetup,
  atomicLimits,
  atomicUnconfirmed,
  atomicMany,
  atomicImport,
  atomicReview,
} from './services-sources.mjs'
import { documentedPair, currentPair, receiptBounds, receiptFocus } from './services-receipt.mjs'
import { sharedProxy, matchingNames } from './services-binding.mjs'
import { intervalNavigation, setupInstructions, serviceIdentity } from './services-traffic.mjs'
import {
  localSetup,
  localConsent,
  localResults,
  localFreshness,
  monitorWithoutLogs,
  nextSite,
} from './services-availability.mjs'
import { routeApproval, routeScope, routeLimits } from './services-routes.mjs'
import {
  storageProblems,
  storagePolicy,
  storageConflicts,
  storageReadOnly,
} from './services-storage.mjs'
import { referencedIncident, relatedPages, relatedScope } from './services-related.mjs'
import { shiftHandoff, shiftNavigation, shiftScope } from './services-shift.mjs'
import { casePages } from './services-cases.mjs'
import {
  caseAssignment,
  caseReopening,
  caseConflict,
  caseAuthority,
  effectIntervals,
} from './services-editor.mjs'
import {
  notificationPreview,
  notificationConflict,
  notificationPause,
} from './services-notification-plan.mjs'
import { deliveryHistory } from './services-deliveries.mjs'
import { deliveryFollow, deliveryWait, deliveryScope } from './services-delivery-follow.mjs'
import { keyboardTriage, evidenceReturn } from './services-focus.mjs'
import { tuningFixture, tuneThresholds, staleComparison } from './services-tuning.mjs'

const executablePath =
  process.env.BROWSER_PATH ||
  [
    '/Applications/Brave Browser.app/Contents/MacOS/Brave Browser',
    '/Applications/Google Chrome.app/Contents/MacOS/Google Chrome',
    '/usr/bin/chromium',
    '/usr/bin/google-chrome',
    chromium.executablePath(),
  ].find(existsSync)
const output = process.env.BLUE_SERVICE_SHOTS
if (output) await mkdir(output, { recursive: true, mode: 0o700 })
const origin = 'http://127.0.0.1'
const { outputFiles } = await build({
  stdin: {
    resolveDir: process.cwd(),
    loader: 'tsx',
    contents: `
      import './web/src/theme.css'
      import {createRoot} from 'react-dom/client'
      import {Services} from './web/src/services'
      import {Language} from './web/src/language'
      import {useWorkspace} from './web/src/api'
      const root=createRoot(document.querySelector('main'))
      const returnTo={current:null}
      let generation=0, state=window.fixture
      function show(){
        useWorkspace(state.workspace)
        root.render(<Language.Provider value={document.documentElement.lang}>
          <Services key={generation} returnTo={returnTo} state={state} onAccessRevoked={()=>{window.revoked=true; root.render(null)}} onRefresh={s=>window.refreshed=s.workspace}
            onCaseSaved={(fresh,edited)=>{
              const current=fresh.cases.find(c=>c.id===edited.id)
              window.caseProjection=[fresh.workspace,current.id,current.version,current.owner,current.disposition,current.notes?.length]
              state=fresh
              show()
            }}
            enterWorkspace={w=>window.entered=w} go={name=>window.destination=name}
            open={(c,focus,destination)=>window.opened=[c.id,destination]}/>
        </Language.Provider>)
      }
      window.remount=()=>{generation++;show()}
      window.changeSession=fresh=>{state=fresh;show()}
      show()
    `,
  },
  outdir: 'memory',
  write: false,
  jsx: 'automatic',
  bundle: true,
})
const js = outputFiles.find((f) => f.path.endsWith('.js')).text
const css = outputFiles.find((f) => f.path.endsWith('.css')).text
const browser = await chromium.launch({
  executablePath,
  headless: true,
  args: ['--disable-background-networking', '--disable-component-update', '--disable-sync'],
})
const failures = []
const workspace = 'svc-lab'
const start = '2026-01-14T11:45:00Z',
  now = '2026-01-14T12:00:00Z'
const id = 'case-' + 'c'.repeat(24)
const eventID = (n) => 'a'.repeat(32) + ':svc-' + n.toString(16).padStart(64, '0')
const requestID = '42'.repeat(16)
const pick = (page, name) => page.getByRole('button', { name, exact: true })
const field = (page, name) =>
  ['What can you access?', 'Minimum severity', 'Сервис'].includes(name)
    ? page.getByRole('combobox', { name, exact: true })
    : page.getByLabel(name, { exact: true })
const heading = (page, name) => page.getByRole('heading', { name, exact: true })
const source = (format) => ({
  id: format,
  format,
  resource: format + '-1',
  mode: 'live',
  trusted_request_id: ['nginx', 'app'].includes(format),
  status: 'healthy',
  accepted: 1,
  duplicates: 0,
  conflicts: 0,
  invalid: 0,
  version: format + '/1',
  checked_at: now,
  first_at: now,
  last_at: now,
  lag_ms: 12,
})
function entry(service, format, index, minute = 56) {
  const ts = '2026-01-14T11:' + minute + ':00Z'
  return {
    id: service === 'shop' ? eventID(index) : service + '-' + index,
    workspace,
    ts,
    ingested: ts,
    kind: 'http_request',
    source: 'service-journal',
    product: 'bluesoc-service',
    attrs: {
      service,
      environment: 'production',
      source_id: format,
      reader: format + '/1',
      resource: format + '-1',
      request_id: requestID,
      method: 'POST',
      route: '/api/login',
      status: 401,
      latency_ms: 12,
      ...(format === 'app' ? { auth: 'denied' } : { decision: 'PASSED' }),
    },
  }
}
function service(id, name) {
  return {
    id,
    name,
    domain: id + '.test',
    environment: 'production',
    owner: 'team-ops',
    routes: ['/', '/api/login', '/api/orders'],
    sources: ['nginx', 'app', 'linux'].map(source),
    status: 'healthy',
    gateway: id === 'shop' ? 'configured' : 'unavailable',
    open_cases: id === 'shop' ? 1 : 0,
  }
}
const file = {
  id,
  workspace,
  host: 'shop',
  version: 1,
  owner: 'team-ops',
  event_ids: [eventID(1), eventID(2)],
  notes: ['Review the correlated pair.'],
  disposition: 'open',
  alerts: [{ event_id: eventID(2) }],
}
const incident = {
  id,
  service: 'shop',
  example: true,
  rule: 'auth_denials',
  route: '/api/login',
  severity: 'high',
  confidence: 'paired',
  status: 'open',
  reason: 'Application records confirm denied sign-ins.',
  next: 'Review the routes and outcomes.',
  count: 2,
  started_at: start,
  updated_at: now,
  case: file,
}

function gatewayFixture() {
  const zero = { login: 0, decision: '', orders: 0, second: 0, second_version: '' }
  const gateway = { mode: 'observe', version: 'policy-1', verified: true, controls: zero }
  return { gateway, history: [], writes: [] }
}

function fixture({
  feed,
  checks = [],
  fleet = false,
  empty = false,
  role = 'local',
  profile = 'lite',
  disabled = false,
  shared = gatewayFixture(),
} = {}) {
  const manage = ['local', 'admin'].includes(role)
  const capabilities = {
    manage,
    notify: manage,
    approve: ['local', 'approver'].includes(role),
    propose: ['local', 'analyst'].includes(role),
    lab: true,
  }
  const connectors = ['shop', 'second'].flatMap((s) =>
    (s === 'shop' ? ['nginx', 'app', 'linux'] : ['nginx', 'app']).map((format) => ({
      service: s,
      source: format,
      environment: 'production',
      resource: format + '-1',
      format,
      lab: !fleet,
      ...(fleet && format === 'linux' ? { via: 'fleet' } : {}),
    })),
  )
  connectors.push(...checks)
  if (fleet) capabilities.lab = false
  const services = empty ? [] : [service('shop', 'Магазин'), service('second', 'Второй сервис')]
  const activity = !empty ? [entry('shop', 'nginx', 1), entry('shop', 'app', 2)] : []
  const calls = []
  const route = { receiver: 'test-inbox', channel: 'webhook', enabled: false, min_severity: 'high' }
  const delivery = {
    id: 'notification-1',
    receiver: route.receiver,
    kind: 'test',
    status: 'accepted',
    created_at: now,
    accepted_at: now,
    attempts: 1,
  }
  const deliveries = []
  const state = {
    profile,
    actor: 'owner',
    role,
    workspace: disabled ? 'demo-third-export' : workspace,
    cases: [file],
  }
  const notes = () => ({ routes: [route], deliveries, pending: 0, failed: 0, dropped: 0 })
  const tuning = tuningFixture(manage)
  const control = { state, services, activity, calls, deliveries, route, shared, tuning }
  const test = {
    id: 'frozen-test',
    case_id: id,
    positive: [eventID(2)],
    negative: [eventID(1)],
    rule: 'saved rule',
    snapshot: 'ab'.repeat(32),
  }
  control.test = test
  function protection(action, body) {
    const policy = shared.gateway
    const p = shared.proposal
    if (action) {
      shared.writes.push({ role, action, body })
      if (action === 'observe') {
        assert.ok(capabilities.manage)
        assert.equal(policy.mode, 'observe')
        assert.deepEqual(body, {})
        policy.controls = {
          login: 200,
          decision: 'REJECTED_DRY_RUN',
          orders: 200,
          second: 200,
          second_version: 'unchanged',
        }
      } else if (action === 'propose') {
        assert.ok(capabilities.propose)
        assert.deepEqual(body, { case_id: id, policy_version: 'policy-1' })
        shared.proposal = {
          id: 'proposal-1',
          revision: '1',
          case_id: id,
          service: 'shop',
          environment: 'production',
          route: '/api/login',
          profile: 'shop-login-1rps-v1',
          duration_seconds: 600,
          policy_version: 'policy-1',
          evidence_version: 1,
          expires_at: new Date(Date.now() + 600000).toISOString(),
          created_at: now,
          proposer: role,
          approver: '',
          reason: incident.reason,
          approved_at: '',
          started_at: '',
          ended_at: '',
          operation_id: '',
          status: 'pending',
        }
      } else {
        assert.deepEqual(body, { id: p.id, revision: p.revision, confirm: true })
        p.revision = String(Number(p.revision) + 1)
        if (action === 'approve') {
          assert.ok(capabilities.approve)
          Object.assign(p, {
            status: 'active',
            operation_id: 'op-1',
            approver: role,
            approved_at: now,
            started_at: now,
          })
          Object.assign(policy, {
            operation_id: p.operation_id,
            mode: 'active',
            version: 'policy-2',
            expires_at: p.expires_at,
            started_at: new Date(Date.parse(p.expires_at) - p.duration_seconds * 1000).toISOString(),
            controls: {
              login: 429,
              decision: 'REJECTED',
              orders: 200,
              second: 200,
              second_version: 'unchanged',
            },
          })
        } else if (action === 'rollback') {
          assert.ok(capabilities.approve)
          Object.assign(p, { status: 'rolled_back', ended_at: now })
          Object.assign(policy, {
            mode: 'observe',
            version: 'policy-3',
            ended_at: now,
            end_reason: 'manual',
            controls: {
              login: 200,
              decision: 'REJECTED_DRY_RUN',
              orders: 200,
              second: 200,
              second_version: 'unchanged',
            },
          })
        } else if (action === 'cancel') p.status = 'cancelled'
        else assert.fail('Unknown action')
      }
      shared.history.push({
        actor: role,
        action,
        at: now,
        case_id: id,
        version: policy.version,
        operation_id: policy.operation_id,
      })
    }
    const proposal = shared.proposal
    const m = {
      from: '2026-01-14T11:58:00Z',
      to: '2026-01-14T11:59:00Z',
      requests: 5,
      success: 4,
      limited: 0,
      passed: 5,
      errors: 0,
      p95_ms: 42,
      orders: 0,
      order_success: 0,
    }
    return {
      available: true,
      profile: 'shop-login-1rps-v1',
      route: '/api/login',
      duration_seconds: 600,
      policy,
      proposal,
      history: shared.history,
      preview: { requests: 5, observed: 5, would_limit: 1, enough: true, from: start, to: now },
      effect: proposal?.started_at
        ? {
            comparable: true,
            before: m,
            after: { ...m, from: m.to, to: now, limited: 1, passed: 4, orders: 4, order_success: 3 },
          }
        : { comparable: false },
      can_propose: capabilities.propose && !proposal,
      can_approve: capabilities.approve && proposal?.status === 'pending',
      can_cancel: capabilities.propose && proposal?.status === 'pending',
      can_rollback: capabilities.approve && proposal?.status === 'active',
    }
  }
  const data = (path, params, body) => {
    calls.push({ path, params: Object.fromEntries(params), body })
    if (path === '/state') return state
    if ((path === '/rule-impact/monitors' || path === '/rule-impact') && !body) return []
    if (path === '/tests/frozen-test/run')
      return body.rule
        ? { pass: false, missed: [eventID(2)], unexpected: [], matches: [] }
        : { pass: true, missed: [], unexpected: [], matches: [eventID(2)] }
    if (path === '/bundles/preview')
      return {
        supports_rc3: true,
        data: JSON.stringify({
          manifest: { version: 2, mapping: body.mapping },
          case: { positive: test.positive, negative: test.negative },
        }),
      }
    if (path === '/services/workspaces') return { workspace: 'svc-' + body.id }
    if (path === '/services' && !body)
      return {
        enabled: !disabled,
        can_create: true,
        workspaces: disabled ? [] : [workspace],
        services,
        capabilities,
        connectors: manage ? connectors : [],
      }
    if (path === '/services') {
      const item = { ...body, sources: [], open_cases: 0, gateway: 'configured' }
      services.push(item)
      return item
    }
    const [, , key, resource, arg, action] = path.split('/')
    const item = services.find((s) => s.id === key)
    assert.ok(item, 'unknown service ' + key)
    const events = activity.filter((e) => e.attrs.service === key)
    if (resource === 'sources') {
      if (!arg) {
        const s = {
          ...source(body.format),
          ...body,
          status: 'waiting',
          accepted: 0,
          last_at: '',
          first_at: '',
        }
        delete s.confirm_local_check
        item.sources.push(s)
        return s
      }
      const target = item.sources.find((s) => s.id === arg)
      assert.ok(target)
      if (action === 'import') {
        target.accepted = 1
        target.status = 'imported'
        return { accepted: 1, duplicates: 0, invalid: 0, conflicts: 0 }
      }
      target.status = {
        pause: 'paused',
        resume: 'healthy',
        revoke: 'revoked',
        'restart-file': 'waiting',
      }[action]
      target.reason = ''
      return target
    }
    if (resource === 'sample') {
      activity.push(entry(key, 'nginx', 1), entry(key, 'app', 2))
      for (const s of item.sources)
        Object.assign(s, {
          accepted: 1,
          checked_at: now,
          last_at: now,
          first_at: now,
          status: 'healthy',
        })
      item.open_cases = 1
      return { accepted: 2 }
    }
    if (resource === 'exercise') {
      assert.ok(['incident', 'control'].includes(body.set))
      for (const format of ['nginx', 'app']) {
        const id = 'example-' + format
        if (!item.sources.some((s) => s.id === id))
          item.sources.push({ ...source(format), id, mode: 'import', status: 'imported' })
      }
      return { accepted: body.set === 'control' ? 10 : 12 }
    }
    if (resource === 'changes') {
      assert.ok(feed, 'only a server announcing a revision accepts changes')
      assert.ok(!body)
      return feed.respond(params)
    }
    if (resource === 'rules') {
      const answer = tuning.reply(key, arg, body)
      if (arg === 'preview') return answer
      return {
        scoped: true,
        tuning: answer,
        rules: [
          {
            id: 'auth_denials',
            severity: 'high',
            revision: 'service-v1',
            required: ['nginx', 'app'],
            group_by: 'route',
            condition: 'Sign-in threshold reached.',
            reason: 'Customers may fail to sign in.',
            next: 'Compare both records.',
            positive: 'A new refusal pattern.',
            negative: 'Normal sign-in outcomes.',
            late: 'A late counterpart can confirm a refusal.',
          },
          {
            id: 'future',
            severity: 'medium',
            revision: 'newer',
            required: ['app'],
            group_by: 'route',
            condition: 'A future definition.',
            reason: 'Future reason.',
            next: 'Future check.',
            positive: 'Future true.',
            negative: 'Future false.',
            late: 'Future timing.',
          },
        ],
      }
    }
    if (resource === 'protection') return protection(arg, body)
    if (resource === 'report')
      return {
        workspace,
        service: key,
        environment: item.environment,
        generated_at: now,
        from: start,
        to: now,
        traffic: { requests: 1, training_requests: 1, errors: 0, success: 0, p95_ms: 12 },
        open_cases: 1,
        availability: item.availability,
        sources: item.sources.map(({ id, format, status, last_at, mode, checked_at, lag_ms }) => ({
          id,
          format,
          status,
          last_at,
          mode,
          checked_at,
          lag_ms,
        })),
        limitations: [
          'Synthetic records only.',
          'The assignee is private.',
          'Coverage is incomplete.',
          'A future limitation.',
        ],
        limitation_codes: ['training', 'identity', 'coverage', 'future_limit'],
        history: [
          ...shared.history,
          {
            case_id: id,
            action: 'analyst_edit',
            actor: 'analyst',
            at: now,
            reason: 'Assignment changed. Disposition set to investigating. Note added.',
          },
        ],
        deliveries: [
          {
            case_id: id,
            kind: 'incident',
            status: 'accepted',
            attempts: 2,
            created_at: start,
            accepted_at: now,
            acknowledged_at: now,
            acknowledged_by: 'shift-a',
          },
          {
            case_id: id,
            kind: 'recovery',
            status: 'accepted',
            attempts: 1,
            created_at: now,
            accepted_at: now,
          },
        ],
        operation: {
          case_id: id,
          operation_id: 'action-1',
          route: '/api/login',
          profile: 'login',
          proposer: 'analyst',
          created_at: start,
          approver: 'approver',
          approved_at: start,
          started_at: start,
          ended_at: now,
          duration_seconds: 60,
          status: 'rolled_back',
          original_version: 'policy-1',
          active_version: 'policy-2',
          last_version: 'policy-3',
          second_version: 'unchanged',
        },
        incident: params.has('case')
          ? {
              ...incident,
              owner: 'assigned',
              disposition: 'investigating',
              evidence_ids: file.event_ids,
              case: undefined,
            }
          : undefined,
      }
    if (resource === 'cases' && action === 'regression') {
      assert.ok(role === 'local' || role === 'analyst')
      if (body) {
        assert.deepEqual(body, { snapshot: test.snapshot })
        return { test, passed: true }
      }
      return {
        available: true,
        rule: test.rule,
        wrong_rule: 'nonmatching draft',
        snapshot: test.snapshot,
        positive: test.positive.length,
        negative: test.negative.length,
      }
    }
    if (resource === 'cases' && !arg) {
      const list = key === 'shop' && params.get('scope') !== 'service' ? [incident] : []
      return { total: list.length, cases: list }
    }
    if (resource === 'cases') return incident
    if (resource === 'events') {
      if (params.has('context')) {
        assert.deepEqual([...params.keys()], ['context'])
        return {
          events: events.some((e) => e.id === params.get('context')) ? events : [],
          truncated: false,
        }
      }
      const filtered = events.filter(
        (e) =>
          (!params.has('kind') || params.get('kind') === e.kind) &&
          (!feed || !params.has('to') || Date.parse(e.ts) <= Date.parse(params.get('to'))) &&
          [
            'source_id',
            'request_id',
            'route',
            'status',
            'method',
            'decision',
            'action',
            'edge_source',
            'region',
            'container_ref',
            'actor_ref',
            'resource_ref',
          ].every((k) => !params.has(k) || String(e.attrs[k]) === params.get(k)),
      )
      return { events: filtered, truncated: false }
    }
    if (resource === 'notifications') {
      if (arg === 'retry') {
        const item = deliveries.find((item) => item.id === body.id)
        assert.ok(manage && item?.retryable && item.kind !== 'test' && item.status === 'failed')
        assert.deepEqual(body, { id: item.id, attempts: item.attempts })
        Object.assign(item, {
          status: 'queued',
          reason: '',
          retryable: false,
          retry_count: (item.retry_count || 0) + 1,
        })
      }
      if (arg === 'configure') Object.assign(route, body)
      if (arg === 'test') {
        deliveries.push(delivery)
        return { id: delivery.id }
      }
      if (arg === 'acknowledge')
        Object.assign(delivery, { acknowledged_at: now, acknowledged_by: state.actor })
      return notes()
    }
    assert.equal(resource, undefined, 'unexpected contract path ' + path)
    const requests = events.some((e) => e.kind === 'http_request') ? 1 : 0
    return {
      service: item,
      ...(feed ? { revision: feed.revision } : {}),
      capabilities,
      events,
      from: start,
      to: now,
      truncated: false,
      cases: requests && key === 'shop' ? [incident] : [],
      traffic: {
        requests,
        paired: requests,
        success: 0,
        denied: requests,
        limited: 0,
        errors: 0,
        ambiguous: 0,
        p95_ms: 12,
        training_requests: requests,
        by_decision: requests ? { PASSED: requests } : {},
        by_method: { POST: requests },
        by_status: { 401: requests },
        by_route: { '/api/login': requests },
      },
      buckets: [
        { from: start, to: '2026-01-14T11:54:59.999999999Z', requests: 0, limited: 0, errors: 0 },
        { from: '2026-01-14T11:55:00Z', to: now, requests, limited: 0, errors: 0 },
      ],
    }
  }
  return { ...control, data }
}

async function open(ctx, options = {}) {
  const model = fixture(options)
  options.beforeOpen?.(model)
  const { lang = 'en', theme = 'dark', width = 1366, hash = '#services' } = options
  const page = await ctx.newPage()
  page.setDefaultTimeout(4000)
  page.on('pageerror', (error) => failures.push(error))
  page.on('console', (msg) => {
    if (msg.type() === 'warning') failures.push(msg.text())
  })
  await page.setViewportSize({ width, height: 860 })
  await page.route('**/*', async (route) => {
    const req = route.request()
    const url = new URL(req.url())
    try {
      assert.equal(url.origin, origin)
      if (url.pathname === '/')
        return route.fulfill({
          contentType: 'text/html',
          body: `<!doctype html><html lang="${lang}" data-theme="${theme}"><head><meta charset="utf-8"/><meta name="viewport" content="width=device-width,initial-scale=1"/><link href="/app.css" rel="stylesheet"></head><body><main id="main" tabindex="-1"></main><script>window.fixture=${JSON.stringify(model.state)}</script><script src="/app.js"></script></body></html>`,
        })
      if (url.pathname === '/app.js') return route.fulfill({ contentType: 'text/javascript', body: js })
      if (url.pathname === '/app.css') return route.fulfill({ contentType: 'text/css', body: css })
      if (url.pathname === '/favicon.ico') return route.fulfill({ status: 204 })
      assert.ok(url.pathname.startsWith('/api/v1/'))
      assert.equal(req.headers()['x-workspace'], model.state.workspace)
      const path = url.pathname.slice('/api/v1'.length)
      if (model.fail?.(path)) return route.fulfill({ status: 503, json: { error: 'unavailable' } })
      if (model.deny?.(path)) return route.fulfill({ status: 403, json: { error: 'denied' } })
      const body = req.postDataJSON()
      if ((body && model.conflict?.(path, body)) || (!body && model.expired?.(path, url.searchParams)))
        return route.fulfill({ status: 409, json: { error: 'state changed' } })
      const result = await model.data(path, url.searchParams, body, req.method())
      if (model.interrupt?.(path)) return route.abort()
      await route.fulfill({ json: result })
    } catch (err) {
      failures.push(err)
      await route.abort()
    }
  })
  await page.goto(origin + '/' + hash)
  await page.locator('.svc h1').waitFor()
  return { page, model }
}

async function layout(page, label) {
  const overflow = await page.evaluate(() => ({
    body: document.documentElement.scrollWidth - innerWidth,
    main: document.querySelector('main').scrollWidth - document.querySelector('main').clientWidth,
    elements: Array.from(
      document.querySelectorAll('.svc :is(button,h1,h2,label,header,article,ul,nav,section,aside)'),
    )
      .filter((e) => e.getBoundingClientRect().width > 0 && e.scrollWidth > e.clientWidth + 2)
      .map((e) => e.tagName + '.' + e.className + ' ' + e.scrollWidth + '/' + e.clientWidth),
  }))
  if (output)
    await page.screenshot({ path: join(output, label + '.png'), fullPage: true, animations: 'disabled' })
  assert.deepEqual(overflow, { body: 0, main: 0, elements: [] }, label + ' ' + JSON.stringify(overflow))
}

async function wizard(ctx) {
  const { page, model } = await open(ctx, { empty: true })
  await pick(page, 'Add Infrastructure').focus()
  await page.keyboard.press('Enter')
  await field(page, 'What can you access?').selectOption('domain')
  await page.getByText(/domain alone gives no log access/).waitFor()
  assert.equal(model.calls.filter((c) => c.body).length, 0)
  await field(page, 'What can you access?').selectOption('live')
  await pick(page, 'Review connection').click()
  await field(page, 'Service name').fill('Магазин')
  await field(page, 'API · application · app · app-1').check()
  await field(page, 'Linux server · linux · linux-1').check()
  await layout(page, 'setup')
  assert.ok(await pick(page, 'Connect sources').isDisabled())
  await page.getByLabel(/I have permission/).check()
  await pick(page, 'Connect sources').click()
  await pick(page, 'Send test request').waitFor()
  assert.equal(model.services[0].name, 'Магазин')
  assert.deepEqual(
    model.services[0].sources.map((s) => [s.id, s.trusted_request_id]),
    [
      ['nginx', true],
      ['app', true],
      ['linux', false],
    ],
  )
  assert.equal(model.activity.length, 0)
  await pick(page, 'Send test request').click()
  await pick(page, 'Inspect record').click()
  await heading(page, 'Event context').waitFor()
  await pick(page, 'Follow request').click()
  await page.locator('.svc-records li').nth(1).waitFor()
  assert.equal(await field(page, 'Request ID').inputValue(), requestID)
  await pick(page, 'Overview').click()
  await pick(page, 'Open incident').waitFor()
  assert.equal(await page.locator('.svc-metrics dd').first().textContent(), '1')
  await layout(page, 'overview')
  await page.locator('.svc-chart button').last().click()
  await page.locator('.svc-records li').first().waitFor()
  const latest = model.calls.filter((c) => c.path.endsWith('/events')).at(-1)
  assert.equal(latest.params.from, '2026-01-14T11:55:00Z')
  assert.equal(latest.params.to, now)
  await pick(page, 'Resume live').click()
  await field(page, 'HTTP status').fill('401')
  await pick(page, 'Apply filters').click()
  await page.getByText('status=401', { exact: true }).waitFor()
  await page.getByText('Saved searches', { exact: false }).click()
  await field(page, 'Search name').fill('Refusals')
  await pick(page, 'Save filters').click()
  await pick(page, 'Reset to live').click()
  await page.getByText('Saved searches', { exact: false }).click()
  await pick(page, 'Refusals').click()
  assert.equal(await field(page, 'HTTP status').inputValue(), '401')
  await pick(page, 'Pause live updates').click()
  await page.locator('.svc-records li button').first().click()
  await pick(page, 'Open incident').click()
  await page.getByRole('dialog').getByText('Application records confirm denied sign-ins.').waitFor()
  assert.equal(
    await page.getByRole('dialog').getByRole('link').getAttribute('href'),
    '#services?workspace=svc-lab&service=shop&case=' + id,
  )
  await page.keyboard.press('Escape')
  await page.getByRole('dialog').waitFor({ state: 'detached' })
  assert.equal(await field(page, 'HTTP status').inputValue(), '401')
  await heading(page, 'Event context').waitFor()
  await layout(page, 'context')
  await pick(page, 'Notifications').click()
  await field(page, 'Minimum severity').selectOption('medium')
  await field(page, 'Send incident updates').check()
  await pick(page, 'Save route').click()
  await page.getByText(/Routing on/).waitFor()
  await pick(page, 'Send test notification').click()
  await pick(page, 'Acknowledge').click()
  await page.getByText(/Acknowledged by owner/).waitFor()
  assert.equal(model.deliveries.length, 1)
  assert.equal(model.route.min_severity, 'medium')
  await layout(page, 'notification')
  await pick(page, 'Infrastructure').click()
  const source = page.getByRole('article', { name: 'nginx', exact: true })
  await pick(source, 'Pause reader').click()
  await pick(source, 'Resume').click()
  await pick(source, 'Pause reader').waitFor()
  model.services[0].sources[0].reason = 'file_changed'
  await pick(page, 'Refresh services').click()
  await pick(source, 'Review rotation').click()
  await pick(source, 'Confirm and read from start').click()
  await pick(source, 'Review rotation').waitFor({ state: 'hidden' })
  await pick(source, 'Revoke source').click()
  await pick(source, 'Cancel').click()
  assert.notEqual(model.services[0].sources[0].status, 'revoked')
  await pick(source, 'Revoke source').click()
  await pick(source, 'Confirm revocation').click()
  await source.getByText('Revoked', { exact: true }).waitFor()
  assert.equal(model.calls.filter((c) => c.path.endsWith('/revoke')).length, 1)
  assert.ok(!JSON.stringify(await page.evaluate(() => Object.entries(localStorage))).includes(requestID))
  await page.close()
}

async function mobile(ctx) {
  const { page, model } = await open(ctx, { role: 'viewer', lang: 'ru', theme: 'light', width: 390 })
  await pick(page, 'Открыть инцидент').waitFor()
  assert.equal(await pick(page, 'Добавить инфраструктуру').count(), 0)
  await layout(page, 'overview-ru-mobile')
  await pick(page, 'Открыть инцидент').click()
  await page
    .getByRole('dialog')
    .getByText(/сигнал по отказам входа/)
    .waitFor()
  await layout(page, 'incident-ru-mobile')
  await page.keyboard.press('Escape')
  await page.getByRole('combobox', { name: 'Раздел сервиса', exact: true }).selectOption('logs')
  const mobileRow = page.locator('.svc-records li button').first()
  await mobileRow.waitFor()
  const inside = async (locator) =>
    locator.evaluate((n) => {
      const r = n.getBoundingClientRect()
      return r.top >= 0 && r.bottom <= innerHeight
    })
  assert.ok(await inside(mobileRow), 'first record should fit on a 390 px screen')
  const filters = pick(page, 'Фильтры')
  await filters.focus()
  await page.keyboard.press('Space')
  assert.equal(await filters.getAttribute('aria-expanded'), 'true')
  await field(page, 'Код HTTP').fill('401')
  await pick(page, 'Применить фильтры').click()
  await mobileRow.waitFor()
  assert.equal(await filters.getAttribute('aria-expanded'), 'false')
  assert.ok(await filters.evaluate((n) => document.activeElement === n))
  assert.ok(await inside(mobileRow))
  await mobileRow.click()
  await heading(page, 'Контекст записи').waitFor()
  await page.locator('.svc-context .svc-values').waitFor()
  assert.ok(await inside(page.locator('.svc-context h3').first()))
  await layout(page, 'logs-ru-mobile')
  await page
    .getByRole('combobox', { name: 'Раздел сервиса', exact: true })
    .selectOption('infrastructure')
  await page.getByText(/Менять источники/).waitFor()
  assert.equal(await pick(page, 'Отозвать источник').count(), 0)
  await layout(page, 'infrastructure-ru-mobile')
  await field(page, 'Сервис').selectOption('second')
  await page.getByText(/За этот период запросов HTTP нет/).waitFor()
  assert.equal(await page.getByText('Application records confirm denied sign-ins.').count(), 0)
  await page.setViewportSize({ width: 1920, height: 1080 })
  await layout(page, 'overview-ru-wide')
  assert.equal(model.calls.filter((c) => c.body).length, 0)
  await page.close()
}

async function fileImport(ctx) {
  const { page, model } = await open(ctx, { empty: true, width: 390 })
  await pick(page, 'Add Infrastructure').click()
  await field(page, 'What can you access?').selectOption('import')
  assert.equal(await page.locator('.svc-prepare').count(), 0)
  await pick(page, 'Review connection').click()
  await page.getByText(/A single \/ matches only the root/).waitFor()
  await field(page, 'Service name').fill('Notes')
  await field(page, 'Service ID').fill('notes')
  await field(page, 'Resource alias').fill('proxy-1')
  await layout(page, 'import-mobile')
  await page.getByLabel(/I have permission/).check()
  await pick(page, 'Register file source').click()
  const input = field(page, 'Sanitized JSONL')
  const choose = (record) =>
    input.setInputFiles({
      name: 'input.jsonl',
      mimeType: 'application/jsonl',
      buffer: Buffer.from(JSON.stringify(record)),
    })
  const record = { ts: now, method: 'GET', route: '/', status: 200, request_time: 0.012 }
  await choose({ ...record, additional: 'not-for-delivery' })
  await page.getByText(/Check line 1/).waitFor()
  assert.equal(model.calls.filter((c) => c.path.endsWith('/import')).length, 0)
  await choose(record)
  assert.equal(await pick(page, 'Import reviewed records').isDisabled(), true)
  model.fail = (path) => path.endsWith('/import')
  await page.getByLabel(/removed secrets/).check()
  await pick(page, 'Import reviewed records').click()
  await page.getByText(/Imports require a new confirmation/).waitFor()
  assert.equal(await page.getByLabel(/removed secrets/).isChecked(), false)
  assert.equal(await pick(page, 'Import reviewed records').isDisabled(), true)
  model.fail = undefined
  await page.getByLabel(/removed secrets/).check()
  await pick(page, 'Import reviewed records').click()
  await page.getByText(/Accepted 1/).waitFor()
  assert.equal(model.calls.filter((c) => c.path.endsWith('/import')).length, 1)
  assert.ok(!JSON.stringify(model.calls).includes('not-for-delivery'))
  await page.close()
}

async function preparedExports(ctx) {
  for (const format of ['docker', 'cloudtrail']) {
    const cloud = format === 'cloudtrail'
    const { page, model } = await open(ctx, { empty: true, width: cloud ? 1366 : 390 })
    const wizard = page.locator('.svc-setup')
    await pick(page, 'Add Infrastructure').click()
    await page.getByRole('radio', { name: cloud ? /AWS CloudTrail export/ : /Docker export/ }).check()
    await field(page, 'What can you access?').selectOption('import')
    const guide = wizard.locator('.svc-prepare')
    await guide.locator('summary').press('Enter')
    const review =
      'bluesoc prepare-export -format ' +
      format +
      ' -file "$PWD/' +
      (cloud ? 'audit.json.gz' : 'containers.jsonl') +
      '"'
    assert.deepEqual(await guide.locator('pre').allTextContents(), [
      review,
      review + ' -out "$PWD/ready.jsonl" -confirm REVIEW_SHA256',
    ])
    assert.equal(await guide.getByRole('link').count(), 0)
    assert.equal((await guide.innerText()).includes('-refs'), cloud)
    await guide.getByText('docs/service-input-exports.md', { exact: true }).waitFor()
    await layout(page, format + '-local-guide')
    assert.equal(model.calls.filter((c) => c.body).length, 0)
    await pick(page, 'Review connection').click()
    await field(page, 'Service name').fill('Prepared export')
    await field(page, 'Service ID').fill('files')
    await field(page, 'Resource alias').fill('node-1')
    assert.equal(await page.getByLabel(/gateway replaces/).count(), 0)
    await wizard.getByText('Accepted format and data scope', { exact: true }).click()
    const data = await wizard.locator('pre').first().textContent()
    assert.ok(data.includes(cloud ? '"eventCategory":"Management"' : '"timeNano":'))
    await layout(page, format + '-setup')
    await field(page, 'Source ID').fill('example-app')
    await page.getByLabel(/I have permission/).check()
    await pick(page, 'Register file source').click()
    await page.getByText(/reserved for training/).waitFor()
    assert.equal(model.calls.filter((c) => c.body).length, 0)
    await field(page, 'Source ID').fill(format + '-file')
    await page.getByLabel(/I have permission/).check()
    await pick(page, 'Register file source').click()
    await page.getByText('Prepare a file locally', { exact: true }).waitFor()
    const file = field(page, 'Sanitized JSONL')
    const attach = (line) =>
      file.setInputFiles({
        name: 'reviewed.jsonl',
        mimeType: 'application/jsonl',
        buffer: Buffer.from(line),
      })
    await attach(data.slice(0, -1) + ',"private":"discard"}')
    await page.getByText(/Check line 1/).waitFor()
    assert.equal(model.calls.filter((c) => c.path.endsWith('/import')).length, 0)
    await attach(data)
    await page.getByLabel(/removed secrets/).check()
    await pick(page, 'Import reviewed records').click()
    await page.getByText(/Accepted 1/).waitFor()
    const source = model.services[0].sources[0]
    assert.equal(source.trusted_request_id, false)
    assert.equal(source.format, format)
    assert.deepEqual(model.calls.find((c) => c.path.endsWith('/import')).body, { data })
    const ref = 'a2'.repeat(16)
    const attrs = cloud
      ? {
          cloud_service: 'iam.amazonaws.com',
          action: 'UpdateRole',
          outcome: 'unconfirmed',
          region: 'us-east-1',
          actor_ref: ref,
          resource_ref: 'b1'.repeat(16),
          identity_type: 'AssumedRole',
          read_only: false,
        }
      : { container_ref: ref, action: 'start' }
    model.activity.push({
      ...entry('files', format, 1),
      kind: cloud ? 'cloud_management' : 'container_start',
      attrs: {
        ...attrs,
        service: 'files',
        environment: 'production',
        resource: 'node-1',
        source_id: source.id,
        reader: format + '/1',
      },
    })
    if (cloud) await pick(page, 'Log Explorer').click()
    else await page.getByRole('combobox', { name: 'Service tools', exact: true }).selectOption('logs')
    await page.locator('.svc-records li button').first().click()
    if (cloud) await page.getByText('Outcome unconfirmed', { exact: true }).waitFor()
    await pick(page, cloud ? 'Follow actor' : 'Follow container').click()
    const key = cloud ? 'actor_ref' : 'container_ref'
    await page.getByText(key + '=' + ref, { exact: true }).waitFor()
    await page.locator('.svc-records li button').first().waitFor()
    assert.equal(model.calls.filter((c) => c.path.endsWith('/events')).at(-1).params[key], ref)
    if (!cloud) await pick(page, 'Filters').click()
    await page.getByText('Export actions and references', { exact: true }).click()
    await field(page, 'Export action').fill(attrs.action)
    if (cloud) await field(page, 'AWS region').fill('us-east-1')
    await pick(page, 'Apply filters').click()
    await page.locator('.svc-records li button').first().waitFor()
    const params = model.calls.filter((c) => c.path.endsWith('/events')).at(-1).params
    assert.equal(params.action, attrs.action)
    assert.equal(params.region, attrs.region)
    await layout(page, format + '-logs')
    await page.close()
  }
}

async function access(ctx) {
  const { page } = await open(ctx, { disabled: true })
  await pick(page, 'Add Infrastructure').click()
  await field(page, 'Workspace ID').fill('training')
  await pick(page, 'Create workspace svc-training').click()
  await page.waitForFunction(() => window.entered === 'svc-training')
  await page.close()
  const { page: scoped, model } = await open(ctx, {
    hash: '#services?workspace=svc-lab&service=shop&case=' + id,
  })
  await scoped.getByRole('dialog').getByText('Application records confirm denied sign-ins.').waitFor()
  await pick(scoped, 'Investigate').click()
  await scoped.waitForFunction(() => window.opened?.[1] === 'Cases' && window.refreshed === 'svc-lab')
  await scoped.keyboard.press('Escape')
  model.fail = (path) => path === '/services/shop'
  await pick(scoped, 'Refresh services').click()
  await scoped.getByText(/Service data is unavailable/).waitFor()
  assert.equal(await scoped.locator('.svc-metrics').count(), 0)
  model.fail = undefined
  await pick(scoped, 'Retry').click()
  await heading(scoped, 'Incidents').waitFor()
  await pick(scoped, 'Overview').click()
  await pick(scoped, 'Open incident').waitFor()
  model.deny = (path) => path === '/services'
  await pick(scoped, 'Refresh services').click()
  await scoped.waitForFunction(() => window.revoked === true)
  await scoped.close()
}

async function openPlan(page) {
  await pick(page, 'Open incident').click()
  await pick(page, 'Review protection').click()
  await heading(page, 'Login rate limit').waitFor()
}

async function confirm(page, name) {
  await pick(page, name).click()
  const dialog = page.getByRole('dialog')
  assert.equal(await pick(dialog, 'Confirm decision').isDisabled(), true)
  await dialog.getByLabel(/I confirm this exact action/).check()
  await pick(dialog, 'Confirm decision').click()
  await dialog.waitFor({ state: 'detached' })
}

async function twoRoles(ctx) {
  const shared = gatewayFixture()
  const { page: analyst } = await open(ctx, { role: 'analyst', shared, width: 1440 })
  await openPlan(analyst)
  assert.equal(await pick(analyst, 'Check in observation mode').count(), 0)
  await pick(analyst, 'Propose limit').click()
  await analyst.keyboard.press('Escape')
  assert.equal(shared.writes.length, 0)
  await confirm(analyst, 'Propose limit')
  await analyst.getByText('Awaiting approval', { exact: true }).waitFor()
  assert.equal(await pick(analyst, 'Approve and apply').count(), 0)
  assert.equal(shared.gateway.mode, 'observe')
  await layout(analyst, 'proposal')
  await analyst.close()
  const { page } = await open(ctx, { role: 'approver', shared, width: 1440 })
  await openPlan(page)
  assert.equal(await pick(page, 'Check in observation mode').count(), 0)
  assert.equal(await pick(page, 'Propose limit').count(), 0)
  await pick(page, 'Approve and apply').click()
  await page.getByLabel(/I confirm this exact action/).check()
  const changed = page.getByText(/proposal, access or policy changed/)
  shared.proposal.revision = '2'
  await changed.waitFor({ timeout: 10000 })
  assert.equal(await pick(page, 'Confirm decision').isDisabled(), true)
  assert.equal(shared.writes.length, 1)
  await page.keyboard.press('Escape')
  await confirm(page, 'Approve and apply')
  await heading(page, 'Limit verified · Магазин').waitFor()
  await page.getByText('REJECTED', { exact: true }).waitFor()
  await heading(page, 'Measured effect · /api/login').waitFor()
  assert.deepEqual(
    await page.getByRole('row').filter({ hasText: '/api/orders' }).locator('td').allTextContents(),
    ['—', '75% (3/4)'],
  )
  await layout(page, 'active')
  assert.equal(shared.writes.length, 2)
  assert.equal(shared.writes[1].body.revision, '2')
  await confirm(page, 'Roll back limit')
  await heading(page, 'Observation restored · Магазин').waitFor()
  await page.getByText('REJECTED_DRY_RUN', { exact: true }).waitFor()
  assert.deepEqual(
    shared.writes.map((x) => [x.role, x.action]),
    [
      ['analyst', 'propose'],
      ['approver', 'approve'],
      ['approver', 'rollback'],
    ],
  )
  await layout(page, 'restored')
  shared.gateway.mode = 'conflict'
  await pick(page, 'Check state').click()
  await heading(page, 'Policy conflict · Магазин').waitFor()
  await page.getByText(/The previous limit may remain active after expiry/).waitFor()
  assert.equal(await pick(page, 'Roll back limit').count(), 0)
  await page.getByRole('combobox', { name: 'Service', exact: true }).selectOption('second')
  await pick(page, 'Active protection').click()
  await heading(page, 'Observation only').waitFor()
  assert.equal(shared.writes.length, 3)
  await page.close()
}

async function interrupted(ctx) {
  const { page, model } = await open(ctx, { width: 390 })
  await openPlan(page)
  await confirm(page, 'Propose limit')
  await page.getByText('Awaiting approval', { exact: true }).waitFor()
  model.interrupt = (path) => path.endsWith('/protection/approve')
  await confirm(page, 'Approve and apply')
  await page.getByText(/receipt did not arrive/).waitFor()
  assert.equal(model.shared.writes.length, 2)
  assert.ok(await pick(page, 'Roll back limit').isDisabled())
  model.shared.gateway.verified = false
  await pick(page, 'Read state again').click()
  await heading(page, 'Unconfirmed · Магазин').waitFor()
  assert.equal(await pick(page, 'Roll back limit').count(), 0)
  await layout(page, 'unconfirmed-mobile')
  model.shared.gateway.verified = true
  await pick(page, 'Check state').click()
  await heading(page, 'Limit verified · Магазин').waitFor()
  assert.equal(await pick(page, 'Check in observation mode').count(), 0)
  await confirm(page, 'Roll back limit')
  await heading(page, 'Observation restored · Магазин').waitFor()
  assert.equal(model.shared.writes.length, 3)
  await page.close()
}

async function observation(ctx) {
  const { page, model } = await open(ctx, { role: 'admin' })
  await pick(page, 'Active protection').click()
  await page.getByText(/No transition checks yet/).waitFor()
  assert.equal(model.shared.writes.length, 0)
  await pick(page, 'Check in observation mode').click()
  await page.getByText(/Checks completed/).waitFor()
  await page.getByText('REJECTED_DRY_RUN', { exact: true }).waitFor()
  assert.equal(model.shared.gateway.mode, 'observe')
  assert.equal(model.shared.proposal, undefined)
  assert.deepEqual(model.shared.writes, [{ role: 'admin', action: 'observe', body: {} }])
  assert.equal(await pick(page, 'Approve and apply').count(), 0)
  model.services[0].sources[1].status = 'paused'
  await pick(page, 'Refresh services').click()
  await pick(page, 'Check in observation mode').waitFor({ state: 'detached' })
  await page.close()
}

async function reportAndRegression(ctx) {
  const { page, model } = await open(ctx)
  await pick(page, 'Infrastructure').click()
  await page.getByText('Test the workflow', { exact: true }).click()
  await pick(page, 'Load normal activity').click()
  await page.getByText('Normal activity · Accepted 10', { exact: true }).waitFor()
  for (const name of ['example-app', 'example-nginx']) {
    const row = page.getByRole('article', { name, exact: true })
    await row.getByText(/Synthetic exercise/).waitFor()
    assert.equal(await row.locator('input[type=file]').count(), 0)
    await pick(row, 'Revoke source').click()
    await row.getByText(/prevents rerunning/).waitFor()
    await pick(row, 'Cancel').click()
  }
  await pick(page, 'Load sign-in refusals').click()
  await page.getByText('Sign-in refusals · Accepted 12', { exact: true }).waitFor()
  assert.deepEqual(
    model.calls.filter((c) => c.path.endsWith('/exercise')).map((c) => c.body.set),
    ['control', 'incident'],
  )
  await pick(page, 'Open incident').click()
  await page.getByText('Regression test', { exact: true }).click()
  await page.getByText('Expected matches · 1 · Expected exclusions · 1').waitFor()
  await page.getByText(/Live detection also pairs proxy and application records/).waitFor()
  await pick(page, 'Save regression test').click()
  await pick(page, 'Try a nonmatching draft').click()
  await page.getByText(/Missed/).waitFor()
  await pick(page, 'Run saved rule').click()
  await page.getByText('Passed', { exact: true }).waitFor()
  await pick(page, 'Review sanitized export').click()
  await pick(page, 'Download bundle').waitFor()
  await pick(page, 'Close dialog').click()
  await pick(page, 'Incident report').click()
  await heading(page, 'Incident report').waitFor()
  await page.getByText('Synthetic records only.').waitFor()
  await layout(page, 'report')
  await page.getByText('Training requests included in these totals · 1').waitFor()
  await page.getByText(/Evidence references/).click()
  await pick(page, eventID(2)).click()
  await page.locator('.svc-context .svc-values').getByText(eventID(2), { exact: true }).waitFor()
  assert.equal(await heading(page, 'Incident report').count(), 0)
  await pick(page, 'Back to report').click()
  await heading(page, 'Incident report').waitFor()
  await pick(page, eventID(2)).waitFor()
  assert.equal(model.calls.filter((c) => c.path.endsWith('/report')).length, 1)
  const ready = page.waitForEvent('download')
  await pick(page, 'Download report JSON').click()
  const download = await ready
  assert.equal(download.suggestedFilename(), 'blue-soc-shop-' + id + '.json')
  const reader = await download.createReadStream()
  let text = ''
  for await (const chunk of reader) text += chunk
  const report = JSON.parse(text)
  assert.equal(report.workspace, workspace)
  assert.equal(report.service, 'shop')
  assert.equal(report.incident.id, id)
  assert.equal(report.incident.owner, 'assigned')
  assert.ok(!text.includes(file.owner))
  assert.ok(!text.includes(file.notes[0]))
  assert.ok(!text.includes(requestID))
  await download.delete()
  await page.close()
}

async function linkedEvidence(ctx) {
  const { page, model } = await open(ctx, { role: 'viewer' })
  await page.getByText('Training requests included in these totals · 1').waitFor()
  await heading(page, 'Gateway decisions · 1 / 1').waitFor()
  await page.locator('.svc-groups button').filter({ hasText: 'PASSED' }).click()
  await page.locator('.svc-records li').first().waitFor()
  assert.equal(await page.locator('.svc-records li').count(), 1)
  assert.equal(model.calls.filter((c) => c.path.endsWith('/events')).at(-1).params.decision, 'PASSED')
  await page.locator('.svc-records li button').first().click()
  await pick(page, 'Open incident').click()
  await pick(page, 'Inspect trigger record').click()
  const direct = page.getByRole('link', { name: 'Open record in a new tab' })
  const href = await direct.getAttribute('href')
  assert.equal(href, '#services?workspace=svc-lab&service=shop&event=' + encodeURIComponent(eventID(2)))
  await pick(page, 'Back to incident').focus()
  await page.keyboard.press('Escape')
  await page.getByRole('dialog').waitFor()
  await pick(page.getByRole('dialog'), 'Close').click()
  await page.getByText('decision=PASSED', { exact: true }).waitFor()
  await heading(page, 'Paused').waitFor()
  assert.match(await direct.getAttribute('href'), new RegExp(encodeURIComponent(eventID(1)) + '$'))
  await page.evaluate((href) => (location.hash = href), href)
  await page.locator('.svc-context .svc-values').getByText(eventID(2), { exact: true }).waitFor()
  assert.deepEqual(model.calls.filter((c) => c.params.context).at(-1).params, { context: eventID(2) })
  await pick(page, 'Close').click()
  assert.equal(new URL(page.url()).hash, '#services')
  await page.getByRole('button', { name: /^Incidents/ }).click()
  assert.equal(
    model.calls.some((c) => c.path.endsWith('/rules')),
    false,
  )
  await page.getByText('Detection rules', { exact: true }).click()
  await page.locator('.svc-rule > summary').first().click()
  await page.getByText('Normal sign-in outcomes.').waitFor()
  await layout(page, 'detection')
  assert.ok(
    !JSON.stringify(await page.evaluate(() => Object.entries(localStorage))).includes(eventID(2)),
  )
  assert.ok(!model.calls.some((c) => c.body))
  await page.close()

  const mobile = await open(ctx, { role: 'viewer', lang: 'ru', theme: 'light', width: 390, hash: href })
  await mobile.page.locator('.svc-context .svc-values').getByText(eventID(2), { exact: true }).waitFor()
  await layout(mobile.page, 'direct-ru')
  await mobile.page.locator('.svc-tools select').selectOption('incidents')
  await mobile.page.getByText('Правила обнаружения', { exact: true }).click()
  await mobile.page.locator('.svc-rule > summary').first().click()
  await mobile.page
    .locator('.svc-rule')
    .first()
    .getByText('Когда не сработает', { exact: true })
    .waitFor()
  await mobile.page.locator('.svc-rule > summary').last().click()
  await mobile.page.getByText('A future definition.').waitFor()
  await layout(mobile.page, 'detection-ru')
  await mobile.page.close()
}

async function connectedFleet(ctx) {
  const { page, model } = await open(ctx, { fleet: true, role: 'admin' })
  const linux = model.services[0].sources.find((s) => s.format === 'linux')
  linux.status = 'offline'
  linux.reason = 'fleet_source_degraded'
  await pick(page, 'Refresh services').click()
  await pick(page, 'Infrastructure').click()
  const source = page.getByRole('article', { name: 'linux', exact: true })
  await source.getByText(/Fleet reader/).waitFor()
  await source.getByText(/approved log or process in Fleet/).waitFor()
  assert.equal(await pick(source, 'Review rotation').count(), 0)
  linux.reason = 'fleet_source_changed'
  await pick(page, 'Refresh services').click()
  await source.getByText(/register a new source ID/).waitFor()
  await pick(source, 'View logs').click()
  const event = entry('shop', 'linux', 5)
  event.kind = 'service_failed'
  event.attrs = {
    service: 'shop',
    environment: 'production',
    resource: 'linux-1',
    source_id: 'linux',
    reader: 'linux/1',
    unit: 'shop.service',
  }
  model.activity.push(event)
  await pick(page, 'Refresh services').click()
  await page.locator('.svc-records li button').filter({ hasText: 'shop.service' }).click()
  await page.locator('.svc-context .svc-values').getByText('shop.service', { exact: true }).waitFor()
  assert.ok(!model.calls.some((c) => c.body))
  await page.close()
}

try {
  const ctx = await browser.newContext({ serviceWorkers: 'block', reducedMotion: 'reduce' })
  try {
    for (const test of [
      caseAssignment,
      caseReopening,
      caseConflict,
      caseAuthority,
      effectIntervals,
      nextSite,
      sharedProxy,
      matchingNames,
      monitorWithoutLogs,
      routeApproval,
      routeScope,
      routeLimits,
      localSetup,
      localConsent,
      localResults,
      localFreshness,
      intervalNavigation,
      setupInstructions,
      serviceIdentity,
      storagePolicy,
      storageConflicts,
      storageReadOnly,
      evidenceReturn,
      apiTimeline,
      apiScope,
      analysisEvidence,
      modelChoice,
      storageProblems,
      keyboardTriage,
      notificationPreview,
      notificationConflict,
      notificationPause,
      deliveryHistory,
      deliveryFollow,
      deliveryWait,
      deliveryScope,
      referencedIncident,
      relatedPages,
      relatedScope,
      shiftHandoff,
      shiftNavigation,
      shiftScope,
      casePages,
      tuneThresholds,
      staleComparison,
      regressionReview,
      retryDelivery,
      liveWindow,
      liveRecovery,
      linkedEvidence,
      connectedFleet,
      fileConsent,
      fileScope,
      fileStatus,
      fileEvidence,
      reportAndRegression,
      reportLocale,
      wizard,
      mobile,
      fileImport,
      preparedExports,
      edgeImport,
      edgeRecords,
      edgeReport,
      edgeOnly,
      exportIntervals,
      pairGuide,
      sourceHistory,
      coverageHistory,
      sourceReadOnly,
      sourceDelayed,
      atomicSetup,
      atomicMany,
      atomicImport,
      atomicReview,
      atomicLimits,
      atomicUnconfirmed,
      documentedPair,
      currentPair,
      receiptBounds,
      receiptFocus,
      access,
      observation,
      twoRoles,
      interrupted,
    ]) {
      await test(ctx, { open, pick, layout, failedDelivery })
      assert.deepEqual(failures, [])
      console.log('PASS synthetic service console', test.name)
    }
  } catch (error) {
    if (output)
      for (const page of ctx.pages())
        await page.screenshot({ path: join(output, 'failure.png'), fullPage: true })
    console.error(failures)
    throw error
  } finally {
    await ctx.close()
  }
} finally {
  await browser.close()
}

function serviceFeed() {
  let hold = Promise.withResolvers()
  const feed = {
    revision: 'a'.repeat(64),
    window: { from: start, to: now },
    respond(params) {
      assert.ok([...params.keys()].every((k) => ['since', 'minutes'].includes(k)))
      const hint = () => ({ ...feed.window, revision: feed.revision })
      if (!params.has('since')) return hint()
      assert.equal(params.get('since'), feed.revision)
      return new Promise((done) =>
        hold.resolve(() => {
          hold = Promise.withResolvers()
          done(hint())
        }),
      )
    },
    async held() {
      let timer
      try {
        return await Promise.race([
          hold.promise,
          new Promise((_, reject) => {
            timer = setTimeout(
              () => reject(new Error('Missing or overlapping service subscription')),
              4000,
            )
          }),
        ])
      } finally {
        clearTimeout(timer)
      }
    },
  }
  return feed
}

async function liveWindow(ctx) {
  const feed = serviceFeed()
  const { page, model } = await open(ctx, { feed, role: 'viewer' })
  const pages = () => model.calls.filter((c) => c.path === '/services/shop/events')
  const hints = () => model.calls.filter((c) => c.path === '/services/shop/changes')
  await page.locator('.svc-groups button').filter({ hasText: 'PASSED' }).click()
  await page.locator('.svc-records li').first().waitFor()
  const send = await feed.held()
  assert.deepEqual(
    hints().map((h) => h.params),
    [{ minutes: '15' }, { minutes: '15', since: 'a'.repeat(64) }],
  )
  assert.equal(pages().length, 1)
  // The detail window stays stale. Only the hint includes this accepted row.
  const row = entry('shop', 'nginx', 10)
  row.ts = '2026-01-14T12:00:00.123456789Z'
  model.activity.unshift(row)
  feed.revision = 'b'.repeat(64)
  feed.window = { from: '2026-01-14T11:45:01.000000000Z', to: '2026-01-14T12:00:00.999999999Z' }
  send()
  const visible = page.locator('[data-event-id="' + row.id + '"]')
  await visible.waitFor()
  assert.deepEqual(pages().at(-1).params, { ...feed.window, decision: 'PASSED' })
  const afterPause = await feed.held()
  assert.equal(pages().length, 2)
  const cancelled = page.waitForEvent('requestfailed', {
    predicate: (r) => r.url().includes('/changes?'),
  })
  await pick(page, 'Pause live updates').click()
  await heading(page, 'Paused').waitFor()
  await visible.waitFor()
  await cancelled
  const late = entry('shop', 'nginx', 11)
  model.activity.unshift(late)
  feed.revision = 'c'.repeat(64)
  afterPause()
  await page.evaluate(
    () => new Promise((resolve) => requestAnimationFrame(() => requestAnimationFrame(resolve))),
  )
  assert.equal(await page.locator('[data-event-id="' + late.id + '"]').count(), 0)
  assert.equal(hints().length, 3)
  await pick(page, 'Resume live').click()
  await page.locator('[data-event-id="' + late.id + '"]').waitFor()
  assert.equal(hints().at(-1).params.since, undefined)
  assert.equal(pages().at(-1).params.decision, 'PASSED')
  const afterExit = await feed.held()
  await pick(page, 'Overview').click()
  afterExit()
  await heading(page, 'Live traffic').waitFor()
  assert.equal(hints().length, 5)
  assert.ok(!model.calls.some((c) => c.body))
  await page.close()
}

async function liveRecovery(ctx) {
  const feed = serviceFeed()
  const { page, model } = await open(ctx, { feed, role: 'viewer' })
  model.fail = (path) => path.endsWith('/changes')
  await pick(page, 'Open logs').click()
  await page.getByText(/Live updates are delayed/).waitFor()
  await page.locator('.svc-records li').first().waitFor()
  model.fail = undefined
  await pick(page, 'Refresh services').click()
  await page.getByText(/Live updates are delayed/).waitFor({ state: 'hidden' })
  const send = await feed.held()
  const late = entry('shop', 'nginx', 12)
  late.ts = '2026-01-14T12:00:00.456789123Z'
  model.activity.unshift(late)
  feed.revision = 'e'.repeat(64)
  feed.window = { from: '2026-01-14T11:45:00.456789123Z', to: late.ts }
  model.fail = (path) => path.endsWith('/changes')
  send()
  const current = page.locator('[data-event-id="' + late.id + '"]')
  await current.waitFor()
  await page.getByText(/Live updates are delayed/).waitFor()
  await current.waitFor()
  assert.deepEqual(model.calls.filter((c) => c.path.endsWith('/events')).at(-1).params, feed.window)
  await pick(page, 'Overview').click()
  model.fail = undefined
  const before = model.calls.filter((c) => c.path.endsWith('/events')).length
  model.deny = (path) => path.endsWith('/changes')
  await pick(page, 'Open logs').click()
  await page.waitForFunction(() => window.revoked === true)
  assert.equal(model.calls.filter((c) => c.path.endsWith('/events')).length, before)
  await page.close()
}

async function regressionReview(ctx) {
  const { page, model } = await open(ctx, { role: 'analyst', width: 390 })
  await pick(page, 'Open incident').click()
  const regression = page.getByText('Regression test', { exact: true })
  await regression.click()
  const submit = pick(page, 'Save regression test')
  await page.getByText('Expected matches · 1 · Expected exclusions · 1').waitFor()
  const conflicts = []
  model.conflict = (path, body) => {
    assert.ok(path.endsWith('/regression'))
    conflicts.push(body)
    return true
  }
  await submit.click()
  await page.getByText(/The evidence changed before saving/).waitFor()
  assert.deepEqual(conflicts, [{ snapshot: 'ab'.repeat(32) }])
  assert.equal(await submit.isDisabled(), true)
  model.conflict = undefined
  model.test.snapshot = 'cd'.repeat(32)
  model.test.negative.push(eventID(3))
  await pick(page, 'Review current evidence').click()
  await page.getByText('Expected matches · 1 · Expected exclusions · 2').waitFor()
  assert.equal(model.calls.filter((c) => c.path.endsWith('/regression') && c.body).length, 0)
  await submit.click()
  await page.getByText(/Saved test ·/).waitFor()
  assert.deepEqual(
    model.calls.filter((c) => c.path.endsWith('/regression') && c.body).map((c) => c.body),
    [{ snapshot: model.test.snapshot }],
  )
  model.test.snapshot = 'changed'
  await regression.click()
  await regression.click()
  await page.getByText(/Saved test ·/).waitFor()
  await pick(page, 'Run saved rule').click()
  await page.getByText('Passed', { exact: true }).waitFor()
  await layout(page, 'analyst-regression-mobile')
  await page.close()
}

function failedDelivery(change = {}) {
  return {
    id: 'f'.repeat(64),
    receiver: 'test-inbox',
    kind: 'incident',
    case_id: id,
    rule: 'auth_denials',
    route: '/api/login',
    severity: 'high',
    status: 'failed',
    reason: 'receiver_busy',
    retryable: true,
    retry_count: 0,
    attempts: 4,
    created_at: now,
    accepted_at: '',
    acknowledged_at: '',
    ...change,
  }
}

async function retryDelivery(ctx) {
  const { page, model } = await open(ctx, { role: 'admin', width: 390 })
  model.route.enabled = true
  const incident = failedDelivery()
  model.deliveries.push(
    incident,
    failedDelivery({ id: 'c'.repeat(64), kind: 'test', case_id: '', retryable: false }),
  )
  const tool = page.getByRole('combobox', { name: 'Service tools', exact: true })
  await tool.selectOption('notifications')
  await page.getByText(/send a new test notification/).waitFor()
  const initiate = pick(page, 'Review retry')
  const dialog = page.getByRole('dialog')
  const confirm = pick(dialog, 'Confirm retry')
  await initiate.click()
  await dialog.getByText(incident.id, { exact: true }).waitFor()
  await page.keyboard.press('Escape')
  assert.ok(!model.calls.some((c) => c.body))
  await initiate.click()
  await layout(page, 'retry-review-mobile')
  incident.attempts = 8
  incident.retry_count = 1
  await dialog.getByText(/delivery changed or can no longer be retried/).waitFor({ timeout: 8000 })
  assert.ok(await confirm.isDisabled())
  await pick(dialog, 'Cancel').click()
  assert.ok(!model.calls.some((c) => c.body))
  const conflicts = []
  model.conflict = (path, body) => {
    assert.ok(path.endsWith('/notifications/retry'))
    conflicts.push(body)
    return true
  }
  await initiate.click()
  await confirm.click()
  await page.getByText(/delivery or incident changed/).waitFor()
  assert.deepEqual(conflicts, [{ id: incident.id, attempts: 8 }])
  assert.ok(await initiate.isDisabled())
  model.conflict = undefined
  incident.attempts = 12
  incident.retry_count = 2
  await pick(page, 'Refresh deliveries').click()
  await initiate.click()
  await dialog.getByText('3 / 3', { exact: true }).waitFor()
  await confirm.click()
  await page.getByText(/retry request was recorded/).waitFor()
  await page.getByText('Queued', { exact: true }).waitFor()
  assert.deepEqual(
    model.calls.filter((c) => c.body).map((c) => c.body),
    [{ id: incident.id, attempts: 12 }],
  )
  assert.equal(incident.retry_count, 3)
  assert.equal(await initiate.count(), 0)
  assert.ok(!incident.acknowledged_at && !incident.accepted_at)
  await page.close()

  const readOnly = await open(ctx, { role: 'analyst' })
  readOnly.model.deliveries.push(failedDelivery({ kind: 'recovery' }))
  await pick(readOnly.page, 'Notifications').click()
  await readOnly.page.getByText('Delivery failed', { exact: true }).waitFor()
  assert.equal(await pick(readOnly.page, 'Review retry').count(), 0)
  assert.equal(await pick(readOnly.page, 'Acknowledge').count(), 0)
  assert.ok(!readOnly.model.calls.some((c) => c.body))
  await readOnly.page.close()
}

async function reportLocale(ctx) {
  const { page, model } = await open(ctx, {
    role: 'viewer',
    lang: 'ru',
    theme: 'light',
    width: 390,
    hash: '#services?workspace=' + workspace + '&service=shop&case=' + id,
  })
  await pick(page, 'Отчёт по инциденту').click()
  await heading(page, 'Отчёт по инциденту').waitFor()
  await page.getByText('Расследование', { exact: true }).waitFor()
  await page.getByText('Назначен', { exact: true }).waitFor()
  await page.getByText(/В выборку входят учебные записи/).waitFor()
  await page.getByText(/Наблюдение неполное/).waitFor()
  await page.getByText('A future limitation.', { exact: true }).first().waitFor()
  await page.getByText(/Начато расследование.*Текст остаётся в деле/).waitFor()
  await page.getByText('Ручная отмена', { exact: true }).waitFor()
  await page.getByText('Идентификаторы меры и версий', { exact: true }).click()
  await page.getByText('policy-3', { exact: true }).waitFor()
  const receipts = page
    .locator('section')
    .filter({ has: heading(page, 'Доставка уведомлений') })
    .last()
  const counts = await receipts.locator('dl dd').allTextContents()
  assert.deepEqual(counts, ['2', '2', '1', '0'])
  await receipts.getByText('Хронология доставки').click()
  await receipts.getByText(/Подтверждено · shift-a/).waitFor()
  await layout(page, 'report-ru-mobile')
  const data = model.data
  model.data = (path, params, body) => {
    const value = data(path, params, body)
    if (path.endsWith('/report'))
      return { ...value, operation: { ...value.operation, case_id: 'case-' + 'f'.repeat(24) } }
    return value
  }
  await pick(page, 'Сформировать заново').click()
  await page.getByText(/Отчёт недоступен в выбранном сервисе/).waitFor()
  assert.equal(await pick(page, 'Скачать отчёт JSON').count(), 0)
  assert.equal(await heading(page, 'Доставка уведомлений').count(), 0)
  assert.equal(await heading(page, 'История решений').count(), 0)
  assert.ok(!model.calls.some((c) => c.body))
  await page.close()
}
