<script lang="ts">
	import type { ResolvedPathname } from '$app/types';
	import ArrowLeft from '@lucide/svelte/icons/arrow-left';
	import { cameFrom } from '#lib/came-from.svelte.js';

	// The way back from a page about one thing. Coming from another page of the app, it goes back
	// in the browser's history, so that page is as it was left: its tab, its selection, its
	// scroll. Opened from a link or a bookmark, it goes to `href`. It stays a link, so it can be
	// opened in a new tab.
	let { href, label }: { href: ResolvedPathname; label: string } = $props();

	function back(e: MouseEvent) {
		if (!cameFrom.path || e.button !== 0 || e.metaKey || e.ctrlKey || e.shiftKey || e.altKey)
			return;
		e.preventDefault();
		history.back();
	}
</script>

<a
	{href}
	onclick={back}
	class="-ml-2 flex h-7 items-center gap-1.5 rounded-lg px-2 text-[13px] font-medium text-foreground transition-colors hover:bg-muted"
>
	<ArrowLeft class="size-3.5" />
	{cameFrom.path && cameFrom.path !== href ? 'Back' : label}
</a>
