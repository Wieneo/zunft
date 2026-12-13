<script lang="ts">
	// The Zunft mark: one band folded twice into a Z, its back showing on the diagonal. `inverse`
	// is for dark backgrounds. Same drawing as docs/src/assets/logo.svg and logo-inverse.svg.
	let { class: className = '', inverse = false }: { class?: string; inverse?: boolean } = $props();

	const front = $derived(inverse ? '#ffffff' : '#4f3df5');
	const back = $derived(inverse ? '#a99dff' : '#2b1fa3');
</script>

<svg class={className} viewBox="-2 -2 44 44" aria-hidden="true">
	<polygon points="19.5,12 36.5,12 20.5,28 3.5,28" fill={back} />
	<polygon points="0,0 31.5,0 36.5,12 0,12" fill={front} />
	<polygon points="3.5,28 40,28 40,40 8.5,40" fill={front} />
</svg>
