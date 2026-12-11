<script lang="ts">
	import { agentOf } from '#lib/agents.js';
	import { cn } from '#lib/utils.js';

	// An agent's mark: its icon on its colour. The name goes next to it, so the colour is never the
	// only clue.
	let {
		role,
		size = 'md',
		class: className = ''
	}: { role: string; size?: 'sm' | 'md' | 'lg'; class?: string } = $props();

	const agent = $derived(agentOf(role));
	const box = $derived(
		size === 'sm'
			? 'size-7 rounded-lg [&_svg]:size-4'
			: size === 'lg'
				? 'size-13 rounded-2xl [&_svg]:size-6'
				: 'size-9 rounded-xl [&_svg]:size-[1.15rem]'
	);
</script>

<span
	class={cn('grid shrink-0 place-items-center text-white', agent.bg, box, className)}
	aria-hidden="true"
>
	<agent.icon strokeWidth={2.2} />
</span>
