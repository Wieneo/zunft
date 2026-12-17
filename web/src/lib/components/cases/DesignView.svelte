<script lang="ts">
	import { useQueryClient } from '@tanstack/svelte-query';
	import { toast } from 'svelte-sonner';
	import Check from '@lucide/svelte/icons/check';
	import X from '@lucide/svelte/icons/x';
	import Star from '@lucide/svelte/icons/star';
	import ChevronRight from '@lucide/svelte/icons/chevron-right';
	import { Button } from '#lib/components/ui/button/index.js';
	import { Textarea } from '#lib/components/ui/textarea/index.js';
	import DecisionBar from '#lib/components/DecisionBar.svelte';
	import Ago from '#lib/components/Ago.svelte';
	import Ask from '#lib/components/Ask.svelte';
	import Markdown from '#lib/components/Markdown.svelte';
	import Prose from '#lib/components/Prose.svelte';
	import Section from '#lib/components/Section.svelte';
	import { api, unwrap, type Design } from '#lib/api/client.js';
	import { cn } from '#lib/utils.js';

	// The Architect's design (D103): its options, each with the code it rests on and whether Zunft
	// found the quote; the risks; the tasks. An engineer approves an option, and the tasks
	// start, or asks for changes. The case's head stands above it; while it waits, the decision is
	// on the bar below. The options stand below one another, each a line that says what speaks
	// for and against it and how much of its evidence was found: the one picked is open, the
	// others show two lines, so three long options stay one screen and can be told apart. A task
	// shows its title and two lines until its line is pressed.
	let { design: d }: { design: Design } = $props();

	const qc = useQueryClient();
	const v = $derived(d.versions[0]);
	let picked = $state<number | null>(null);
	const option = $derived(picked ?? d.chosen ?? v?.recommended ?? 0);
	// The tasks whose whole description is shown.
	let shown = $state<Record<number, boolean>>({});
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
			`Design approved. ${v.tickets.length === 1 ? 'The task starts' : `${v.tickets.length} tasks start`} now.`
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
</script>

<div class="flex flex-1 flex-col gap-5 px-(--pad,0px) pt-1">
	<p class="text-[13px] leading-5 text-muted-foreground">
		<span class="font-medium text-foreground">
			The Architect's design{v ? `, version ${v.version}` : ''}
		</span>
		· from {d.repo.name}{d.createdBy ? `, asked by ${d.createdBy}` : ''}
		{#if d.status === 'approved' && d.decidedBy}
			· approved by {d.decidedBy}{#if d.decidedAt}
				<Ago at={d.decidedAt} />{/if}
		{:else if d.status === 'approved'}
			· started without an approval, since Zunft found every quote{#if d.decidedAt}
				<Ago at={d.decidedAt} />{/if}
		{/if}
	</p>

	{#if d.ask}<Ask text={d.ask} label="What was asked" />{/if}

	{#if d.status === 'drafting'}
		<p class="text-sm text-muted-foreground">
			{d.latestRun?.status === 'queued'
				? 'The Architect waits for a model slot.'
				: d.latestRun?.status === 'running'
					? 'The Architect reads the code and drafts the design.'
					: 'Zunft checks the evidence of the design.'}
			{#if v}The last version is below.{/if}
		</p>
	{:else if d.status === 'skipped'}
		<p class="text-sm text-muted-foreground">
			The Architect's runs ended without a design, so the Engineer works from the task as it was
			asked.
		</p>
	{:else if d.status === 'failed'}
		<div class="flex flex-wrap items-center gap-x-4 gap-y-2 text-[13px] leading-5">
			<span class="min-w-0 flex-[1_1_20rem] text-destructive">
				The Architect's last run ended without a design{d.latestRun?.error
					? `: ${d.latestRun.error}`
					: '.'}
			</span>
			<Button size="sm" variant="outline" disabled={busy} onclick={() => revise()}>
				Run the Architect again
			</Button>
		</div>
	{/if}

	{#if v}
		<Section title="What the Architect proposes" rule>
			<Prose text={v.summary} lines={5} />
		</Section>

		<Section title={v.options.length === 1 ? 'The option' : `The ${v.options.length} options`} rule>
			{#snippet note()}
				{#if v.options.length > 1}
					{d.status === 'proposed' ? 'Pick one to read it whole' : 'Press one to read it whole'}
				{/if}
			{/snippet}
			<div class="flex flex-col gap-2">
				{#each v.options as o, i (i)}
					{@const open = option === i}
					{@const hits = o.evidence.filter((e) => e.found).length}
					<div
						class={cn(
							'relative rounded-xl border transition-colors',
							open
								? 'border-agent-architect bg-agent-architect/5 ring-1 ring-agent-architect'
								: 'hover:bg-muted/50'
						)}
					>
						<!-- Its line opens an option; pressed anywhere on a closed one, as the line covers it. -->
						<button
							type="button"
							aria-expanded={open}
							onclick={() => (picked = i)}
							class={cn(
								'flex w-full items-start gap-3 px-4 pt-3.5 text-left',
								open ? 'pb-2' : 'pb-1 after:absolute after:inset-0 after:rounded-xl'
							)}
						>
							{#if d.status === 'proposed'}
								<span
									class={cn(
										'mt-[3px] size-3.5 shrink-0 rounded-full',
										open
											? 'border-4 border-agent-architect'
											: 'border-[1.5px] border-muted-foreground/70'
									)}
									aria-hidden="true"
								></span>
							{/if}
							<span class="flex min-w-0 flex-1 flex-wrap items-baseline gap-x-2.5 gap-y-0.5">
								<span class="text-[15px] leading-5 font-semibold">{o.title}</span>
								{#if i === v.recommended}
									<span
										class="flex items-center gap-1 text-xs leading-5 font-semibold text-agent-architect"
									>
										<Star class="size-3" /> recommended
									</span>
								{/if}
								{#if d.chosen === i}
									<span class="text-xs leading-5 font-semibold text-success">approved</span>
								{/if}
								<span class="flex-1"></span>
								<span class="text-xs leading-5 text-muted-foreground">
									{o.pros?.length ?? 0} for, {o.cons?.length ?? 0} against ·
									{#if v.checked}
										<span
											class={cn(
												'font-semibold',
												hits === o.evidence.length ? 'text-success' : 'text-warning'
											)}
										>
											{hits} of {o.evidence.length}
											{o.evidence.length === 1 ? 'quote' : 'quotes'} found
										</span>
									{:else}
										{o.evidence.length}
										{o.evidence.length === 1 ? 'quote' : 'quotes'}, not checked yet
									{/if}
								</span>
							</span>
						</button>

						<div
							class={cn(
								'flex flex-col gap-3.5 pr-4 pb-4',
								d.status === 'proposed' ? 'pl-[2.625rem]' : 'pl-4'
							)}
						>
							<Prose
								text={o.approach}
								lines={open ? 0 : 2}
								press={false}
								class={open ? '' : 'text-muted-foreground'}
							/>
							{#if open}
								{#if o.pros?.length || o.cons?.length}
									<div class="grid gap-x-7 gap-y-3 sm:grid-cols-2">
										{#if o.pros?.length}
											<div class="flex flex-col gap-1">
												<h4 class="text-xs leading-4 font-semibold text-success">For it</h4>
												<ul class="flex flex-col gap-1">
													{#each o.pros as p (p)}
														<li class="flex gap-2">
															<span class="font-semibold text-success" aria-hidden="true">+</span>
															<Markdown text={p} dense class="min-w-0 flex-1" />
														</li>
													{/each}
												</ul>
											</div>
										{/if}
										{#if o.cons?.length}
											<div class="flex flex-col gap-1">
												<h4 class="text-xs leading-4 font-semibold text-destructive">Against it</h4>
												<ul class="flex flex-col gap-1">
													{#each o.cons as c (c)}
														<li class="flex gap-2">
															<span class="font-semibold text-destructive" aria-hidden="true">
																−
															</span>
															<Markdown text={c} dense class="min-w-0 flex-1" />
														</li>
													{/each}
												</ul>
											</div>
										{/if}
									</div>
								{/if}
								<div class="flex flex-col gap-1.5">
									<h4 class="text-xs leading-4 font-semibold text-muted-foreground">
										The code it rests on
									</h4>
									<ul class="flex flex-col border-t border-border/60 text-xs leading-[18px]">
										{#each o.evidence as e, j (j)}
											<li
												class="grid grid-cols-[1rem_minmax(0,1fr)] gap-x-2.5 gap-y-0.5 border-b border-border/60 py-1.5 lg:grid-cols-[1rem_minmax(0,5fr)_minmax(0,6fr)]"
											>
												{#if e.found}
													<Check
														class="mt-0.5 size-3.5 text-success"
														aria-label="Zunft found the quote"
													/>
												{:else}
													<X
														class="mt-0.5 size-3.5 text-destructive"
														aria-label="Zunft didn't find the quote"
													/>
												{/if}
												<span class="min-w-0 font-mono [overflow-wrap:anywhere]">
													{e.repo}/{e.path}:{e.line}
													{#if !e.found && v.checked}
														<span class="font-sans text-destructive">
															· not in the file: check this claim yourself
														</span>
													{:else if e.note}
														<span class="font-sans text-muted-foreground">· {e.note}</span>
													{/if}
												</span>
												<code
													class="min-w-0 truncate font-mono text-muted-foreground max-lg:col-start-2"
													title={e.found ? e.excerpt : e.quote}
												>
													{e.found ? e.excerpt : e.quote}
												</code>
											</li>
										{/each}
									</ul>
								</div>
							{/if}
						</div>
					</div>
				{/each}
			</div>
		</Section>

		{#if v.risks.length}
			<Section title={v.risks.length === 1 ? 'A risk' : `${v.risks.length} risks`} rule>
				<ul class="flex max-w-[46rem] flex-col gap-1">
					{#each v.risks as r (r)}
						<li class="flex gap-2">
							<span class="text-muted-foreground" aria-hidden="true">•</span>
							<Markdown text={r} dense class="min-w-0 flex-1" />
						</li>
					{/each}
				</ul>
			</Section>
		{/if}

		<Section
			title={v.tickets.length === 1 ? 'The task' : `The ${v.tickets.length} tasks, in order`}
			rule
		>
			{#snippet note()}
				For the recommended option · the Engineer takes {v.tickets.length === 1 ? 'it' : 'each'}
			{/snippet}
			<ol class="flex flex-col border-t border-border/60">
				{#each v.tickets as t, i (i)}
					{@const open = !!shown[i]}
					<li class="relative border-b border-border/60 pb-2.5">
						<!-- Its line opens a task: the whole of what the Engineer is told, and what is true when it's done. -->
						<button
							type="button"
							aria-expanded={open}
							onclick={() => (shown[i] = !open)}
							class={cn(
								'flex w-full items-baseline gap-3 pt-2.5 pb-0.5 text-left',
								!open && 'after:absolute after:inset-0'
							)}
						>
							<span
								class="w-4 shrink-0 text-sm leading-5 font-semibold text-muted-foreground tabular-nums"
							>
								{i + 1}
							</span>
							<span class="min-w-0 flex-1 text-sm leading-5 font-semibold">
								{t.title}
								<span class="font-mono text-xs font-normal text-muted-foreground">{t.repo}</span>
							</span>
							<span
								class="flex shrink-0 items-center gap-1 text-xs leading-5 text-muted-foreground"
							>
								{t.done.length}
								{t.done.length === 1 ? 'thing' : 'things'} true when done
								<ChevronRight class={cn('size-3.5 transition-transform', open && 'rotate-90')} />
							</span>
						</button>
						<div class="flex flex-col gap-2 pl-7">
							<Prose
								text={t.description}
								lines={2}
								whole={open}
								press={false}
								class="text-muted-foreground"
							/>
							{#if open}
								<ul class="flex max-w-[46rem] flex-col gap-0.5 text-sm leading-6">
									{#each t.done as c (c)}
										<li class="flex gap-2">
											<Check class="mt-1 size-3.5 shrink-0 text-success" />
											<Markdown text={c} dense class="min-w-0 flex-1" />
										</li>
									{/each}
								</ul>
							{/if}
						</div>
					</li>
				{/each}
			</ol>
		</Section>

		{#if d.versions.length > 1}
			<details class="border-t pt-3 text-sm">
				<summary class="cursor-pointer py-1 font-semibold">
					Earlier versions
					<span class="text-[13px] font-normal text-muted-foreground">
						· {d.versions.length - 1}, with what was asked to change
					</span>
				</summary>
				<ul class="mt-2 flex max-w-[46rem] flex-col gap-3">
					{#each d.versions.slice(1) as old (old.id)}
						<li class="flex flex-col gap-1 border-l-2 pl-4">
							<span class="font-semibold">Version {old.version}</span>
							<Prose text={old.summary} lines={3} />
							{#if old.feedback}
								<p class="leading-6 whitespace-pre-wrap text-muted-foreground">
									{old.feedbackBy || 'An engineer'} asked: {old.feedback}
								</p>
							{/if}
						</li>
					{/each}
				</ul>
			</details>
		{/if}
	{/if}

	{#if v && d.status === 'proposed'}
		<DecisionBar>
			{#snippet note()}
				{#if revising}
					Say what should change. The Architect drafts a new version, and you decide again.
				{:else if option === v.recommended}
					Approving <span class="font-semibold text-foreground">{v.options[option]?.title}</span>
					starts {v.tickets.length === 1 ? 'its task' : `its ${v.tickets.length} tasks`} in this case;
					the Engineer takes each.
				{:else}
					The tasks are for the recommended option. The Architect plans
					<span class="font-semibold text-foreground">{v.options[option]?.title}</span> instead, with
					its own tasks, and you decide again.
				{/if}
			{/snippet}
			{#if revising}
				<form class="flex flex-[1_1_100%] flex-col gap-2" onsubmit={revise}>
					<Textarea
						bind:value={feedback}
						required
						maxlength={4000}
						rows={3}
						aria-label="What should the Architect change?"
						placeholder="What should change? e.g. Keep the secret out of the gateway; one task per repository."
					/>
					<div class="flex justify-end gap-2">
						<Button type="button" variant="ghost" onclick={() => (revising = false)}>Cancel</Button>
						<Button type="submit" disabled={busy || !feedback.trim()}>Ask for the changes</Button>
					</div>
				</form>
			{:else if option === v.recommended}
				<Button variant="outline" disabled={busy} onclick={() => (revising = true)}>
					Ask for changes
				</Button>
				<Button disabled={busy} onclick={approve}>Approve and start</Button>
			{:else}
				<Button variant="ghost" disabled={busy} onclick={() => (picked = v.recommended)}>
					Back to the recommendation
				</Button>
				<Button
					disabled={busy}
					onclick={() => {
						feedback = `Plan option ${option} ("${v.options[option]?.title}") instead of the recommended one, with tasks for it.`;
						void revise();
					}}
				>
					Plan this option instead
				</Button>
			{/if}
		</DecisionBar>
	{/if}
</div>
