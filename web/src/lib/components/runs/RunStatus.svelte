<script lang="ts">
	import LoaderCircle from '@lucide/svelte/icons/loader-circle';
	import { Badge } from '#lib/components/ui/badge/index.js';

	let { status }: { status: string } = $props();

	const labels: Record<string, string> = {
		queued: 'Queued',
		running: 'Running',
		succeeded: 'Done',
		failed: 'Failed',
		cancelled: 'Cancelled',
		timed_out: 'Timed out'
	};
</script>

{#if status === 'running' || status === 'queued'}
	<Badge variant="secondary" class="gap-1 text-primary">
		<LoaderCircle class="size-3 animate-spin" aria-hidden="true" />{labels[status]}
	</Badge>
{:else if status === 'failed' || status === 'timed_out'}
	<Badge variant="destructive">{labels[status]}</Badge>
{:else if status === 'cancelled'}
	<Badge variant="outline" class="text-muted-foreground">{labels[status]}</Badge>
{:else}
	<Badge variant="outline">{labels[status] ?? status}</Badge>
{/if}
