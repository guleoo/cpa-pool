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

// An exhausted window's cycle total is its capacity. Extra credits can keep the
// credential usable at 0% remaining, so usage past that point is not quota and
// must not grow the forecast. Requests and tokens are scaled to the capacity.
const exhaustedWindowForecast = (
  capacityCost: number,
  current: WindowUsageForecastMetrics | null,
): WindowUsageForecast => {
  const ratio =
    current && current.cost > 0 ? Math.min(1, capacityCost / current.cost) : 0
  return {
    requests: current ? Math.round(current.requests * ratio) : 0,
    tokens: current ? Math.round(current.tokens * ratio) : 0,
    cost: roundForecastCost(capacityCost),
    basis: 'quota',
  }
}

export const estimateWindowUsage = (input: {
  usedPercent: number | null
  current: WindowUsageForecastMetrics | null
  previous?: WindowUsageForecastMetrics | null
  // Window capacity in USD from the pool estimator, frozen at exhaustion.
  capacityCost?: number | null
}): WindowUsageForecast | null => {
  const hasCurrentUsage =
    isUsableMetrics(input.current) && hasUsage(input.current)
  const exhausted =
    input.usedPercent !== null &&
    Number.isFinite(input.usedPercent) &&
    input.usedPercent >= 100
  if (exhausted) {
    const capacity = input.capacityCost
    if (typeof capacity === 'number' && Number.isFinite(capacity) && capacity > 0) {
      return exhaustedWindowForecast(
        capacity,
        hasCurrentUsage ? input.current : null,
      )
    }
    // Without a capacity the current total may include credit usage past the
    // quota, so only the previous cycle can stand in.
    return isUsableMetrics(input.previous)
      ? { ...input.previous, basis: 'previous' }
      : null
  }
  const hasQuotaProgress =
    input.usedPercent !== null &&
    Number.isFinite(input.usedPercent) &&
    input.usedPercent > 0 &&
    input.usedPercent < 100
  if (
    hasCurrentUsage &&
    hasQuotaProgress &&
    input.current &&
    input.usedPercent !== null
  ) {
    const multiplier = 100 / input.usedPercent
    const forecast = {
      requests: Math.max(
        input.current.requests,
        Math.round(input.current.requests * multiplier),
      ),
      tokens: Math.max(
        input.current.tokens,
        Math.round(input.current.tokens * multiplier),
      ),
      cost: Math.max(
        input.current.cost,
        roundForecastCost(input.current.cost * multiplier),
      ),
      basis: 'quota',
    } satisfies WindowUsageForecast
    if (
      Number.isFinite(multiplier) &&
      Number.isFinite(forecast.requests) &&
      Number.isFinite(forecast.tokens) &&
      Number.isFinite(forecast.cost)
    ) {
      return forecast
    }
  }
  if (isUsableMetrics(input.previous)) {
    return { ...input.previous, basis: 'previous' }
  }
  return null
}
