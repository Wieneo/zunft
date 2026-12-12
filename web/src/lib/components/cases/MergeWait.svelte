<script lang="ts">
	import { useQueryClient } from '@tanstack/svelte-query';
	import { toast } from 'svelte-sonner';
	import HintButton from '#lib/components/HintButton.svelte';
	import { api, unwrap } from '#lib/api/client.js';

	// A task whose change was pushed as a branch, without a pull request, waits for someone to
	// merge the branch (D111). Zunft sees the merge after a fetch of the repository; a squash or
	// a rebase makes new commits it can't see, so a person can say it is merged.
	let {
		taskId,
		title = '',
		branch,
		into
	}: { taskId: string; title?: string; branch: string; into: string } = $props();

	const qc = useQueryClient();
	let busy = $state(false);

	async function merged() {
		busy = true;
		try {
			await unwrap(api.POST('/api/work-items/{id}/merged', { params: { path: { id: taskId } } }));
			for (const key of ['case', 'cases', 'work-item', 'work-items']) {
				void qc.invalidateQueries({ queryKey: [key] });
			}
			toast.success(`Noted: it is on ${into}.`);
		} catch (err) {
			toast.error(err instanceof Error ? err.message : String(err));
		} finally {
			busy = false;
		}
	}
</script>

<div class="flex flex-wrap items-center gap-x-4 gap-y-2 text-[13px] leading-5">
	<p class="max-w-[46rem] min-w-0 flex-[1_1_20rem] text-muted-foreground">
		{#if title}<span class="font-medium text-foreground">{title}:</span> the{:else}The{/if}
		change is pushed as
		<span class="font-mono text-xs [overflow-wrap:anywhere] text-foreground">{branch}</span>
		and waits for someone to merge it into
		<span class="font-mono text-xs text-foreground">{into}</span>. Zunft looks for it there each
		time it fetches the repository, and goes on by itself.
	</p>
	<HintButton
		size="sm"
		variant="outline"
		disabled={busy}
		hint="For a merge Zunft can’t see: a squash or a rebase makes new commits, so the pushed ones never show up on {into}."
		onclick={merged}
	>
		It’s merged
	</HintButton>
</div>
