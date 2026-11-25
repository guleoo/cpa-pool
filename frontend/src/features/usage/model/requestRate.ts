export function formatRequestRate(records: number, total: number): string {
  if (total <= 0 || records <= 0) return '0.00%'
  if (records >= total) return '100.00%'
  const hundredths = Math.min(9999, Math.floor(records * 10000 / total))
  return hundredths === 0 ? '<0.01%' : `${(hundredths / 100).toFixed(2)}%`
}
