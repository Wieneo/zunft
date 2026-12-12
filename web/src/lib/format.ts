const rtf = new Intl.RelativeTimeFormat('en', { numeric: 'auto' });

/** "just now", "3 minutes ago", "yesterday" … for a timestamp in the past. */
export function timeAgo(iso: string, now = Date.now()): string {
	const seconds = Math.round((new Date(iso).getTime() - now) / 1000);
	const abs = Math.abs(seconds);
	if (abs < 45) return 'just now';
	if (abs < 3600) return rtf.format(Math.round(seconds / 60), 'minute');
	if (abs < 86400) return rtf.format(Math.round(seconds / 3600), 'hour');
	return rtf.format(Math.round(seconds / 86400), 'day');
}

/** How long ago, in as little room as a table cell has: "now", "35 m", "2 h", "3 d". */
export function shortAge(iso: string, now = Date.now()): string {
	const seconds = Math.max(0, Math.round((now - new Date(iso).getTime()) / 1000));
	if (seconds < 60) return 'now';
	if (seconds < 3600) return `${Math.round(seconds / 60)} m`;
	if (seconds < 86_400) return `${Math.round(seconds / 3600)} h`;
	return `${Math.round(seconds / 86_400)} d`;
}

const dateTime = new Intl.DateTimeFormat('en-GB', { dateStyle: 'medium', timeStyle: 'short' });

export function formatDateTime(iso: string): string {
	return dateTime.format(new Date(iso));
}

/** A duration in milliseconds: "340 ms", "1.2 s", "2 min". */
export function formatMs(ms: number): string {
	if (ms < 1000) return `${Math.round(ms)} ms`;
	if (ms < 60_000) return `${(ms / 1000).toFixed(ms < 10_000 ? 1 : 0)} s`;
	return `${Math.round(ms / 60_000)} min`;
}

/** A token count: "840", "8.4k", "1.2M". */
export function formatTokens(n: number): string {
	if (n < 1000) return String(n);
	if (n < 1_000_000) return `${(n / 1000).toFixed(n < 10_000 ? 1 : 0)}k`;
	return `${(n / 1_000_000).toFixed(1)}M`;
}

const timeOnly = new Intl.DateTimeFormat('en-GB', { timeStyle: 'short' });
const clock = new Intl.DateTimeFormat('en-GB', { timeStyle: 'medium' });

/** A time with seconds, e.g. "09:41:07". */
export function formatClock(iso: string | Date): string {
	return clock.format(typeof iso === 'string' ? new Date(iso) : iso);
}

export function formatTime(iso: string | Date): string {
	return timeOnly.format(typeof iso === 'string' ? new Date(iso) : iso);
}

/** How long something took: "45 s", "3 min 20 s", "1 h 5 min". */
export function formatDuration(fromIso: string, toIso?: string | null, now = Date.now()): string {
	const seconds = Math.max(
		0,
		Math.round(((toIso ? new Date(toIso).getTime() : now) - new Date(fromIso).getTime()) / 1000)
	);
	if (seconds < 60) return `${seconds} s`;
	if (seconds < 3600) return `${Math.floor(seconds / 60)} min ${seconds % 60} s`;
	return `${Math.floor(seconds / 3600)} h ${Math.floor((seconds % 3600) / 60)} min`;
}
