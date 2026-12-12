<script lang="ts">
	import { useQueryClient } from '@tanstack/svelte-query';
	import { toast } from 'svelte-sonner';
	import HintButton from '#lib/components/HintButton.svelte';
	import { api, unwrap } from '#lib/api/client.js';

	// A task whose change was pushed as a branch, without a pull request, waits for someone to
	// merge the branch (D111). Zunft recognises the merge after a fetch of the repository, also a
	// squash or a rebase, by the changes being there. Where it can't, a person says it is merged.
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
		hint="For a merge Zunft doesn’t recognise. It sees merge commits, squashes and rebases; not when the same lines changed again on {into} since, or the branch was gone before it fetched it."
		onclick={merged}
	>
		It’s merged
	</HintButton>
</div>
