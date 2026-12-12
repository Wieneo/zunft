<script lang="ts">
	import Check from '@lucide/svelte/icons/check';
	import LoaderCircle from '@lucide/svelte/icons/loader-circle';
	import UserRound from '@lucide/svelte/icons/user-round';
	import Hourglass from '@lucide/svelte/icons/hourglass';
	import CircleAlert from '@lucide/svelte/icons/circle-alert';
	import CircleDashed from '@lucide/svelte/icons/circle-dashed';
	import { cn } from '#lib/utils.js';

	// Where a stage or a case stands, as a small sign before the words: done, something at work
	// (it turns), waiting for a person, waiting for CI or a merge, failed, not yet. The words stay
	// next to it, so the sign is never the only clue.
	let { state, class: className = '' }: { state: string; class?: string } = $props();

	const icons: Record<string, typeof Check> = {
		done: Check,
		active: LoaderCircle,
		you: UserRound,
		ci: Hourglass,
		failed: CircleAlert,
		pending: CircleDashed
	};
	const Icon = $derived(icons[state] ?? CircleDashed);
</script>

<Icon
	class={cn(
		'size-3.5 shrink-0',
		state === 'active' && 'animate-spin motion-reduce:animate-none',
		className
	)}
	strokeWidth={2.4}
	aria-hidden="true"
/>
