<script lang="ts">
	import type { Case } from '#lib/api/client.js';
	import Rail from '#lib/components/Rail.svelte';
	import { stageColor, stageStanding } from '#lib/cases.js';

	// A case's stages as a rail. The same rail tops a case's page and the case in Work, so the two
	// read as one thing. With `anchors`, each stage scrolls to its part of the page.
	let {
		c,
		anchors = false,
		class: className = ''
	}: { c: Case; anchors?: boolean; class?: string } = $props();

	const steps = $derived(
		c.stages.map((s) => ({
			id: s.name,
			label: s.label,
			words: stageStanding(c, s),
			state: s.state,
			color: stageColor(s.role)
		}))
	);
</script>

<Rail {steps} label="Stages" {anchors} class={className} />
