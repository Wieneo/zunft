<script lang="ts">
	import LoaderCircle from '@lucide/svelte/icons/loader-circle';
	import { Badge } from '#lib/components/ui/badge/index.js';

	// waits: checked, and in line for QA, which starts once every task of its case is implemented
	// (D113).
	let { status, waits = false }: { status: string; waits?: boolean } = $props();

	const labels: Record<string, string> = {
		pending: 'Uploading',
		checking: 'Checking',
		reviewing: 'QA reviews it',
		revised: 'Revised after QA',
		ready: 'Ready for review',
		rejected: 'Rejected',
		question: 'Question',
		empty: 'No change',
		missing: 'Not uploaded',
		paused: 'Waits for dependencies',
		continued: 'Continued'
	};
</script>

{#if status === 'reviewing' && waits}
	<Badge variant="outline" class="text-muted-foreground">Waits for QA</Badge>
{:else if status === 'pending' || status === 'checking' || status === 'reviewing'}
	<Badge variant="secondary" class="gap-1 text-primary">
		<LoaderCircle class="size-3 animate-spin" aria-hidden="true" />{labels[status]}
	</Badge>
{:else if status === 'ready'}
	<Badge variant="outline" class="border-primary text-primary">{labels[status]}</Badge>
{:else if status === 'question' || status === 'paused'}
	<Badge class="bg-attention text-attention-foreground">{labels[status]}</Badge>
{:else if status === 'rejected' || status === 'missing'}
	<Badge variant="destructive">{labels[status]}</Badge>
{:else}
	<Badge variant="outline" class="text-muted-foreground">{labels[status] ?? status}</Badge>
{/if}
