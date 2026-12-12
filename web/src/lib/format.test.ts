import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { formatDuration, formatMs, formatTokens, shortAge, timeAgo } from '#lib/format.js';

describe('timeAgo', () => {
	const now = new Date('2026-06-10T12:00:00Z');
	const ago = (seconds: number) => new Date(now.getTime() - seconds * 1000).toISOString();

	beforeEach(() => {
		vi.useFakeTimers();
		vi.setSystemTime(now);
	});
	afterEach(() => vi.useRealTimers());

	it('says just now under 45 seconds, in either direction', () => {
		expect(timeAgo(ago(10))).toBe('just now');
		expect(timeAgo(ago(-10))).toBe('just now');
	});

	it('counts minutes, hours and days from the clock', () => {
		expect(timeAgo(ago(180))).toBe('3 minutes ago');
		expect(timeAgo(ago(2 * 3600))).toBe('2 hours ago');
		expect(timeAgo(ago(86400))).toBe('yesterday');
		expect(timeAgo(ago(5 * 86400))).toBe('5 days ago');
	});

	it('reads a future time as in the future', () => {
		expect(timeAgo(ago(-3 * 3600))).toBe('in 3 hours');
	});

	it('takes an explicit now', () => {
		expect(timeAgo('2026-01-01T00:00:00Z', Date.parse('2026-01-01T00:10:00Z'))).toBe(
			'10 minutes ago'
		);
	});
});

describe('formatMs', () => {
	it('moves from milliseconds to seconds to minutes', () => {
		expect(formatMs(340)).toBe('340 ms');
		expect(formatMs(1200)).toBe('1.2 s');
		expect(formatMs(15_000)).toBe('15 s');
		expect(formatMs(120_000)).toBe('2 min');
	});
});

describe('formatTokens', () => {
	it('abbreviates thousands and millions', () => {
		expect(formatTokens(0)).toBe('0');
		expect(formatTokens(840)).toBe('840');
		expect(formatTokens(8400)).toBe('8.4k');
		expect(formatTokens(84_000)).toBe('84k');
		expect(formatTokens(1_200_000)).toBe('1.2M');
	});
});

describe('formatDuration', () => {
	const from = '2026-06-10T12:00:00Z';
	const at = (s: number) => new Date(Date.parse(from) + s * 1000).toISOString();

	it('writes seconds, minutes and hours', () => {
		expect(formatDuration(from, at(45))).toBe('45 s');
		expect(formatDuration(from, at(200))).toBe('3 min 20 s');
		expect(formatDuration(from, at(3900))).toBe('1 h 5 min');
	});

	it('measures up to now when the end is missing, and never goes negative', () => {
		expect(formatDuration(from, null, Date.parse(from) + 30_000)).toBe('30 s');
		expect(formatDuration(from, at(-30))).toBe('0 s');
	});
});

describe('shortAge', () => {
	const now = new Date('2026-06-10T12:00:00Z').getTime();
	const ago = (seconds: number) => new Date(now - seconds * 1000).toISOString();

	it('fits a table cell: now, minutes, hours, days', () => {
		expect(shortAge(ago(20), now)).toBe('now');
		expect(shortAge(ago(35 * 60), now)).toBe('35 m');
		expect(shortAge(ago(2 * 3600), now)).toBe('2 h');
		expect(shortAge(ago(3 * 86_400), now)).toBe('3 d');
	});

	it('never counts backwards for a clock that runs ahead', () => {
		expect(shortAge(ago(-120), now)).toBe('now');
	});
});
