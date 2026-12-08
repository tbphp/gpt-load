export function nearestFutureInstant(
  instants: readonly (number | undefined)[],
  nowMs: number,
): number | undefined {
  let nearest: number | undefined
  for (const instant of instants) {
    if (instant !== undefined && instant > nowMs && (nearest === undefined || instant < nearest)) {
      nearest = instant
    }
  }
  return nearest
}
