<script lang="ts">
	import { createQuery, useQueryClient } from '@tanstack/svelte-query';
	import { toast } from 'svelte-sonner';
	import { Button } from '#lib/components/ui/button/index.js';
	import { Textarea } from '#lib/components/ui/textarea/index.js';
	import AgentBadge from '#lib/components/AgentBadge.svelte';
	import { api, unwrap } from '#lib/api/client.js';
	import { caseQuery } from '#lib/queries.js';
	import { openNewTask } from '#lib/new-task.svelte.js';
	import { timeAgo } from '#lib/format.js';

	// The Auditor checked the case's finding again once its work was done, and it still holds
	// (D104): add work, check again after a change outside Zunft, or close the case.
	let { caseId }: { caseId: string } = $props();

	const qc = useQueryClient();
	const query = createQuery(() => caseQuery(caseId));
	const c = $derived(query.data);
	const chk = $derived(c?.check);
	let closing = $state(false);
	let reason = $state('');
	let busy = $state(false);

	async function act(fn: () => Promise<unknown>, done: string) {
		busy = true;
		try {
			await fn();
			void qc.invalidateQueries({ queryKey: ['case', caseId] });
			void qc.invalidateQueries({ queryKey: ['cases'] });
			toast.success(done);
		} catch (err) {
			toast.error(err instanceof Error ? err.message : String(err));
		} finally {
			busy = false;
		}
	}
	const recheck = () =>
		act(
			() => unwrap(api.POST('/api/cases/{id}/recheck', { params: { path: { id: caseId } } })),
			'The Auditor checks the finding again.'
		);
	const close = (e: SubmitEvent) => {
		e.preventDefault();
		return act(
			() =>
				unwrap(
					api.POST('/api/cases/{id}/close', { params: { path: { id: caseId } }, body: { reason } })
				),
			'Case closed.'
		);
	};
</script>

{#if c && chk}
	<div class="flex flex-col gap-4 p-5 text-sm">
		<header class="flex items-start gap-3">
			<AgentBadge role="auditor" size="md" />
			<div class="flex min-w-0 flex-col gap-0.5">
				<span class="text-xs font-semibold tracking-wider text-muted-foreground uppercase">
					Checked again {chk.finishedAt ? timeAgo(chk.finishedAt) : ''}
				</span>
				<h3 class="font-display text-xl leading-snug font-bold">The finding still holds</h3>
				{#if c.finding}<span class="text-muted-foreground">
						{c.finding.title} · {c.finding.repo}
					</span>{/if}
			</div>
		</header>
		<p class="leading-relaxed whitespace-pre-wrap">{chk.reason}</p>
		{#if chk.path}
			<div class="flex flex-col gap-1">
				<span class="font-mono text-xs">{chk.path}:{chk.line}</span>
				<code class="rounded bg-muted px-2 py-1 font-mono text-xs break-all">{chk.quote}</code>
			</div>
		{/if}
		<p class="text-muted-foreground">
			Everything in the case is done, but the Auditor still sees the finding on the default branch.
			Add work for it, check again once something changed, or close the case.
		</p>
		{#if closing}
			<form class="flex flex-col gap-2" onsubmit={close}>
				<Textarea
					bind:value={reason}
					maxlength={1000}
					rows={2}
					aria-label="Why close it?"
					placeholder="Why close it? e.g. The rest is fixed by the gateway move next quarter."
				/>
				<div class="flex justify-end gap-2">
					<Button type="button" variant="ghost" onclick={() => (closing = false)}>Cancel</Button>
					<Button type="submit" variant="destructive" disabled={busy}>Close the case</Button>
				</div>
			</form>
		{:else}
			<div class="flex flex-wrap gap-2">
				<Button
					disabled={busy}
					onclick={() =>
						openNewTask({
							role: 'engineer',
							caseId,
							caseTitle: c.title,
							repoName: c.finding?.repo,
							description: `The Auditor still sees the finding after the case's work: ${chk.reason}`
						})}
				>
					Add a ticket
				</Button>
				<Button variant="outline" disabled={busy} onclick={recheck}>Check again</Button>
				<Button variant="ghost" disabled={busy} onclick={() => (closing = true)}>
					Close the case
				</Button>
			</div>
		{/if}
	</div>
{:else if query.isPending}
	<p class="p-6 text-muted-foreground">Loading…</p>
{/if}
