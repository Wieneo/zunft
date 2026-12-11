<script lang="ts">
	import { useQueryClient } from '@tanstack/svelte-query';
	import { toast } from 'svelte-sonner';
	import Check from '@lucide/svelte/icons/check';
	import X from '@lucide/svelte/icons/x';
	import Star from '@lucide/svelte/icons/star';
	import { Button } from '#lib/components/ui/button/index.js';
	import { Textarea } from '#lib/components/ui/textarea/index.js';
	import AgentBadge from '#lib/components/AgentBadge.svelte';
	import { api, unwrap, type Design } from '#lib/api/client.js';
	import { timeAgo } from '#lib/format.js';
	import { cn } from '#lib/utils.js';

	// The Architect's design (D103): its options, each with the code it rests on and whether Zunft
	// found the quote; the risks; the tickets. An engineer approves an option, and the tickets
	// start, or asks for changes.
	let { design: d }: { design: Design } = $props();

	const qc = useQueryClient();
	const v = $derived(d.versions[0]);
	let picked = $state<number | null>(null);
	const option = $derived(picked ?? d.chosen ?? v?.recommended ?? 0);
	let revising = $state(false);
	let feedback = $state('');
	let busy = $state(false);

	async function act(fn: () => Promise<unknown>, done: string) {
		busy = true;
		try {
			await fn();
			void qc.invalidateQueries({ queryKey: ['design', d.id] });
			void qc.invalidateQueries({ queryKey: ['case'] });
			void qc.invalidateQueries({ queryKey: ['cases'] });
			void qc.invalidateQueries({ queryKey: ['approvals-summary'] });
			toast.success(done);
			revising = false;
			feedback = '';
		} catch (err) {
			toast.error(err instanceof Error ? err.message : String(err));
		} finally {
			busy = false;
		}
	}
	const approve = () =>
		act(
			() =>
				unwrap(
					api.POST('/api/designs/{id}/approve', {
						params: { path: { id: d.id } },
						body: { option }
					})
				),
			`Design approved. ${v.tickets.length === 1 ? 'The ticket starts' : `${v.tickets.length} tickets start`} now.`
		);
	const revise = (e?: SubmitEvent) => {
		e?.preventDefault();
		return act(
			() =>
				unwrap(
					api.POST('/api/designs/{id}/revise', {
						params: { path: { id: d.id } },
						body: { feedback }
					})
				),
			'The Architect revises the design.'
		);
	};
	const found = (o: (typeof v.options)[number]) =>
		o.evidence.filter((e) => e.found).length + ' of ' + o.evidence.length;
</script>

<div class="flex flex-col gap-5 p-5">
	<header class="flex flex-wrap items-start gap-3">
		<AgentBadge role="architect" size="md" />
		<div class="flex min-w-0 flex-1 flex-col gap-0.5">
			<span class="text-xs font-semibold tracking-wider text-muted-foreground uppercase">
				The Architect's design{v ? ` · version ${v.version}` : ''}
			</span>
			<h3 class="font-display text-xl leading-snug font-bold">{d.title}</h3>
			<span class="text-sm text-muted-foreground">
				From {d.repo.name}{d.createdBy ? `, asked by ${d.createdBy}` : ''}
				{#if d.status === 'approved' && d.decidedBy}
					· approved by {d.decidedBy}{d.decidedAt ? ` ${timeAgo(d.decidedAt)}` : ''}
				{/if}
			</span>
		</div>
	</header>

	{#if d.ask}
		<p class="rounded-lg bg-muted px-4 py-3 text-sm leading-relaxed whitespace-pre-wrap">{d.ask}</p>
	{/if}

	{#if d.status === 'drafting'}
		<p class="text-sm text-muted-foreground">
			{d.latestRun?.status === 'queued'
				? 'The Architect waits for a model slot.'
				: d.latestRun?.status === 'running'
					? 'The Architect reads the code and drafts the design.'
					: 'Zunft checks the evidence of the design.'}
			{#if v}The last version is below.{/if}
		</p>
	{:else if d.status === 'failed'}
		<div
			class="flex flex-wrap items-center justify-between gap-3 rounded-lg border border-destructive/40 p-4 text-sm"
		>
			<span>
				The Architect's last run ended without a design{d.latestRun?.error
					? `: ${d.latestRun.error}`
					: '.'}
			</span>
			<Button variant="outline" disabled={busy} onclick={() => revise()}>
				Run the Architect again
			</Button>
		</div>
	{/if}

	{#if v}
		<p class="leading-relaxed whitespace-pre-wrap">{v.summary}</p>

		<section
			aria-label="Options"
			class="grid gap-3 xl:grid-cols-[repeat(auto-fit,minmax(18rem,1fr))]"
		>
			{#each v.options as o, i (i)}
				<label
					class={cn(
						'flex cursor-pointer flex-col gap-2.5 rounded-xl border p-4 text-sm transition-colors',
						option === i
							? 'border-agent-architect bg-agent-architect/5 ring-1 ring-agent-architect'
							: 'hover:bg-muted/50',
						d.status !== 'proposed' && 'cursor-default'
					)}
				>
					<span class="flex items-start gap-2">
						{#if d.status === 'proposed'}
							<input
								type="radio"
								name="option-{d.id}"
								class="mt-1 accent-[var(--agent-architect)]"
								checked={option === i}
								onchange={() => (picked = i)}
							/>
						{/if}
						<span class="flex min-w-0 flex-1 flex-col gap-0.5">
							<span class="font-semibold">{o.title}</span>
							<span class="flex flex-wrap gap-2 text-xs text-muted-foreground">
								{#if i === v.recommended}
									<span class="flex items-center gap-1 font-semibold text-agent-architect">
										<Star class="size-3" /> recommended
									</span>
								{/if}
								{#if d.chosen === i}<span class="font-semibold text-success">approved</span>{/if}
								<span>evidence found: {found(o)}</span>
							</span>
						</span>
					</span>
					<p class="leading-relaxed">{o.approach}</p>
					{#if o.pros?.length || o.cons?.length}
						<ul class="flex flex-col gap-1">
							{#each o.pros ?? [] as p (p)}<li class="flex gap-1.5">
									<span class="text-success">+</span>{p}
								</li>{/each}
							{#each o.cons ?? [] as c (c)}<li class="flex gap-1.5">
									<span class="text-destructive">−</span>{c}
								</li>{/each}
						</ul>
					{/if}
					<details class="text-xs" open={d.status === 'proposed' && option === i}>
						<summary class="cursor-pointer text-muted-foreground hover:text-foreground">
							What it rests on
						</summary>
						<ul class="mt-2 flex flex-col gap-2">
							{#each o.evidence as e, j (j)}
								<li class="flex flex-col gap-1">
									<span class="flex items-center gap-1.5 font-mono">
										{#if e.found}
											<Check
												class="size-3.5 shrink-0 text-success"
												aria-label="Zunft found the quote"
											/>
										{:else}
											<X
												class="size-3.5 shrink-0 text-destructive"
												aria-label="Zunft didn't find the quote"
											/>
										{/if}
										{e.repo}/{e.path}:{e.line}
									</span>
									<code class="rounded bg-muted px-2 py-1 font-mono break-all">
										{e.found ? e.excerpt : e.quote}
									</code>
									{#if e.note}<span class="text-muted-foreground">{e.note}</span>{/if}
									{#if !e.found && v.checked}<span class="text-destructive">
											Not in the file: check this claim yourself.
										</span>{/if}
								</li>
							{/each}
						</ul>
					</details>
				</label>
			{/each}
		</section>

		{#if v.risks.length}
			<section aria-label="Risks" class="flex flex-col gap-1.5 text-sm">
				<h4 class="font-semibold">Risks</h4>
				<ul class="list-disc pl-5">
					{#each v.risks as r (r)}<li>{r}</li>{/each}
				</ul>
			</section>
		{/if}

		<section aria-label="Tickets" class="flex flex-col gap-2 text-sm">
			<h4 class="font-semibold">
				{v.tickets.length === 1 ? 'The ticket' : `The ${v.tickets.length} tickets`}
				<span class="font-normal text-muted-foreground">for the recommended option, in order</span>
			</h4>
			<ol class="flex flex-col gap-2">
				{#each v.tickets as t, i (i)}
					<li class="flex gap-3 rounded-lg border px-4 py-3">
						<span class="font-semibold text-muted-foreground tabular-nums">{i + 1}</span>
						<span class="flex min-w-0 flex-1 flex-col gap-1">
							<span class="font-semibold">{t.title}</span>
							<span class="text-xs text-muted-foreground">
								{t.repo}{t.also?.length ? ` + ${t.also.join(', ')}` : ''}
							</span>
							<span class="leading-relaxed text-muted-foreground">{t.description}</span>
							<ul class="flex flex-col gap-0.5">
								{#each t.done as c (c)}<li class="flex gap-1.5">
										<Check class="mt-0.5 size-3.5 shrink-0 text-muted-foreground" />{c}
									</li>{/each}
							</ul>
						</span>
					</li>
				{/each}
			</ol>
		</section>

		{#if d.status === 'proposed'}
			<div class="flex flex-col gap-3 rounded-xl border-2 border-attention bg-attention-soft p-4">
				{#if revising}
					<form class="flex flex-col gap-2" onsubmit={revise}>
						<Textarea
							bind:value={feedback}
							required
							maxlength={4000}
							rows={3}
							aria-label="What should the Architect change?"
							placeholder="What should change? e.g. Keep the secret out of the gateway; one ticket per repository."
						/>
						<div class="flex justify-end gap-2">
							<Button type="button" variant="ghost" onclick={() => (revising = false)}>
								Cancel
							</Button>
							<Button type="submit" disabled={busy || !feedback.trim()}>Ask for the changes</Button>
						</div>
					</form>
				{:else}
					{#if option === v.recommended}
						<p class="text-sm">
							Approving <span class="font-semibold">{v.options[option]?.title}</span> starts
							{v.tickets.length === 1 ? 'its ticket' : `its ${v.tickets.length} tickets`} in this case;
							the Engineer takes each.
						</p>
						<div class="flex flex-wrap gap-2">
							<Button disabled={busy} onclick={approve}>Approve and start</Button>
							<Button variant="outline" disabled={busy} onclick={() => (revising = true)}>
								Ask for changes
							</Button>
						</div>
					{:else}
						<p class="text-sm">
							The tickets are for the recommended option. The Architect plans
							<span class="font-semibold">{v.options[option]?.title}</span> instead, with its own tickets,
							and you decide again.
						</p>
						<div class="flex flex-wrap gap-2">
							<Button
								disabled={busy}
								onclick={() => {
									feedback = `Plan option ${option} ("${v.options[option]?.title}") instead of the recommended one, with tickets for it.`;
									void revise();
								}}
							>
								Plan this option instead
							</Button>
							<Button variant="ghost" disabled={busy} onclick={() => (picked = v.recommended)}>
								Back to the recommendation
							</Button>
						</div>
					{/if}
				{/if}
			</div>
		{/if}

		{#if d.versions.length > 1}
			<details class="text-sm">
				<summary class="cursor-pointer text-muted-foreground hover:text-foreground">
					Earlier versions and what was asked
				</summary>
				<ul class="mt-2 flex flex-col gap-2">
					{#each d.versions.slice(1) as old (old.id)}
						<li class="rounded-lg bg-muted px-3 py-2">
							<span class="font-semibold">Version {old.version}</span>: {old.summary}
							{#if old.feedback}
								<p class="mt-1 text-muted-foreground">
									{old.feedbackBy || 'An engineer'} asked: {old.feedback}
								</p>
							{/if}
						</li>
					{/each}
				</ul>
			</details>
		{/if}
	{/if}
</div>
