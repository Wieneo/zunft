<script lang="ts">
	import type { LimitChange } from '#lib/api/client.js';
	import { formatTime } from '#lib/format.js';

	// The limit on model calls at once over the last 24 hours, as a step line, with the hard
	// cap as a dashed reference and night hours as a faint band.
	let {
		limits,
		since,
		now,
		current,
		night,
		timeZone
	}: {
		limits: LimitChange[];
		since: string;
		now: number;
		current: { limit: number; hardCap: number } | null;
		night: string; // "22:00-06:00"
		timeZone: string;
	} = $props();

	type Step = { t: number; limit: number; hardCap: number; reason: string; at: string };

	const start = $derived(new Date(since).getTime());

	// One step per change, clipped to the window, extended to now with the current state.
	const steps = $derived.by((): Step[] => {
		const out: Step[] = limits.map((l) => ({
			t: Math.max(new Date(l.at).getTime(), start),
			limit: l.limit,
			hardCap: l.hardCap,
			reason: l.reason,
			at: l.at
		}));
		if (current && out.length > 0) {
			const last = out[out.length - 1];
			if (last.limit !== current.limit || last.hardCap !== current.hardCap) {
				out.push({ ...last, t: now, limit: current.limit, hardCap: current.hardCap });
			}
		}
		return out;
	});

	let width = $state(640);
	const height = 220;
	const m = { top: 12, right: 92, bottom: 26, left: 30 };
	const plotW = $derived(Math.max(120, width - m.left - m.right));
	const plotH = height - m.top - m.bottom;

	const yMax = $derived(Math.max(2, ...steps.map((s) => Math.max(s.limit, s.hardCap))));
	const x = (t: number) => m.left + ((t - start) / (now - start)) * plotW;
	const y = (v: number) => m.top + plotH - (v / yMax) * plotH;
	const yTicks = $derived(
		Array.from(
			{ length: Math.floor(yMax / (yMax > 8 ? 2 : 1)) + 1 },
			(_, i) => i * (yMax > 8 ? 2 : 1)
		)
	);
	const xTicks = $derived.by(() => {
		const out: number[] = [];
		const d = new Date(start);
		d.setMinutes(0, 0, 0);
		d.setHours(d.getHours() + 1);
		while (d.getTime() < now) {
			if (d.getHours() % (plotW < 360 ? 6 : 3) === 0) out.push(d.getTime());
			d.setHours(d.getHours() + 1);
		}
		return out;
	});

	function stepPath(key: 'limit' | 'hardCap'): string {
		if (steps.length === 0) return '';
		let d = `M${x(steps[0].t)},${y(steps[0][key])}`;
		for (let i = 1; i < steps.length; i++) {
			d += `H${x(steps[i].t)}V${y(steps[i][key])}`;
		}
		return d + `H${x(now)}`;
	}
	const limitPath = $derived(stepPath('limit'));
	const capPath = $derived(stepPath('hardCap'));
	const areaPath = $derived(steps.length ? `${limitPath}V${y(0)}H${x(steps[0].t)}Z` : '');

	// Night bands, in the configured time zone, sampled every five minutes.
	const nightBands = $derived.by(() => {
		const [from, to] = night.split('-').map((s) => {
			const [h, mm] = s.split(':').map(Number);
			return h * 60 + mm;
		});
		const opts: Intl.DateTimeFormatOptions = {
			hour: '2-digit',
			minute: '2-digit',
			hourCycle: 'h23'
		};
		let fmt: Intl.DateTimeFormat;
		try {
			fmt = new Intl.DateTimeFormat('en-GB', { ...opts, timeZone: timeZone || undefined });
		} catch {
			fmt = new Intl.DateTimeFormat('en-GB', opts); // unknown zone: the browser's
		}
		const isNight = (t: number) => {
			const [h, mm] = fmt.format(t).split(':').map(Number);
			const mins = h * 60 + mm;
			return from <= to ? mins >= from && mins < to : mins >= from || mins < to;
		};
		const bands: { a: number; b: number }[] = [];
		for (let t = start; t < now; t += 5 * 60_000) {
			if (!isNight(t)) continue;
			const last = bands[bands.length - 1];
			if (last && last.b === t) last.b = Math.min(t + 5 * 60_000, now);
			else bands.push({ a: t, b: Math.min(t + 5 * 60_000, now) });
		}
		return bands;
	});

	// Hover and keyboard: the step in force at a point in time.
	let hoverT = $state<number | null>(null);
	const hovered = $derived.by(() => {
		if (hoverT === null) return null;
		let s: Step | null = null;
		for (const st of steps) if (st.t <= hoverT) s = st;
		return s ? { t: hoverT, step: s } : null;
	});
	function onMove(e: PointerEvent) {
		const r = (e.currentTarget as SVGElement).getBoundingClientRect();
		const px = e.clientX - r.left;
		if (px < m.left || px > m.left + plotW) {
			hoverT = null;
			return;
		}
		hoverT = start + ((px - m.left) / plotW) * (now - start);
	}
	function onKey(e: KeyboardEvent) {
		if (steps.length === 0) return;
		const points = steps.map((s) => s.t);
		let i = hoverT === null ? points.length - 1 : points.findLastIndex((t) => t <= hoverT!);
		if (e.key === 'ArrowLeft') i = Math.max(0, i - (hoverT === null ? 0 : 1));
		else if (e.key === 'ArrowRight') i = Math.min(points.length - 1, i + 1);
		else return;
		e.preventDefault();
		hoverT = points[i];
	}
	const last = $derived(steps.length ? steps[steps.length - 1] : null);
</script>

<div class="flex flex-col gap-3">
	<div class="flex flex-wrap items-center gap-x-5 gap-y-1 text-sm text-muted-foreground">
		<span class="flex items-center gap-2">
			<svg width="18" height="4" aria-hidden="true">
				<line
					x1="1"
					y1="2"
					x2="17"
					y2="2"
					stroke="var(--primary)"
					stroke-width="2"
					stroke-linecap="round"
				/>
			</svg>Limit (adaptive)
		</span>
		<span class="flex items-center gap-2">
			<svg width="18" height="4" aria-hidden="true">
				<line
					x1="1"
					y1="2"
					x2="17"
					y2="2"
					stroke="#8a94a3"
					stroke-width="2"
					stroke-dasharray="4 3"
				/>
			</svg>Hard cap
		</span>
		<span class="flex items-center gap-2">
			<span class="h-3 w-4 rounded-sm bg-[#eef2f6]" aria-hidden="true"></span>Night
		</span>
	</div>

	<div class="relative" bind:clientWidth={width}>
		{#if steps.length === 0}
			<p class="py-16 text-center text-sm text-muted-foreground">
				No data yet: the worker with the model proxy hasn't started.
			</p>
		{:else}
			<!-- Focusable and hoverable on purpose: arrow keys step through the changes, as the pointer does. -->
			<!-- svelte-ignore a11y_no_noninteractive_tabindex, a11y_no_noninteractive_element_interactions -->
			<svg
				{width}
				{height}
				role="img"
				aria-label="Model calls allowed at once over the last 24 hours. Use the arrow keys to step through changes."
				tabindex="0"
				class="block outline-none focus-visible:ring-2 focus-visible:ring-ring/50"
				onpointermove={onMove}
				onpointerleave={() => (hoverT = null)}
				onkeydown={onKey}
				onblur={() => (hoverT = null)}
			>
				{#each nightBands as b (b.a)}
					<rect x={x(b.a)} y={m.top} width={x(b.b) - x(b.a)} height={plotH} fill="#eef2f6" />
				{/each}
				{#each yTicks as v (v)}
					<line
						x1={m.left}
						x2={m.left + plotW}
						y1={y(v)}
						y2={y(v)}
						stroke="#e2e7ed"
						stroke-width="1"
					/>
					<text
						x={m.left - 8}
						y={y(v)}
						dy="0.32em"
						text-anchor="end"
						class="fill-muted-foreground text-xs"
					>
						{v}
					</text>
				{/each}
				{#each xTicks as t (t)}
					<text x={x(t)} y={height - 6} text-anchor="middle" class="fill-muted-foreground text-xs">
						{formatTime(new Date(t))}
					</text>
				{/each}
				<path d={areaPath} fill="var(--primary)" fill-opacity="0.1" />
				<path d={capPath} fill="none" stroke="#8a94a3" stroke-width="2" stroke-dasharray="4 3" />
				<path
					d={limitPath}
					fill="none"
					stroke="var(--primary)"
					stroke-width="2"
					stroke-linejoin="round"
					stroke-linecap="round"
				/>
				{#if last}
					<circle
						cx={x(now)}
						cy={y(last.limit)}
						r="4"
						fill="var(--primary)"
						stroke="var(--card)"
						stroke-width="2"
					/>
					<text
						x={x(now) + 10}
						y={y(last.limit)}
						dy="0.32em"
						class="fill-foreground text-xs font-medium"
					>
						Limit {last.limit}
					</text>
					{#if last.hardCap !== last.limit}
						<text
							x={x(now) + 10}
							y={y(last.hardCap)}
							dy="0.32em"
							class="fill-muted-foreground text-xs"
						>
							Cap {last.hardCap}
						</text>
					{/if}
				{/if}
				{#if hovered}
					<line
						x1={x(hovered.t)}
						x2={x(hovered.t)}
						y1={m.top}
						y2={m.top + plotH}
						stroke="#5b6573"
						stroke-width="1"
					/>
					<circle
						cx={x(hovered.t)}
						cy={y(hovered.step.limit)}
						r="4"
						fill="var(--primary)"
						stroke="var(--card)"
						stroke-width="2"
					/>
				{/if}
			</svg>
			{#if hovered}
				<div
					class="pointer-events-none absolute top-2 z-10 flex min-w-44 flex-col gap-1 rounded-md border bg-popover px-3 py-2 text-xs shadow-md"
					style:left="{Math.min(x(hovered.t) + 12, width - 190)}px"
				>
					<span class="text-muted-foreground">{formatTime(new Date(hovered.t))}</span>
					<span class="flex items-center gap-2">
						<svg width="12" height="4" aria-hidden="true">
							<line x1="1" y1="2" x2="11" y2="2" stroke="var(--primary)" stroke-width="2" />
						</svg>
						<strong class="text-sm">{hovered.step.limit}</strong>
						<span class="text-muted-foreground">calls at once</span>
					</span>
					<span class="flex items-center gap-2">
						<svg width="12" height="4" aria-hidden="true">
							<line
								x1="1"
								y1="2"
								x2="11"
								y2="2"
								stroke="#8a94a3"
								stroke-width="2"
								stroke-dasharray="3 2"
							/>
						</svg>
						<strong class="text-sm">{hovered.step.hardCap}</strong>
						<span class="text-muted-foreground">hard cap</span>
					</span>
					<span class="text-muted-foreground">
						Since {formatTime(hovered.step.at)}: {hovered.step.reason}
					</span>
				</div>
			{/if}
		{/if}
	</div>
</div>
