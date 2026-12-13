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
	import Segmented from '#lib/components/Segmented.svelte';
	import { api, unwrap, type ReviewRequest } from '#lib/api/client.js';
	import { reposQuery } from '#lib/queries.js';
	import { newCase } from '#lib/new-case.svelte.js';
	import { cn } from '#lib/utils.js';

	// A case starts here: someone says what should change, and where. Nobody picks an agent: the
	// case goes its way from there (D112). The one other kind of case a person opens is a review
	// of a branch. What agents do for a repository on request (summarise it, audit it, check its
	// findings) isn't a case and is on the repository's page.
	type Kind = 'change' | 'review';
	const qc = useQueryClient();
	const repos = createQuery(() => ({ ...reposQuery(), enabled: newCase.open }));
	const active = $derived((repos.data ?? []).filter((r) => !r.archivedAt));

	let kind = $state<Kind>('change');
	let form = $state({ repoId: '', title: '', base: '', head: '', description: '' });
	let busy = $state(false);
	const repo = $derived(active.find((r) => r.id === form.repoId));
	// A change for a finding or into an open case is a change: there is nothing to choose.
	const fixed = $derived(!!newCase.preset.caseId || !!newCase.preset.findingId);

	// Fill the form each time the dialog opens, from the preset and the first repository.
	let wasOpen = false;
	$effect(() => {
		const open = newCase.open;
		if (open && !wasOpen) {
			const p = newCase.preset;
			kind = p.kind ?? 'change';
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
		if (!newCase.open || form.repoId || !active.length) return;
		const byName = newCase.preset.repoName;
		form.repoId = (byName && active.find((r) => r.name === byName)?.id) || active[0].id;
	});
	$effect(() => {
		if (repo && !form.base) form.base = repo.defaultBranch;
	});

	const next: Record<Kind, string[]> = {
		change: [
			'The Architect plans it: which repositories change, and one task for each.',
			'The Engineer makes each task in a sandbox, on a new branch, and QA reviews the changes.',
			"You approve the plan only when Zunft can't find the code it quotes. Nothing is pushed until a person acks it in Work."
		],
		review: [
			'QA reads the change between base and head, the code around it and team memory.',
			'It drafts a review with comments on files and lines.',
			'You decide what happens with the review.'
		]
	};

	async function submit(e: SubmitEvent) {
		e.preventDefault();
		if (!repo) return;
		busy = true;
		try {
			let caseId: string;
			if (kind === 'change') {
				const opened = await unwrap(
					api.POST('/api/cases', {
						body: {
							repoId: repo.id,
							title: form.title,
							description: form.description,
							findingId: newCase.preset.findingId,
							caseId: newCase.preset.caseId
						}
					})
				);
				toast.success(
					opened.designId
						? newCase.preset.caseId
							? 'Added to the case. The Architect plans it first.'
							: 'Case opened. The Architect plans it first.'
						: 'Case opened. The Engineer has started.'
				);
				caseId = opened.caseId;
			} else {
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
				toast.success('Case opened. QA has started on the review.');
				caseId = rr.caseId;
			}
			newCase.open = false;
			await goto(resolve('/(app)/work/cases/[id]', { id: caseId }));
			for (const key of ['cases', 'case', 'work-items', 'review-requests', 'runs', 'findings']) {
				void qc.invalidateQueries({ queryKey: [key] });
			}
		} catch (err) {
			toast.error(err instanceof Error ? err.message : String(err));
		} finally {
			busy = false;
		}
	}
</script>

<Dialog.Root bind:open={newCase.open}>
	<Dialog.Content class="gap-0 overflow-hidden p-0 sm:max-w-2xl">
		<form onsubmit={submit} class="flex max-h-[calc(100dvh-2rem)] flex-col">
			<div class="flex flex-col gap-5 overflow-y-auto px-7 pt-6 pb-5">
				<Dialog.Header>
					<Dialog.Title class="font-display text-3xl font-bold tracking-tight">
						{newCase.preset.caseId ? 'Add a change to the case' : 'New case'}
					</Dialog.Title>
					{#if newCase.preset.caseTitle}
						<p class="text-sm text-muted-foreground">{newCase.preset.caseTitle}</p>
					{/if}
					<Dialog.Description class="sr-only">
						Choose a repository and describe what the case is about.
					</Dialog.Description>
				</Dialog.Header>

				{#if !fixed}
					<Segmented
						label="What the case is"
						items={[
							{ id: 'change', label: 'A change' },
							{ id: 'review', label: 'A review of a branch' }
						]}
						value={kind}
						onchange={(k) => (kind = k)}
					/>
				{/if}

				<div class="flex min-w-0 flex-col gap-2">
					<Label for="nc-repo">
						{kind === 'change' ? 'Repository it starts in' : 'Repository'}
					</Label>
					<Select.Root
						type="single"
						bind:value={form.repoId}
						onValueChange={(v) => {
							const r = active.find((x) => x.id === v);
							if (r) form.base = r.defaultBranch;
						}}
					>
						<Select.Trigger id="nc-repo" class="w-full">
							{repo?.name ?? (repos.isPending ? 'Loading…' : 'Choose…')}
						</Select.Trigger>
						<Select.Content>
							{#each active as r (r.id)}
								<Select.Item value={r.id} label={r.name}>{r.name}</Select.Item>
							{/each}
						</Select.Content>
					</Select.Root>
				</div>

				{#if kind === 'review'}
					<div class="grid grid-cols-2 gap-3">
						<div class="flex flex-col gap-2">
							<Label for="nc-base">Base</Label>
							<Input id="nc-base" bind:value={form.base} required class="font-mono" />
						</div>
						<div class="flex flex-col gap-2">
							<Label for="nc-head">Branch to review</Label>
							<Input
								id="nc-head"
								bind:value={form.head}
								required
								class="font-mono"
								placeholder="feature-branch"
							/>
						</div>
					</div>
				{/if}

				<div class="flex flex-col gap-2">
					<Label for="nc-title">Title</Label>
					<Input
						id="nc-title"
						bind:value={form.title}
						required
						maxlength={200}
						placeholder={kind === 'change'
							? 'Readiness probe for billing-api'
							: 'Rollout safety of the new probe'}
					/>
				</div>
				<div class="flex flex-col gap-2">
					<Label for="nc-desc">
						{kind === 'change' ? 'What should change?' : 'What to look at (optional)'}
					</Label>
					<Textarea
						id="nc-desc"
						bind:value={form.description}
						rows={kind === 'review' ? 3 : 5}
						maxlength={20000}
						placeholder={kind === 'change'
							? 'What to change, what must keep working, where to look.'
							: 'For example: can this take billing down during a deploy?'}
					/>
				</div>

				<div class="flex flex-col gap-2.5 rounded-xl bg-muted p-4">
					<span class="text-sm font-semibold">What happens next</span>
					<ol class="flex flex-col gap-2">
						{#each next[kind] as text, i (text)}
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
				<Button type="button" variant="outline" onclick={() => (newCase.open = false)}>
					Cancel
				</Button>
				<Button type="submit" disabled={busy || !repo}>
					{newCase.preset.caseId
						? 'Add to the case'
						: kind === 'change'
							? 'Open the case'
							: 'Request the review'}
				</Button>
			</div>
		</form>
	</Dialog.Content>
</Dialog.Root>
