export interface WindowUsageForecastMetrics {
  requests: number
  tokens: number
  cost: number
}

export interface WindowUsageForecast extends WindowUsageForecastMetrics {
  basis: 'quota' | 'previous'
}

const isUsableMetrics = (
  metrics: WindowUsageForecastMetrics | null | undefined,
): metrics is WindowUsageForecastMetrics =>
  metrics !== null &&
  metrics !== undefined &&
  Number.isFinite(metrics.requests) &&
  metrics.requests >= 0 &&
  Number.isFinite(metrics.tokens) &&
  metrics.tokens >= 0 &&
  Number.isFinite(metrics.cost) &&
  metrics.cost >= 0

const hasUsage = (metrics: WindowUsageForecastMetrics): boolean =>
  metrics.requests > 0 || metrics.tokens > 0 || metrics.cost > 0

const roundForecastCost = (value: number): number => {
  const scaled = value * 100
  return Number.isFinite(scaled) ? Math.round(scaled) / 100 : value
}

// The window capacity T comes from the backend estimator, the single source
// that plan budgets (T × share) also use. Requests and tokens are scaled by the
// same factor as the cost. Once a window is exhausted, extra credits can keep
// the credential usable at 0% remaining; that spend is not quota, so the cycle
// total is capped at T.
const capacityForecast = (
  capacityCost: number,
  current: WindowUsageForecastMetrics | null,
  exhausted: boolean,
): WindowUsageForecast => {
  let ratio = current && current.cost > 0 ? capacityCost / current.cost : 0
  if (exhausted) ratio = Math.min(1, ratio)
  const scale = (value: number): number =>
    exhausted
      ? Math.round(value * ratio)
      : Math.max(value, Math.round(value * ratio))
  return {
    requests: current ? scale(current.requests) : 0,
    tokens: current ? scale(current.tokens) : 0,
    cost: roundForecastCost(capacityCost),
    basis: 'quota',
  }
}

export const estimateWindowUsage = (input: {
  usedPercent: number | null
  current: WindowUsageForecastMetrics | null
  previous?: WindowUsageForecastMetrics | null
  // Window capacity T in USD from the backend estimator.
  capacityCost?: number | null
}): WindowUsageForecast | null => {
  const hasCurrentUsage =
    isUsableMetrics(input.current) && hasUsage(input.current)
  const exhausted =
    input.usedPercent !== null &&
    Number.isFinite(input.usedPercent) &&
    input.usedPercent >= 100
  const capacity = input.capacityCost
  if (
    typeof capacity === 'number' &&
    Number.isFinite(capacity) &&
    capacity > 0
  ) {
    return capacityForecast(
      capacity,
      hasCurrentUsage ? input.current : null,
      exhausted,
    )
  }
  // No capacity yet (no usage this cycle, or the window ran out before one was
  // estimated): the previous cycle stands in.
  if (isUsableMetrics(input.previous)) {
    return { ...input.previous, basis: 'previous' }
  }
  return null
}
