import assert from 'node:assert/strict'
import test from 'node:test'

import { formatRemainingDuration, nearestFutureInstant } from '../src/shared/remaining-duration.ts'

test('the next reset credit countdown skips expired and undated credits', () => {
  const now = Date.UTC(2026, 11, 1)
  const minute = 60_000
  const next = now + 45 * minute
  const later = now + 200 * minute
  const expirations = [undefined, later, now - minute, next]

  assert.equal(
    formatRemainingDuration(nearestFutureInstant(expirations, now) - now, 'en-US'),
    '45m',
  )
  assert.equal(
    formatRemainingDuration(nearestFutureInstant(expirations, next) - next, 'en-US'),
    '2h 35m',
  )
  assert.equal(nearestFutureInstant(expirations, later), undefined)
})

test('the countdown keeps the quota window format down to the last minute', () => {
  assert.equal(formatRemainingDuration(183_600_000, 'en-US'), '2d 3h')
  assert.equal(formatRemainingDuration(1_000, 'en-US'), '1m')
})
