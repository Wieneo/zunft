<script lang="ts">
	import type { CatalogRepo, RepoLink } from '#lib/api/client.js';
	import { Button } from '#lib/components/ui/button/index.js';
	import {
		groupOf,
		how,
		kindColor,
		linkKinds,
		marked,
		shortName,
		verb,
		type LinkKind
	} from '#lib/relations.js';
	import { cn } from '#lib/utils.js';

	// The links as a matrix (D87): every link is one square, the row deploys, calls or uses the
	// column. Nothing crosses or overlaps however many links a repository has; a hub is a full row.
	// Pointing at a square names the link; clicking it shows how it was found.
	let {
		repos,
		links,
		grouped = true,
		onpick
	}: {
		repos: CatalogRepo[];
		links: RepoLink[];
		grouped?: boolean;
		onpick: (id: string) => void;
	} = $props();

	const byId = $derived(new Map(repos.map((r) => [r.id, r])));
	const visible = $derived(
		links.filter((l) => l.status !== 'hidden' && byId.has(l.from) && byId.has(l.to))
	);
	const cells = $derived.by(() => {
		const m = new Map<string, RepoLink[]>();
		for (const l of visible) {
			const k = `${l.from}>${l.to}`;
			m.set(k, [...(m.get(k) ?? []), l]);
		}
		return m;
	});
	const count = (key: 'from' | 'to') => {
		const c = new Map<string, number>();
		for (const l of visible) c.set(l[key], (c.get(l[key]) ?? 0) + 1);
		return c;
	};
	const outs = $derived(count('from'));
	const ins = $derived(count('to'));
	const order = (c: Map<string, number>) =>
		[...c.keys()]
			.map((id) => byId.get(id)!)
			.sort(
				(a, b) =>
					(grouped ? groupOf(a).localeCompare(groupOf(b)) : 0) ||
					(c.get(b.id) ?? 0) - (c.get(a.id) ?? 0) ||
					a.name.localeCompare(b.name)
			);
	const rows = $derived(order(outs));
	const cols = $derived(order(ins));

	// Rows with a group heading before each group, when grouped.
	const lines = $derived.by(() => {
		const out: ({ kind: 'group'; label: string } | { kind: 'row'; repo: CatalogRepo })[] = [];
		let last = '';
		for (const r of rows) {
			if (grouped && groupOf(r) !== last) {
				last = groupOf(r);
				out.push({ kind: 'group', label: last });
			}
			out.push({ kind: 'row', repo: r });
		}
		return out;
	});

	let hover = $state<{ row: string; col: string } | null>(null);
	let picked = $state<{ row: string; col: string } | null>(null);
	const pickedLinks = $derived(picked ? (cells.get(`${picked.row}>${picked.col}`) ?? []) : []);

	const kindsOf = (ls: RepoLink[]) => [...new Set(ls.map((l) => l.kind))] as LinkKind[];
	const fill = (ks: LinkKind[]) =>
		ks.length === 1
			? kindColor(ks[0])
			: `linear-gradient(135deg, ${kindColor(ks[0])} 50%, ${kindColor(ks[1])} 50%)`;
	const says = (r: string, c: string, ls: RepoLink[]) =>
		`${shortName(byId.get(r)?.name ?? '')} ${kindsOf(ls)
			.map((k) => verb(k, true))
			.join(' and ')} ${shortName(byId.get(c)?.name ?? '')}`;
	const cell = 28;
</script>

{#snippet line(text: string, quote?: string)}
	{@const [before, quoted, after] = marked(text, quote)}
	{before}{#if quoted}<mark class="rounded-sm bg-attention-soft px-0.5 text-foreground">
			{quoted}
		</mark>{/if}{after}
{/snippet}

<div class="flex size-full flex-col lg:flex-row">
	<div
		class="min-h-0 min-w-0 flex-1 overflow-auto"
		role="region"
		aria-label="Links as a matrix"
		tabindex="-1"
		onpointerleave={() => (hover = null)}
	>
		{#if !rows.length}
			<p class="p-6 text-sm text-muted-foreground">No links to show with these filters.</p>
		{:else}
			<div class="grid w-max" style:grid-template-columns="15rem repeat({cols.length}, {cell}px)">
				<!-- The column heads: what's deployed, called or used. -->
				<div
					class="sticky top-0 left-0 z-30 flex h-44 items-end justify-end bg-[#fbfaff] px-3 pb-2 text-right text-xs leading-4 text-muted-foreground"
				>
					deploys, calls or uses →<br />↓ is deployed, called or used
				</div>
				{#each cols as c (c.id)}
					<button
						type="button"
						title={c.name}
						class={cn(
							'sticky top-0 z-20 flex h-44 items-end justify-center bg-[#fbfaff] pb-2 hover:text-primary',
							(hover?.col === c.id || picked?.col === c.id) && 'bg-secondary'
						)}
						onclick={() => onpick(c.id)}
					>
						<span
							class={cn(
								'rotate-180 text-[13px] whitespace-nowrap [writing-mode:vertical-rl]',
								hover?.col === c.id || picked?.col === c.id
									? 'font-semibold'
									: 'text-muted-foreground'
							)}
						>
							{shortName(c.name)}
						</span>
					</button>
				{/each}

				{#each lines as ln, i (ln.kind === 'group' ? `g${i}` : ln.repo.id)}
					{#if ln.kind === 'group'}
						<div
							class="sticky left-0 z-10 col-span-full border-t bg-[#fbfaff] px-3 pt-3 pb-1 text-xs font-semibold text-muted-foreground"
						>
							{ln.label}
						</div>
					{:else}
						{@const r = ln.repo}
						<button
							type="button"
							title={r.name}
							class={cn(
								'sticky left-0 z-10 flex items-center justify-end gap-2 bg-[#fbfaff] px-3 text-right text-sm hover:text-primary',
								(hover?.row === r.id || picked?.row === r.id) && 'bg-secondary font-semibold'
							)}
							style:height="{cell}px"
							onclick={() => onpick(r.id)}
						>
							<span class="truncate">{shortName(r.name)}</span>
							<span class="text-xs text-muted-foreground tabular-nums">{outs.get(r.id)}</span>
						</button>
						{#each cols as c (c.id)}
							{@const ls = cells.get(`${r.id}>${c.id}`)}
							{@const cross = hover && (hover.row === r.id || hover.col === c.id)}
							{#if ls}
								{@const ks = kindsOf(ls)}
								<button
									type="button"
									aria-label={says(r.id, c.id, ls)}
									title={says(r.id, c.id, ls)}
									class={cn(
										'grid place-items-center border-r border-b border-[#efedf7]',
										cross && 'bg-secondary'
									)}
									style:height="{cell}px"
									onpointerenter={() => (hover = { row: r.id, col: c.id })}
									onfocus={() => (hover = { row: r.id, col: c.id })}
									onclick={() => (picked = { row: r.id, col: c.id })}
								>
									<span
										class={cn(
											'size-[19px] rounded-[5px]',
											ls.every((l) => l.status === 'unconfirmed') && 'opacity-50',
											picked?.row === r.id &&
												picked.col === c.id &&
												'outline-2 outline-offset-2 outline-foreground'
										)}
										style:background={fill(ks)}
									></span>
								</button>
							{:else}
								<div
									class={cn('border-r border-b border-[#efedf7]', cross && 'bg-secondary/60')}
									style:height="{cell}px"
									onpointerenter={() => (hover = { row: r.id, col: c.id })}
									role="presentation"
								></div>
							{/if}
						{/each}
					{/if}
				{/each}
			</div>
		{/if}
	</div>

	<aside
		class="flex shrink-0 flex-col gap-4 overflow-y-auto border-t p-5 lg:w-[24rem] lg:border-t-0 lg:border-l"
	>
		<ul class="flex flex-col gap-2 text-sm">
			{#each linkKinds as k (k.kind)}
				<li class="flex items-center gap-2">
					<span class="size-4 rounded-[4px]" style:background={k.color}></span>{verb(k.kind, true)}
				</li>
			{/each}
			<li class="flex items-center gap-2">
				<span class="size-4 rounded-[4px]" style:background={fill(['deploys', 'library'])}
				></span>two kinds
			</li>
			<li class="flex items-center gap-2">
				<span class="size-4 rounded-[4px] bg-[#0e7490] opacity-50"></span>unconfirmed
			</li>
		</ul>
		{#if picked && pickedLinks.length}
			<section class="flex flex-col gap-3 rounded-xl border bg-background p-4" aria-live="polite">
				<h2 class="text-base font-semibold">{says(picked.row, picked.col, pickedLinks)}</h2>
				{#each pickedLinks as l (l.kind)}
					{#each l.evidence.filter((e) => !e.hiding) as e, i (i)}
						<div class="flex flex-col gap-1">
							<p class="text-xs text-muted-foreground">
								{how(e)}{#if e.path}:
									<span class="font-mono">{e.path}{e.line ? `:${e.line}` : ''}</span>{/if}
							</p>
							{#if e.excerpt}
								<p class="truncate rounded bg-muted px-2 py-1 font-mono text-xs" title={e.excerpt}>
									{@render line(e.excerpt, e.quote)}
								</p>
							{/if}
						</div>
					{/each}
				{/each}
				<div class="flex flex-wrap gap-2">
					<Button size="sm" onclick={() => picked && onpick(picked.row)}>
						Open {shortName(byId.get(picked.row)?.name ?? '')}
					</Button>
					<Button size="sm" variant="outline" onclick={() => picked && onpick(picked.col)}>
						Open {shortName(byId.get(picked.col)?.name ?? '')}
					</Button>
				</div>
			</section>
		{:else}
			<p class="text-sm text-muted-foreground">
				Every square is a link: the row deploys, calls or uses the column. Point at one to see what
				it is, click it for how it was found, or click a name to open that repository.
			</p>
		{/if}
	</aside>
</div>
