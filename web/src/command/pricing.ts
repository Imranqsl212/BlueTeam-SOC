// Catalog rates are informational. They never make a route eligible, change
// the configured debit or turn an unpriced service into a free service.
export type Rates = { input_usd_per_token?: string; output_usd_per_token?: string }
const decimal = /^(?:0|[1-9][0-9]{0,9})(?:\.[0-9]{1,24})?$/
const tokens = /^(?:0|[1-9][0-9]{0,8})$/
const precision = 24

function amount(price: string | undefined, count: string): bigint | undefined {
  if (typeof price !== 'string' || !decimal.test(price) || !tokens.test(count)) return
  const [whole, fraction = ''] = price.split('.')
  return BigInt(whole + fraction.padEnd(precision, '0')) * BigInt(count)
}

function asUSD(value: bigint | undefined, ru: boolean) {
  if (value === undefined) return ru ? 'цена неизвестна' : 'price unavailable'
  const digits = value.toString().padStart(precision + 1, '0')
  const whole = digits.slice(0, -precision)
  const fraction = digits.slice(-precision).replace(/0+$/, '')
  return whole + (fraction ? (ru ? ',' : '.') + fraction : '') + ' USD'
}

export function modelCost(model: Rates, input: string, output: string, ru: boolean) {
  const a = amount(model.input_usd_per_token, input)
  const b = amount(model.output_usd_per_token, output)
  const inputRate = amount(model.input_usd_per_token, '1000000')
  const outputRate = amount(model.output_usd_per_token, '1000000')
  return {
    input: asUSD(inputRate, ru),
    output: asUSD(outputRate, ru),
    priced: inputRate !== undefined && outputRate !== undefined,
    valid: tokens.test(input) && tokens.test(output),
    total: a === undefined || b === undefined ? undefined : asUSD(a + b, ru),
  }
}

export function catalogAge(stamp: string, now: number) {
  const elapsed = now - Date.parse(stamp)
  if (!Number.isFinite(elapsed) || elapsed < -60_000) return 'unknown'
  return elapsed >= 86_400_000 ? 'stale' : 'recent'
}
