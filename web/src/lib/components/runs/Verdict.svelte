<script lang="ts">
	import { Badge } from '#lib/components/ui/badge/index.js';

	let { verdict }: { verdict: string } = $props();
</script>

{#if verdict === 'request_changes'}
	<Badge variant="outline" class="border-warning text-warning">Changes requested</Badge>
{:else if verdict === 'approve'}
	<Badge variant="outline" class="border-primary text-primary">Approved</Badge>
{:else}
	<Badge variant="secondary">Comments</Badge>
{/if}
