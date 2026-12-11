<script lang="ts">
	import * as Select from '#lib/components/ui/select/index.js';
	import { Input } from '#lib/components/ui/input/index.js';
	import { Label } from '#lib/components/ui/label/index.js';
	import { sharedScopes, type SharedScope } from '#lib/memory.js';

	let {
		scope = $bindable('team'),
		scopeRef = $bindable(''),
		idPrefix
	}: { scope: SharedScope; scopeRef: string; idPrefix: string } = $props();

	const current = $derived(sharedScopes.find((s) => s.value === scope));
</script>

<div class="flex flex-col gap-2">
	<Label for="{idPrefix}-scope">Scope</Label>
	<Select.Root type="single" bind:value={scope}>
		<Select.Trigger id="{idPrefix}-scope" class="w-full">{current?.label}</Select.Trigger>
		<Select.Content>
			{#each sharedScopes as s (s.value)}
				<Select.Item value={s.value} label={s.label}>{s.label}</Select.Item>
			{/each}
		</Select.Content>
	</Select.Root>
	<p class="text-sm text-muted-foreground">Used by: {current?.hint}</p>
</div>
{#if scope === 'repo'}
	<div class="flex flex-col gap-2">
		<Label for="{idPrefix}-ref">Repo or service</Label>
		<Input id="{idPrefix}-ref" bind:value={scopeRef} placeholder="e.g. billing-api" />
	</div>
{/if}
