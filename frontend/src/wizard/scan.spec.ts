// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at http://mozilla.org/MPL/2.0/.

import { describe, expect, test } from 'vitest'

import { databaseBuildDate, isDatabaseStale } from '@/wizard/scan'

const now = new Date('2026-03-10T12:00:00Z').getTime()

describe('scan database age', () => {
  test('does not warn at exactly five days or for a future build', () => {
    expect(isDatabaseStale(new Date('2026-03-05T12:00:00Z'), now)).toBe(false)
    expect(isDatabaseStale(new Date('2026-03-11T12:00:00Z'), now)).toBe(false)
  })

  test('warns immediately after five days', () => {
    expect(isDatabaseStale(new Date('2026-03-05T11:59:59.999Z'), now)).toBe(true)
  })

  test('does not treat a missing or invalid build date as stale', () => {
    expect(databaseBuildDate(undefined)).toBeUndefined()
    expect(databaseBuildDate('not a date')).toBeUndefined()
    expect(isDatabaseStale(new Date(NaN), now)).toBe(false)
  })
})
