<script lang="ts">
	import { createQuery, useQueryClient } from '@tanstack/svelte-query';
	import { goto } from '$app/navigation';
	import { resolve } from '$app/paths';
	import { toast } from 'svelte-sonner';
	import * as Dialog from '#lib/components/ui/dialog/index.js';
	import * as Select from '#lib/components/ui/select/index.js';
	import { Button } from '#lib/components/ui/button/index.js';
	import { Input } from '#lib/components/ui/input/index.js';
	import { Label } from '#lib/components/ui/label/index.js';
	import { Textarea } from '#lib/components/ui/textarea/index.js';
	import AgentBadge from '#lib/components/AgentBadge.svelte';
	import { agents, type Role } from '#lib/agents.js';
	import { api, unwrap, type ReviewRequest, type WorkItem } from '#lib/api/client.js';
	import { reposQuery } from '#lib/queries.js';
	import { newTask } from '#lib/new-task.svelte.js';
	import { cn } from '#lib/utils.js';

	// One dialog for everything the guild can be asked to do: the Engineer changes code (a work
	// item), QA reviews a branch (a review request), the Auditor audits and the Indexer summarises
	// a repository.
	const qc = useQueryClient();
	const repos = createQuery(() => ({ ...reposQuery(), enabled: newTask.open }));
	const active = $derived((repos.data ?? []).filter((r) => !r.archivedAt));

	let role = $state<Role>('engineer');
	let form = $state({ repoId: '', title: '', base: '', head: '', description: '' });
	let busy = $state(false);
	const repo = $derived(active.find((r) => r.id === form.repoId));

	// Fill the form each time the dialog opens, from the preset and the first repository.
	let wasOpen = false;
	$effect(() => {
		const open = newTask.open;
		if (open && !wasOpen) {
			const p = newTask.preset;
			role = p.role ?? 'engineer';
			form = {
				repoId: p.repoId ?? '',
				title: p.title ?? '',
				base: '',
				head: '',
				description: p.description ?? ''
			};
		}
		wasOpen = open;
	});
	$effect(() => {
		if (!newTask.open || form.repoId || !active.length) return;
		const byName = newTask.preset.repoName;
		form.repoId = (byName && active.find((r) => r.name === byName)?.id) || active[0].id;
	});
	$effect(() => {
		if (repo && !form.base) form.base = repo.defaultBranch;
	});

	const next: Record<Role, string[]> = {
		architect: [
			'Reads the repository, the repositories related to it and team memory.',
			'Proposes up to three options, each with the code it rests on, and the tickets for the one it recommends.',
			'You approve an option in Work, or ask for changes; the tickets start when you approve.'
		],
		engineer: [
			'Plans the change and makes it in a sandbox, on a new branch.',
			'Runs the tests and submits the change with its diff.',
			'Nothing is pushed until a person acks it in Work.'
		],
		qa: [
			'Reads the change between base and head, the code around it and team memory.',
			'Drafts a review with comments on files and lines.',
			'You decide what happens with the review.'
		],
		auditor: [
			'Reads the repository at its newest commit.',
			'Reports only findings it can show in a file; Zunft checks each one.',
			'Findings appear in Work, where you open a case for them or dismiss them.'
		],
		indexer: [
			'Reads the repository at its newest commit.',
			'Writes the summary again and finds the services in it.',
			'The summary shows on the repository page.'
		],
		compactor: [
			'Checks the open findings a related repository could handle: security, reliability, operations, configuration.',
			'Reads the related repositories from the map, and shows the file that handles each one it finds.',
			'You decide in Work; nothing is dismissed before.'
		]
	};
	const submitLabel: Record<Role, string> = {
		architect: 'Ask the Architect',
		engineer: 'Start the Engineer',
		qa: 'Request the review',
		auditor: 'Audit now',
		indexer: 'Summarise now',
		compactor: 'Check findings now'
	};
	const needsTitle = $derived(role === 'engineer' || role === 'qa' || role === 'architect');

	async function submit(e: SubmitEvent) {
		e.preventDefault();
		if (!repo) return;
		busy = true;
		try {
			if (role === 'architect') {
				const d = await unwrap(
					api.POST('/api/designs', {
						body: {
							repoId: repo.id,
							title: form.title,
							description: form.description,
							findingId: newTask.preset.findingId,
							caseId: newTask.preset.caseId
						}
					})
				);
				toast.success('Case opened. The Architect has started on a design.');
				newTask.open = false;
				await goto(resolve('/(app)/work/cases/[id]', { id: d.caseId }));
			} else if (role === 'engineer') {
				const w = (await unwrap(
					api.POST('/api/work-items', {
						body: {
							repoId: repo.id,
							title: form.title,
							base: form.base,
							description: form.description,
							start: true,
							findingId: newTask.preset.findingId,
							caseId: newTask.preset.caseId
						}
					})
				)) as WorkItem;
				toast.success(
					newTask.preset.caseId
						? 'Ticket added to the case. The Engineer has started.'
						: newTask.preset.findingId
							? 'Case opened, the finding acknowledged. The Engineer has started.'
							: 'Case opened. The Engineer has started.'
				);
				newTask.open = false;
				await goto(resolve('/(app)/work/cases/[id]', { id: w.caseId }));
			} else if (role === 'qa') {
				const rr = (await unwrap(
					api.POST('/api/review-requests', {
						body: {
							repoId: repo.id,
							title: form.title,
							base: form.base,
							head: form.head,
							description: form.description
						}
					})
				)) as ReviewRequest;
				toast.success('Review requested. QA has started.');
				newTask.open = false;
				await goto(resolve('/(app)/work/cases/[id]', { id: rr.caseId }));
			} else if (role === 'compactor') {
				const c = await unwrap(
					api.POST('/api/repos/{id}/check-findings', { params: { path: { id: repo.id } } })
				);
				toast.success(
					c.status === 'queued'
						? 'Check queued. It starts when a slot is free.'
						: c.status === 'done'
							? c.error || 'Nothing to check.'
							: 'The Compactor has started.'
				);
				newTask.open = false;
				await goto(resolve('/(app)/knowledge/repos/[id]', { id: repo.id }));
			} else if (role === 'auditor') {
				const a = await unwrap(
					api.POST('/api/repos/{id}/audit', { params: { path: { id: repo.id } } })
				);
				toast.success(a.status === 'queued' ? 'Audit queued.' : 'The Auditor has started.');
				newTask.open = false;
				await goto(resolve('/(app)/knowledge/repos/[id]', { id: repo.id }));
			} else {
				await unwrap(api.POST('/api/repos/{id}/summarize', { params: { path: { id: repo.id } } }));
				toast.success('The Indexer summarises the repository again.');
				newTask.open = false;
				await goto(resolve('/(app)/knowledge/repos/[id]', { id: repo.id }));
			}
			for (const key of [
				'work-items',
				'review-requests',
				'runs',
				'repo-audit',
				'repo-summary',
				'repo-compaction',
				'findings'
			]) {
				void qc.invalidateQueries({ queryKey: [key] });
			}
		} catch (err) {
			toast.error(err instanceof Error ? err.message : String(err));
		} finally {
			busy = false;
		}
	}
</script>

<Dialog.Root bind:open={newTask.open}>
	<Dialog.Content class="gap-0 overflow-hidden p-0 sm:max-w-2xl">
		<form onsubmit={submit} class="flex max-h-[calc(100dvh-2rem)] flex-col">
			<div class="flex flex-col gap-5 overflow-y-auto px-7 pt-6 pb-5">
				<Dialog.Header>
					<Dialog.Title class="font-display text-3xl font-bold tracking-tight">
						{newTask.preset.caseId
							? role === 'architect'
								? 'Ask the Architect for a design'
								: 'Add a ticket to the case'
							: 'Give the guild a task'}
					</Dialog.Title>
					{#if newTask.preset.caseTitle}
						<p class="text-sm text-muted-foreground">{newTask.preset.caseTitle}</p>
					{/if}
					<Dialog.Description class="sr-only">
						Choose an agent and a repository, then describe the task.
					</Dialog.Description>
				</Dialog.Header>

				<fieldset
					class={cn(
						'flex flex-col gap-2',
						newTask.preset.caseId && newTask.preset.role !== 'architect' && 'hidden'
					)}
				>
					<legend class="mb-2 text-sm font-semibold">Who takes it?</legend>
					<div class="grid grid-cols-2 gap-2 sm:grid-cols-3">
						{#each agents as a (a.role)}
							<button
								type="button"
								aria-pressed={role === a.role}
								onclick={() => (role = a.role)}
								class={cn(
									'flex min-w-0 flex-col gap-1.5 rounded-xl border-2 p-3 text-left transition-colors',
									role === a.role ? 'border-primary bg-muted' : 'border-border hover:bg-muted/60'
								)}
							>
								<AgentBadge role={a.role} size="sm" />
								<span class="font-semibold">{a.name}</span>
								<span class="text-xs text-muted-foreground">
									{a.role === 'architect'
										? 'Plan a change'
										: a.role === 'engineer'
											? 'Change code'
											: a.role === 'qa'
												? 'Review a branch'
												: a.role === 'auditor'
													? 'Look for risks'
													: a.role === 'compactor'
														? 'Check findings'
														: 'Summarise again'}
								</span>
							</button>
						{/each}
					</div>
				</fieldset>

				<div class={cn('grid gap-3', role === 'engineer' && 'sm:grid-cols-[1fr_9rem]')}>
					<div class="flex min-w-0 flex-col gap-2">
						<Label for="nt-repo">Repository</Label>
						<Select.Root
							type="single"
							bind:value={form.repoId}
							onValueChange={(v) => {
								const r = active.find((x) => x.id === v);
								if (r) form.base = r.defaultBranch;
							}}
						>
							<Select.Trigger id="nt-repo" class="w-full">
								{repo?.name ?? (repos.isPending ? 'Loading…' : 'Choose…')}
							</Select.Trigger>
							<Select.Content>
								{#each active as r (r.id)}
									<Select.Item value={r.id} label={r.name}>{r.name}</Select.Item>
								{/each}
							</Select.Content>
						</Select.Root>
					</div>
					{#if role === 'engineer'}
						<div class="flex flex-col gap-2">
							<Label for="nt-base">From branch</Label>
							<Input id="nt-base" bind:value={form.base} required class="font-mono" />
						</div>
					{/if}
				</div>

				{#if role === 'qa'}
					<div class="grid grid-cols-2 gap-3">
						<div class="flex flex-col gap-2">
							<Label for="nt-base">Base</Label>
							<Input id="nt-base" bind:value={form.base} required class="font-mono" />
						</div>
						<div class="flex flex-col gap-2">
							<Label for="nt-head">Branch to review</Label>
							<Input
								id="nt-head"
								bind:value={form.head}
								required
								class="font-mono"
								placeholder="feature-branch"
							/>
						</div>
					</div>
				{/if}

				{#if needsTitle}
					<div class="flex flex-col gap-2">
						<Label for="nt-title">Title</Label>
						<Input
							id="nt-title"
							bind:value={form.title}
							required
							maxlength={200}
							placeholder={role === 'engineer'
								? 'Readiness probe for billing-api'
								: role === 'architect'
									? 'Verify webhook signatures'
									: 'Rollout safety of the new probe'}
						/>
					</div>
					<div class="flex flex-col gap-2">
						<Label for="nt-desc">
							{role === 'engineer'
								? 'What should change?'
								: role === 'architect'
									? 'What should the design solve?'
									: 'What to look at (optional)'}
						</Label>
						<Textarea
							id="nt-desc"
							bind:value={form.description}
							rows={role === 'qa' ? 3 : 5}
							maxlength={20000}
							placeholder={role === 'engineer'
								? 'What to change, acceptance criteria, where to look.'
								: role === 'architect'
									? 'The problem, constraints, what must keep working.'
									: 'For example: can this take billing down during a deploy?'}
						/>
					</div>
				{/if}

				<div class="flex flex-col gap-2.5 rounded-xl bg-muted p-4">
					<span class="text-sm font-semibold">What happens next</span>
					<ol class="flex flex-col gap-2">
						{#each next[role] as text, i (text)}
							<li class="flex items-start gap-2.5 text-sm">
								<span
									class={cn(
										'grid size-5.5 shrink-0 place-items-center rounded-full text-xs font-bold',
										i === 2 ? 'bg-attention-soft text-warning' : 'bg-background'
									)}
								>
									{i + 1}
								</span>
								{text}
							</li>
						{/each}
					</ol>
				</div>
			</div>
			<div class="flex flex-wrap items-center justify-end gap-2 border-t bg-muted/50 px-7 py-4">
				{#if repos.data && active.length === 0}
					<span class="mr-auto text-sm text-muted-foreground">
						Add a repository under Settings first.
					</span>
				{/if}
				<Button type="button" variant="outline" onclick={() => (newTask.open = false)}>
					Cancel
				</Button>
				<Button type="submit" disabled={busy || !repo}>{submitLabel[role]}</Button>
			</div>
		</form>
	</Dialog.Content>
</Dialog.Root>
