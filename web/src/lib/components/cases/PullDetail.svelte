<script lang="ts">
	import { createQuery, useQueryClient } from '@tanstack/svelte-query';
	import { toast } from 'svelte-sonner';
	import ExternalLink from '@lucide/svelte/icons/external-link';
	import { Button } from '#lib/components/ui/button/index.js';
	import DecisionBar from '#lib/components/DecisionBar.svelte';
	import HintButton from '#lib/components/HintButton.svelte';
	import Ago from '#lib/components/Ago.svelte';
	import Prose from '#lib/components/Prose.svelte';
	import Section from '#lib/components/Section.svelte';
	import { api, unwrap, type CaseGate } from '#lib/api/client.js';
	import { caseQuery } from '#lib/queries.js';

	// A change Zunft pushed whose pull request a person opens (D124). Whoever opens it is its
	// author, so the repository's review rules ask someone else to review it: a pull request the
	// bot opened could be approved by one person alone. The code host's form comes filled in;
	// Zunft hears of the pull request from GitHub, and the decision goes away by itself.
	let { gate, caseId }: { gate: CaseGate; caseId: string } = $props();

	const qc = useQueryClient();
	const query = createQuery(() => caseQuery(caseId));
	const t = $derived(query.data?.tickets.find((x) => x.id === gate.ticketId));
	const cs = $derived(t?.changeSet);
	const files = $derived(cs?.files ?? []);
	const added = $derived(files.reduce((n, f) => n + f.added, 0));
	const deleted = $derived(files.reduce((n, f) => n + f.deleted, 0));
	let busy = $state(false);

	async function merged() {
		if (!t) return;
		busy = true;
		try {
			await unwrap(api.POST('/api/work-items/{id}/merged', { params: { path: { id: t.id } } }));
			for (const key of ['case', 'cases', 'work-item', 'work-items']) {
				void qc.invalidateQueries({ queryKey: [key] });
			}
			toast.success(`Noted: it is on ${t.repo.defaultBranch}.`);
		} catch (err) {
			toast.error(err instanceof Error ? err.message : String(err));
		} finally {
			busy = false;
		}
	}
</script>

{#if t && cs && t.outbox?.openPullUrl}
	<div class="flex flex-1 flex-col gap-5 px-(--pad,0px) pt-1 text-sm">
		<p class="max-w-[46rem] text-[13px] leading-5 text-muted-foreground">
			<span class="font-medium text-foreground">
				Zunft pushed the change
			</span>{#if t.outbox.finishedAt},
				<Ago at={t.outbox.finishedAt} />{/if}, as
			<span class="font-mono text-xs [overflow-wrap:anywhere] text-foreground">{cs.branch}</span>
			in {t.repo.name}{t.outbox.decidedBy ? `; ${t.outbox.decidedBy} acked it` : ''}. It has no pull
			request yet.
		</p>
		<Section title="What the Engineer changed">
			{#snippet note()}
				{t.title}
				{#if files.length}
					·
					<span class="font-mono text-xs">
						<span class="text-success">+{added}</span>
						<span class="text-destructive">−{deleted}</span>
					</span>
				{/if}
			{/snippet}
			<Prose text={cs.summary} lines={12} />
		</Section>

		<DecisionBar>
			{#snippet note()}
				Whoever opens the pull request is its author, so someone else has to review it. The form
				comes filled in with the task and what the Engineer did. Zunft links the pull request to
				this task once GitHub tells of it.
			{/snippet}
			<HintButton
				variant="ghost"
				disabled={busy}
				hint="For a branch someone merged without a pull request, where Zunft doesn’t recognise the merge after its next fetch."
				onclick={merged}
			>
				It’s merged
			</HintButton>
			<Button href={t.outbox.openPullUrl} target="_blank" rel="external noopener noreferrer">
				Open the pull request <ExternalLink class="size-3.5" />
			</Button>
		</DecisionBar>
	</div>
{:else if query.isPending}
	<p class="p-6 text-muted-foreground">Loading…</p>
{:else}
	<p class="p-6 text-muted-foreground">Someone opened it meanwhile.</p>
{/if}
