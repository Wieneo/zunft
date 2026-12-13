<script lang="ts">
	// The Zunft seal: a Z inside a ring of marks, like a guild's stamp. `inverse` is for dark
	// backgrounds. Same drawing as docs/src/assets/logo.svg.
	let { class: className = '', inverse = false }: { class?: string; inverse?: boolean } = $props();

	const bg = $derived(inverse ? '#ffffff' : '#4f3df5');
	const ring = $derived(inverse ? '#4f3df5' : '#c9c2ff');
	const z = $derived(inverse ? '#4f3df5' : '#ffffff');
	const dots = Array.from({ length: 24 }, (_, i) => {
		const a = (2 * Math.PI * i) / 24 - Math.PI / 2;
		return { cx: 32 + 28.7 * Math.cos(a), cy: 32 + 28.7 * Math.sin(a) };
	});
</script>

<svg class={className} viewBox="0 0 64 64" aria-hidden="true">
	<circle cx="32" cy="32" r="32" fill={bg} />
	<circle cx="32" cy="32" r="25.2" fill="none" stroke={ring} stroke-width="1.6" />
	<g fill={ring}>
		{#each dots as d, i (i)}<circle cx={d.cx} cy={d.cy} r="1.05" />{/each}
	</g>
	<path
		d="M22.5 22.5h19l-19 19h19"
		fill="none"
		stroke={z}
		stroke-width="5.2"
		stroke-linecap="round"
		stroke-linejoin="round"
	/>
</svg>
