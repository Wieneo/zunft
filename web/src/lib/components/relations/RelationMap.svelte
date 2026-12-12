<script lang="ts">
	import { untrack } from 'svelte';
	import { select } from 'd3-selection';
	import { zoom, zoomIdentity, type ZoomBehavior } from 'd3-zoom';
	import 'd3-transition';
	import Plus from '@lucide/svelte/icons/plus';
	import Minus from '@lucide/svelte/icons/minus';
	import Maximize from '@lucide/svelte/icons/maximize';
	import type { CatalogRepo, RepoLink } from '#lib/api/client.js';
	import { agentOf } from '#lib/agents.js';
	import { kindColor, linkKinds } from '#lib/relations.js';
	import { layoutMap, type MapLayout } from '#lib/relations-layout.js';

	// The map of repositories (D87), a bundled flow: every repository once and every link drawn,
	// flowing left to right; lines leaving a repository share a trunk that branches, and links that
	// run back to the left are dashed curves. The layout comes from the repositories and every link,
	// so filters only show and hide lines. Pointing at a repository (or tabbing to it) lights up its
	// links and fades the rest; clicking picks it, and the page shows what Zunft knows about it
	// beside the map. On a touch screen the first tap lights it up, the second picks it. A
	// repository carries the number of its open findings, and the agents at work in it right now.
	let {
		repos,
		links,
		allLinks,
		grouped = true,
		selected = null,
		agents = new Map(),
		onpick
	}: {
		repos: CatalogRepo[];
		/** The links to draw, filtered. */
		links: RepoLink[];
		/** Every link: the layout comes from these. */
		allLinks: RepoLink[];
		grouped?: boolean;
		/** The repository that is picked. */
		selected?: string | null;
		/** The roles of the runs that are on, by repository. */
		agents?: Map<string, string[]>;
		onpick: (id: string) => void;
	} = $props();

	const byId = $derived(new Map(repos.map((r) => [r.id, r])));

	let svg: SVGSVGElement | undefined = $state();
	let width = $state(0);
	let height = $state(0);
	let layout = $state<MapLayout | null>(null);
	let failed = $state('');
	let transform = $state({ x: 0, y: 0, k: 1 });
	let zoomer: ZoomBehavior<SVGSVGElement, unknown> | undefined;
	// Whether someone moved or zoomed the map: until then, it fits itself to the window.
	let moved = false;

	// The smallest zoom the map opens at: labels stay readable, the rest is a drag away.
	const readable = 0.8;
	const margin = 40;
	// The strip along the bottom the zoom controls take.
	const controls = 56;
	const font = 'Inter Variable, Inter, system-ui, sans-serif';

	let measure: CanvasRenderingContext2D | null = null;
	function textWidth(text: string): number {
		measure ??= document.createElement('canvas').getContext('2d');
		if (!measure) return text.length * 9;
		measure.font = `600 15px ${font}`;
		return measure.measureText(text).width;
	}

	// The fonts first: labels measured in a fallback font would be laid out at the wrong size.
	let fontsReady = $state(false);
	void document.fonts.ready.then(() => (fontsReady = true));

	// Laid out again only when the repositories, the grouping, the links between them, or the
	// window's width (by much) change.
	let laidOut = '';
	let run = 0;
	$effect(() => {
		if (!fontsReady || !width) return;
		const key = [
			grouped,
			Math.round(width / 320),
			repos.map((r) => r.id).join(','),
			allLinks.map((l) => `${l.from}>${l.to}:${l.kind}:${l.status === 'hidden'}`).join(',')
		].join('|');
		const input = {
			repos,
			links: allLinks,
			grouped,
			rowWidth: Math.max(width / readable - 2 * margin, 640)
		};
		untrack(() => {
			if (key === laidOut) return;
			laidOut = key;
			const mine = ++run;
			layoutMap({ ...input, measure: textWidth })
				.then((l) => {
					if (mine !== run) return;
					layout = l;
					failed = '';
					moved = false;
					requestAnimationFrame(() => showAll(false));
				})
				.catch((err: unknown) => {
					if (mine === run) failed = err instanceof Error ? err.message : String(err);
				});
		});
	});

	$effect(() => {
		if (!svg) return;
		const z = zoom<SVGSVGElement, unknown>()
			.scaleExtent([0.15, 2.5])
			.on('zoom', (e: { transform: { x: number; y: number; k: number }; sourceEvent: unknown }) => {
				transform = { x: e.transform.x, y: e.transform.y, k: e.transform.k };
				if (e.sourceEvent) moved = true;
			});
		select(svg).call(z).on('dblclick.zoom', null);
		zoomer = z;
		return () => {
			if (svg) select(svg).on('.zoom', null);
		};
	});

	/**
	 * Shows the whole map if it fits at a readable size; else it opens at that size, from the top
	 * left, and the rest is a drag away. All: fit everything, however small.
	 */
	function showAll(all = true) {
		if (!svg || !zoomer || !layout) return;
		const w = width,
			h = height - controls;
		let k = Math.min((w - 2 * margin) / layout.width, (h - 2 * margin) / layout.height, 1.25);
		if (!all) k = Math.max(k, readable);
		const x = layout.width * k + 2 * margin <= w ? (w - layout.width * k) / 2 : margin;
		const y = layout.height * k + 2 * margin <= h ? (h - layout.height * k) / 2 : margin;
		const t = zoomIdentity.translate(x, y).scale(k);
		const z = zoomer;
		const s = select(svg);
		if (all)
			s.transition()
				.duration(250)
				.call((sel) => z.transform(sel, t));
		else s.call((sel) => z.transform(sel, t));
	}

	// A new window size: fit again, unless someone moved the map.
	$effect(() => {
		void width;
		void height;
		untrack(() => {
			if (layout && !moved) showAll(false);
		});
	});

	function zoomBy(factor: number) {
		if (!svg || !zoomer) return;
		const z = zoomer;
		select(svg)
			.transition()
			.duration(150)
			.call((sel) => z.scaleBy(sel, factor));
	}

	// The links shown with the filters, and the unconfirmed ones among them.
	const shown = $derived(
		new Set(links.filter((l) => l.status !== 'hidden').map((l) => `${l.from}>${l.to}:${l.kind}`))
	);
	const unconfirmed = $derived(
		new Set(
			links.filter((l) => l.status === 'unconfirmed').map((l) => `${l.from}>${l.to}:${l.kind}`)
		)
	);

	// What's lit: the repository pointed at and what it's linked with.
	let pointed = $state<string | null>(null);
	const lit = $derived.by(() => {
		if (!pointed || !layout) return null;
		const s = new Set([pointed]);
		for (const e of [...layout.edges, ...layout.loops]) {
			if (!shown.has(e.key)) continue;
			if (e.from === pointed) s.add(e.to);
			if (e.to === pointed) s.add(e.from);
		}
		return s;
	});
	const mine = (e: { from: string; to: string }) => e.from === pointed || e.to === pointed;
	const picked = (e: { from: string; to: string }) => e.from === selected || e.to === selected;

	// A touch screen has no pointing: the first tap lights a repository up, the second opens it.
	let touch = false;
	function tap(id: string) {
		if (touch && pointed !== id) {
			pointed = id;
			return;
		}
		onpick(id);
	}

	const path = (pts: { x: number; y: number }[]) =>
		pts.map((p, i) => `${i ? 'L' : 'M'} ${p.x} ${p.y}`).join(' ');
	const curve = ([a, b, c, d]: { x: number; y: number }[]) =>
		`M ${a.x} ${a.y} C ${b.x} ${b.y}, ${c.x} ${c.y}, ${d.x} ${d.y}`;
</script>

<div bind:clientWidth={width} bind:clientHeight={height} class="relative size-full">
	<svg
		bind:this={svg}
		class="size-full touch-none select-none"
		role="group"
		aria-label="Map of {repos.length} repositories and {links.length} links; pick one by name above to see what Zunft knows about it"
		onpointerdown={(ev) => {
			touch = ev.pointerType === 'touch';
			// A tap on the background puts out what's lit.
			if (touch && ev.target === svg) pointed = null;
		}}
	>
		<defs>
			{#each linkKinds as k (k.kind)}
				<marker
					id="map-head-{k.kind}"
					viewBox="0 0 10 10"
					refX="9"
					refY="5"
					markerWidth="7"
					markerHeight="7"
					orient="auto-start-reverse"
				>
					<path d="M 0 0 L 10 5 L 0 10 z" fill={k.color} />
				</marker>
			{/each}
		</defs>
		{#if layout}
			<g transform="translate({transform.x} {transform.y}) scale({transform.k})">
				{#each layout.groups as g (g.id)}
					<rect x={g.x} y={g.y} width={g.w} height={g.h} rx="16" fill="#f1effc" />
					<text
						x={g.x + 20}
						y={g.y + 28}
						font-size="13"
						font-weight="600"
						fill="#5b587a"
						font-family={font}
					>
						{g.label}
					</text>
				{/each}
				<!-- Links at right angles; unconfirmed ones dotted. -->
				{#each layout.edges as e (e.key)}
					{#if shown.has(e.key)}
						<path
							d={path(e.points)}
							fill="none"
							stroke={kindColor(e.kind)}
							stroke-width={(lit && mine(e)) || picked(e) ? 2.75 : 1.75}
							stroke-dasharray={unconfirmed.has(e.key) ? '1.5 4' : undefined}
							stroke-linecap="round"
							stroke-linejoin="round"
							marker-end="url(#map-head-{e.kind})"
							opacity={lit && !mine(e) ? 0.1 : 1}
						/>
					{/if}
				{/each}
				<!-- Links that run back: dashed curves. -->
				{#each layout.loops as e (e.key)}
					{#if shown.has(e.key)}
						<path
							d={curve(e.points)}
							fill="none"
							stroke={kindColor(e.kind)}
							stroke-width={(lit && mine(e)) || picked(e) ? 2.75 : 2}
							stroke-dasharray={unconfirmed.has(e.key) ? '1.5 4' : '7 5'}
							stroke-linecap="round"
							marker-end="url(#map-head-{e.kind})"
							opacity={lit && !mine(e) ? 0.1 : 1}
						/>
					{/if}
				{/each}
				{#each layout.nodes as n (n.id)}
					{@const on = pointed === n.id}
					{@const sel = selected === n.id}
					{@const repo = byId.get(n.id)}
					{@const roles = agents.get(n.id) ?? []}
					<g
						role="button"
						tabindex="0"
						aria-label="{n.label}{repo?.findings
							? `, ${repo.findings} open findings`
							: ''}{roles.length
							? `, ${roles.map((r) => agentOf(r).name).join(' and ')} at work`
							: ''}; show what Zunft knows about it"
						aria-pressed={sel}
						class="cursor-pointer outline-none"
						transform="translate({n.x} {n.y})"
						opacity={lit && !lit.has(n.id) ? 0.3 : 1}
						onpointerenter={(ev) => {
							if (ev.pointerType !== 'touch') pointed = n.id;
						}}
						onpointerleave={(ev) => {
							if (ev.pointerType !== 'touch') pointed = null;
						}}
						onfocus={(ev) => {
							// Tabbing there lights it up; focus from a tap or click doesn't count.
							if (ev.currentTarget.matches(':focus-visible')) pointed = n.id;
						}}
						onblur={() => (pointed = null)}
						onclick={() => tap(n.id)}
						onkeydown={(ev) => {
							if (ev.key === 'Enter' || ev.key === ' ') {
								ev.preventDefault();
								onpick(n.id);
							}
						}}
					>
						<title>{n.label}</title>
						{#if sel}
							<rect x="-5" y="-5" width={n.w + 10} height={n.h + 10} rx="14" fill="#dcd8ff" />
						{/if}
						<rect
							width={n.w}
							height={n.h}
							rx="10"
							fill={on ? '#4f3df5' : '#ffffff'}
							stroke={on || sel || n.hub ? '#4f3df5' : '#c9c4ea'}
							stroke-width={on || sel || n.hub ? 2.25 : 1.5}
						/>
						<text
							x={n.w / 2}
							y={n.h / 2 + 5}
							text-anchor="middle"
							font-size="15"
							font-weight="600"
							fill={on ? '#ffffff' : '#16133a'}
							font-family={font}
						>
							{n.label}
						</text>
						{#if repo?.findings}
							<!-- Its open findings: red if one of them is serious. -->
							<g transform="translate({n.w - 4} -4)">
								<circle
									r="10.5"
									fill={repo.seriousFindings ? '#b42318' : '#c2410c'}
									stroke="#ffffff"
									stroke-width="2"
								/>
								<text
									y="4"
									text-anchor="middle"
									font-size="11.5"
									font-weight="700"
									fill="#ffffff"
									font-family={font}
								>
									{repo.findings > 99 ? '99+' : repo.findings}
								</text>
							</g>
						{/if}
						{#each roles as role, i (role + i)}
							{@const agent = agentOf(role)}
							<!-- An agent at work here right now. -->
							<g transform="translate({-9 + i * 24} -11)" style="color: var(--agent-{role})">
								<rect
									class="pointer-events-none map-pulse"
									width="22"
									height="22"
									rx="7"
									fill="currentColor"
								/>
								<rect
									width="22"
									height="22"
									rx="7"
									fill="currentColor"
									stroke="#ffffff"
									stroke-width="2"
								/>
								<agent.icon x="4" y="4" size={14} color="#ffffff" strokeWidth={2.4} />
							</g>
						{/each}
					</g>
				{/each}
			</g>
		{/if}
	</svg>

	{#if failed}
		<p class="absolute inset-x-0 top-1/3 text-center text-sm text-destructive">
			The map couldn't be laid out: {failed}
		</p>
	{:else if !layout}
		<p class="absolute inset-x-0 top-1/3 text-center text-sm text-muted-foreground">
			Laying out the map…
		</p>
	{/if}

	<div class="absolute bottom-3 left-4 flex items-center gap-1.5">
		<button
			type="button"
			aria-label="Zoom out"
			class="grid size-9 place-items-center rounded-lg border bg-background shadow-xs hover:bg-muted"
			onclick={() => zoomBy(1 / 1.3)}
		>
			<Minus class="size-4" />
		</button>
		<button
			type="button"
			aria-label="Zoom in"
			class="grid size-9 place-items-center rounded-lg border bg-background shadow-xs hover:bg-muted"
			onclick={() => zoomBy(1.3)}
		>
			<Plus class="size-4" />
		</button>
		<button
			type="button"
			class="ml-1 flex h-9 items-center gap-2 rounded-lg border bg-background px-3 text-[13px] font-medium shadow-xs hover:bg-muted"
			onclick={() => showAll()}
		>
			<Maximize class="size-4" /> Show everything
		</button>
		<p class="pointer-events-none ml-3 hidden text-xs text-muted-foreground lg:block">
			Drag to move · scroll to zoom · point at a repository to see its links, click it for what
			Zunft knows about it · dashed curves run back
		</p>
	</div>
</div>
