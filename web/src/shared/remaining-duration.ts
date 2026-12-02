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

export function formatRemainingDuration(milliseconds: number, locale: string): string {
  void locale
  const minutes = Math.max(0, Math.ceil(milliseconds / 60000))
  const hours = Math.floor(minutes / 60)
  const duration =
    hours >= 24
      ? ([
          [Math.floor(hours / 24), 'day'],
          [hours % 24, 'hour'],
        ] as const)
      : hours > 0
        ? ([
            [hours, 'hour'],
            [minutes % 60, 'minute'],
          ] as const)
        : ([[minutes, 'minute']] as const)
  return duration
    .filter(([value]) => value > 0 || minutes === 0)
    .map(([value, unit]) => `${value}${{ day: 'd', hour: 'h', minute: 'm' }[unit]}`)
    .join(' ')
}
