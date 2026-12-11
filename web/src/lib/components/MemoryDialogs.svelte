<script lang="ts" module>
	export type DialogKind = 'edit' | 'reject' | 'share';
</script>

<script lang="ts">
	import { useQueryClient } from '@tanstack/svelte-query';
	import * as Dialog from '#lib/components/ui/dialog/index.js';
	import { Button } from '#lib/components/ui/button/index.js';
	import { Textarea } from '#lib/components/ui/textarea/index.js';
	import { Label } from '#lib/components/ui/label/index.js';
	import ScopePicker from '#lib/components/ScopePicker.svelte';
	import type { MemoryEntry } from '#lib/api/client.js';
	import { act, memoryApi, type SharedScope } from '#lib/memory.js';

	// One dialog for the three memory changes that need input: edit, reject and share.
	let { entry, kind = $bindable() }: { entry: MemoryEntry | null; kind: DialogKind | null } =
		$props();

	const qc = useQueryClient();
	let content = $state('');
	let note = $state('');
	let scope = $state<SharedScope>('team');
	let scopeRef = $state('');
	let busy = $state(false);
	// What the dialog shows; kept while it animates closed, so it doesn't flash empty.
	let shown = $state<DialogKind | null>(null);

	// Fill the form whenever a dialog opens.
	$effect(() => {
		if (kind && entry) {
			shown = kind;
			content = entry.content;
			note = '';
			scope = entry.scope === 'personal' ? 'team' : entry.scope;
			scopeRef = entry.scopeRef;
		}
	});

	const titles: Record<DialogKind, string> = {
		edit: 'Edit entry',
		reject: 'Reject entry',
		share: 'Share with the team'
	};

	async function submit(e: SubmitEvent) {
		e.preventDefault();
		if (!entry || !kind) return;
		busy = true;
		const id = entry.id;
		const ok =
			kind === 'edit'
				? await act(
						qc,
						() =>
							memoryApi.edit(
								id,
								entry.scope === 'personal' ? { content } : { content, scope, scopeRef }
							),
						entry.status === 'confirmed' && entry.scope !== 'personal'
							? 'Changes saved. The memory requires confirmation again.'
							: 'Changes saved.'
					)
				: kind === 'reject'
					? await act(qc, () => memoryApi.reject(id, note), 'Memory rejected.')
					: await act(
							qc,
							() => memoryApi.share(id, scope, scopeRef),
							'Memory proposed. It requires confirmation by another team member.'
						);
		busy = false;
		if (ok) kind = null;
	}
</script>

<Dialog.Root
	open={kind !== null}
	onOpenChange={(o) => {
		if (!o) kind = null;
	}}
>
	<Dialog.Content class="sm:max-w-lg">
		{#if shown && entry}
			<form class="flex flex-col gap-5" onsubmit={submit}>
				<Dialog.Header>
					<Dialog.Title>{titles[shown]}</Dialog.Title>
					<Dialog.Description>
						{#if shown === 'reject'}
							The memory is removed from the review queue. The note is recorded in the audit log.
						{:else if shown === 'share'}
							Creates a copy in the selected scope. Agents use it after another team member confirms
							it. Your personal memory remains unchanged.
						{:else if entry.scope !== 'personal' && entry.status === 'confirmed'}
							Edited shared memories require confirmation again.
						{:else}
							A single, self-contained fact.
						{/if}
					</Dialog.Description>
				</Dialog.Header>

				{#if shown === 'edit'}
					<div class="flex flex-col gap-2">
						<Label for="mem-content">Entry</Label>
						<Textarea id="mem-content" bind:value={content} rows={4} required maxlength={4000} />
					</div>
				{:else if shown === 'reject'}
					<blockquote class="rounded-md bg-muted px-4 py-3 text-sm">{entry.content}</blockquote>
					<div class="flex flex-col gap-2">
						<Label for="mem-note">Why? (optional)</Label>
						<Textarea id="mem-note" bind:value={note} rows={3} maxlength={500} />
					</div>
				{:else}
					<blockquote class="rounded-md bg-muted px-4 py-3 text-sm">{entry.content}</blockquote>
				{/if}

				{#if shown === 'share' || (shown === 'edit' && entry.scope !== 'personal')}
					<ScopePicker bind:scope bind:scopeRef idPrefix="mem" />
				{/if}

				<Dialog.Footer>
					<Button type="button" variant="outline" onclick={() => (kind = null)}>Cancel</Button>
					<Button
						type="submit"
						disabled={busy}
						variant={shown === 'reject' ? 'destructive' : 'default'}
					>
						{shown === 'reject' ? 'Reject' : shown === 'share' ? 'Propose' : 'Save'}
					</Button>
				</Dialog.Footer>
			</form>
		{/if}
	</Dialog.Content>
</Dialog.Root>
