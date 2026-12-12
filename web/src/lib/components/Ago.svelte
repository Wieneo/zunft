<script lang="ts">
	import { formatDateTime, timeAgo } from '#lib/format.js';

	// How long ago something happened, with the exact time for whoever points at it.
	let { at }: { at: string } = $props();
</script>

<time datetime={at} title={formatDateTime(at)}>{timeAgo(at)}</time>
