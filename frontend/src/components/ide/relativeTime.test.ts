import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

const MINUTE = 60_000
const HOUR = 60 * MINUTE
const DAY = 24 * HOUR

const timeZones = [
  { zone: 'UTC', january: 0 },
  { zone: 'America/Los_Angeles', january: 480 },
  { zone: 'Asia/Kathmandu', january: -345 },
  { zone: 'Pacific/Kiritimati', january: -840 },
]

/** Loads the module after the time zone is set, because its formatters keep the zone they start with. */
async function loadIn(zone: string) {
  vi.stubEnv('TZ', zone)
  vi.resetModules()
  return import('./relativeTime')
}

/** An ISO timestamp for a wall-clock time in the current time zone. Months count from 1. */
function local(year: number, month: number, day: number, hour = 0, minute = 0, second = 0): string {
  return new Date(year, month - 1, day, hour, minute, second).toISOString()
}

/** The short date a user of this machine's locale sees for a calendar day. */
function shortDate(year: number, month: number, day: number): string {
  return new Intl.DateTimeFormat(undefined, {
    month: 'short',
    day: 'numeric',
    year: 'numeric',
    timeZone: 'UTC',
  }).format(Date.UTC(year, month - 1, day))
}

beforeEach(() => {
  vi.useFakeTimers()
})

afterEach(() => {
  vi.useRealTimers()
  vi.unstubAllEnvs()
})

describe.each(timeZones)('in $zone', ({ zone, january }) => {
  let relativeTime: typeof import('./relativeTime')

  beforeEach(async () => {
    relativeTime = await loadIn(zone)
  })

  it('runs in the requested time zone', () => {
    expect(new Date(2026, 0, 15).getTimezoneOffset()).toBe(january)
  })

  describe('formatRelativeTime', () => {
    const now = new Date('2026-08-20T12:00:00.000Z')
    const ago = (ms: number) =>
      relativeTime.formatRelativeTime(new Date(now.getTime() - ms).toISOString())

    beforeEach(() => {
      vi.setSystemTime(now)
    })

    it('shows elapsed time for timestamps under a week old', () => {
      expect(ago(30_000)).toBe('Just now')
      expect(ago(5 * MINUTE)).toBe('5m ago')
      expect(ago(3 * HOUR)).toBe('3h ago')
      expect(ago(2 * DAY)).toBe('2d ago')
      expect(ago(7 * DAY - 1)).toBe('6d ago')
    })

    it('falls back to the local short date for timestamps a week or older', () => {
      expect(relativeTime.formatRelativeTime(local(2026, 8, 1, 0, 0, 1))).toBe(
        shortDate(2026, 8, 1),
      )
      expect(relativeTime.formatRelativeTime(local(2026, 8, 1, 23, 59, 59))).toBe(
        shortDate(2026, 8, 1),
      )
    })
  })

  describe('formatExactTime', () => {
    it('shows the local date and time', () => {
      const wallClock = new Intl.DateTimeFormat(undefined, {
        dateStyle: 'medium',
        timeStyle: 'medium',
        timeZone: 'UTC',
      }).format(Date.UTC(2026, 7, 1, 12, 34, 56))
      expect(relativeTime.formatExactTime(local(2026, 8, 1, 12, 34, 56))).toBe(wallClock)
    })
  })

  describe('formatDateGroup', () => {
    it.each([
      ['just after midnight', [0, 0, 1]],
      ['at midday', [12, 0, 0]],
      ['just before midnight', [23, 59, 59]],
    ] as const)('groups by local calendar day %s', (_label, [hour, minute, second]) => {
      vi.setSystemTime(local(2026, 8, 20, hour, minute, second))

      expect(relativeTime.formatDateGroup(local(2026, 8, 20))).toBe('Today')
      expect(relativeTime.formatDateGroup(local(2026, 8, 20, 23, 59, 59))).toBe('Today')
      expect(relativeTime.formatDateGroup(local(2026, 8, 19, 23, 59, 59))).toBe('Yesterday')
      expect(relativeTime.formatDateGroup(local(2026, 8, 19))).toBe('Yesterday')
      expect(relativeTime.formatDateGroup(local(2026, 8, 18, 23, 59, 59))).toBe(
        shortDate(2026, 8, 18),
      )
    })
  })

  it('returns a placeholder for an invalid timestamp', () => {
    expect(relativeTime.formatRelativeTime('not-a-date')).toBe('Unknown')
    expect(relativeTime.formatExactTime('not-a-date')).toBe('Unknown')
    expect(relativeTime.formatDateGroup('not-a-date')).toBe('Unknown')
  })
})

describe('formatDateGroup across daylight saving changes in America/Los_Angeles', () => {
  it.each([
    { change: 'the 23-hour day', month: 3, day: 8, hours: 23 },
    { change: 'the 25-hour day', month: 11, day: 1, hours: 25 },
  ])('counts $change as one calendar day', async ({ month, day, hours }) => {
    const { formatDateGroup } = await loadIn('America/Los_Angeles')
    const start = new Date(2026, month - 1, day)
    const next = new Date(2026, month - 1, day + 1)
    expect(next.getTime() - start.getTime()).toBe(hours * HOUR)

    vi.setSystemTime(local(2026, month, day, 23, 59, 59))
    expect(formatDateGroup(local(2026, month, day))).toBe('Today')
    expect(formatDateGroup(local(2026, month, day - 1, 23, 59, 59))).toBe('Yesterday')

    vi.setSystemTime(local(2026, month, day + 1, 0, 0, 1))
    expect(formatDateGroup(local(2026, month, day))).toBe('Yesterday')
    expect(formatDateGroup(local(2026, month, day, 23, 59, 59))).toBe('Yesterday')
    const twoDaysBefore = new Date(2026, month - 1, day - 1)
    expect(formatDateGroup(twoDaysBefore.toISOString())).toBe(
      shortDate(2026, twoDaysBefore.getMonth() + 1, twoDaysBefore.getDate()),
    )
  })
})
