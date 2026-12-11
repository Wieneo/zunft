<script lang="ts">
	import { createQuery, useQueryClient } from '@tanstack/svelte-query';
	import { toast } from 'svelte-sonner';
	import * as Card from '#lib/components/ui/card/index.js';
	import * as DropdownMenu from '#lib/components/ui/dropdown-menu/index.js';
	import { Button } from '#lib/components/ui/button/index.js';
	import { Input } from '#lib/components/ui/input/index.js';
	import PageHeader from '#lib/components/PageHeader.svelte';
	import { api, unwrap, type InternalName } from '#lib/api/client.js';
	import { internalNamesQuery } from '#lib/queries.js';
	import { cn } from '#lib/utils.js';

	// The names that never leave Zunft (egress.md): added by hand, and those Zunft derives.
	// Distinctive names are refused in any spelling; names made of ordinary words as code writes
	// them, and as plain words the judge decides (D79).
	const qc = useQueryClient();
	const names = createQuery(() => internalNamesQuery());
	const manual = $derived(names.data?.filter((n) => n.source === 'manual') ?? []);
	const known = $derived(names.data?.filter((n) => n.source !== 'manual') ?? []);
	const distinctive = $derived(known.filter((n) => !n.ordinary));
	const ordinary = $derived(known.filter((n) => n.ordinary));

	let newName = $state('');
	async function addName(e: SubmitEvent) {
		e.preventDefault();
		try {
			await unwrap(api.POST('/api/internal-names', { body: { text: newName } }));
			newName = '';
			refresh();
		} catch (err) {
			toast.error(err instanceof Error ? err.message : String(err));
		}
	}

	async function removeName(id: string) {
		try {
			await unwrap(api.DELETE('/api/internal-names/{id}', { params: { path: { id } } }));
			refresh();
		} catch (err) {
			toast.error(err instanceof Error ? err.message : String(err));
		}
	}

	async function setKind(n: InternalName, ordinary: boolean | null) {
		try {
			await unwrap(api.PUT('/api/internal-names/kind', { body: { text: n.text, ordinary } }));
			refresh();
			toast.success(
				ordinary === null
					? `Zunft decides about ${n.text} again.`
					: ordinary
						? `${n.text}: ordinary words.`
						: `${n.text}: distinctive.`
			);
		} catch (err) {
			toast.error(err instanceof Error ? err.message : String(err));
		}
	}

	function refresh() {
		void qc.invalidateQueries({ queryKey: ['internal-names'] });
	}

	const sources: Record<string, string> = {
		manual: 'added by hand',
		repository: 'repository',
		service: 'service',
		jira: 'Jira',
		person: 'person',
		'email domain': 'email domain',
		'git host': 'git host',
		'image registry': 'image registry',
		'issue key': 'Jira issue keys'
	};
	const chipClass = (n: InternalName) =>
		cn(
			'inline-flex items-center gap-1 rounded-md border px-1.5 py-0.5 text-sm',
			n.ordinary
				? 'border-dashed border-muted-foreground/50 bg-card'
				: 'border-transparent bg-muted'
		);
	const label = (n: InternalName) => (n.source === 'issue key' ? `${n.text}-123` : n.text);
</script>

{#snippet chip(n: InternalName)}
	{#if n.fixed}
		<span class={chipClass(n)} title={`${sources[n.source] ?? n.source}; always distinctive`}>
			{label(n)}
		</span>
	{:else}
		<DropdownMenu.Root>
			<DropdownMenu.Trigger
				class={cn(chipClass(n), 'cursor-pointer hover:border-primary/60')}
				title={`${sources[n.source] ?? n.source}${n.chosen ? '; kind chosen by an engineer' : ''}`}
			>
				{n.text}{#if n.chosen}<span class="text-xs text-muted-foreground">· chosen</span>{/if}
			</DropdownMenu.Trigger>
			<DropdownMenu.Content align="start" class="w-72">
				<DropdownMenu.Label class="font-normal text-muted-foreground">
					{n.text} · {sources[n.source] ?? n.source}
				</DropdownMenu.Label>
				<DropdownMenu.Separator />
				<DropdownMenu.RadioGroup
					value={n.ordinary ? 'ordinary' : 'distinctive'}
					onValueChange={(v) => setKind(n, v === 'ordinary')}
				>
					<DropdownMenu.RadioItem value="distinctive">
						<span class="flex flex-col">
							Distinctive
							<span class="text-xs text-muted-foreground">Refused in any spelling.</span>
						</span>
					</DropdownMenu.RadioItem>
					<DropdownMenu.RadioItem value="ordinary">
						<span class="flex flex-col">
							Ordinary words
							<span class="text-xs text-muted-foreground">
								Refused as code writes it; as plain words, the judge decides.
							</span>
						</span>
					</DropdownMenu.RadioItem>
				</DropdownMenu.RadioGroup>
				{#if n.chosen}
					<DropdownMenu.Separator />
					<DropdownMenu.Item onclick={() => setKind(n, null)}>Let Zunft decide</DropdownMenu.Item>
				{/if}
			</DropdownMenu.Content>
		</DropdownMenu.Root>
	{/if}
{/snippet}

<PageHeader
	title="Internal names"
	description="No query an agent sends outside may contain these. Distinctive names are refused in any spelling: Billing API matches billing-api. Names made of ordinary words, like Ledger or cluster-management, are refused as code writes them; written as plain words, the judge decides whether the query means ours."
/>
<div class="flex flex-col gap-5">
	<Card.Root>
		<Card.Header>
			<Card.Title>Added by hand</Card.Title>
			<Card.Description>
				Codenames, customers, internal hosts and products Zunft can't know. They're distinctive
				unless you choose otherwise.
			</Card.Description>
		</Card.Header>
		<Card.Content class="flex flex-col gap-4">
			<form class="flex max-w-md gap-2" onsubmit={addName}>
				<Input
					bind:value={newName}
					required
					maxlength={200}
					placeholder="e.g. Project Falcon"
					aria-label="Internal name"
				/>
				<Button type="submit" variant="outline">Add</Button>
			</form>
			<div class="flex flex-wrap gap-2">
				{#each manual as n (n.text)}
					<span class="inline-flex items-center gap-0.5">
						{@render chip(n)}
						<button
							type="button"
							class="rounded px-1 text-muted-foreground hover:bg-muted hover:text-destructive"
							aria-label={`Remove ${n.text}`}
							onclick={() => n.id && removeName(n.id)}
						>
							×
						</button>
					</span>
				{:else}
					<span class="text-sm text-muted-foreground">No names added by hand yet.</span>
				{/each}
			</div>
		</Card.Content>
	</Card.Root>

	{#if known.length}
		<Card.Root>
			<Card.Header>
				<Card.Title>Known to Zunft</Card.Title>
				<Card.Description>
					From repositories, services, Jira, people, email domains and hosts: {distinctive.length}
					distinctive, {ordinary.length} made of ordinary words. Zunft tells them apart with English and
					German word lists; choose otherwise by clicking a name. Hosts, people and issue keys are always
					distinctive.
				</Card.Description>
			</Card.Header>
			<Card.Content class="flex flex-col gap-5 text-sm">
				<div class="flex flex-col gap-2">
					<h3 class="font-medium">Distinctive: refused in any spelling</h3>
					<div class="flex flex-wrap gap-1.5">
						{#each distinctive as n (n.source + n.text)}{@render chip(n)}{/each}
					</div>
				</div>
				{#if ordinary.length}
					<div class="flex flex-col gap-2">
						<h3 class="font-medium">
							Ordinary words: refused as code writes them, judged as words
						</h3>
						<div class="flex flex-wrap gap-1.5">
							{#each ordinary as n (n.source + n.text)}{@render chip(n)}{/each}
						</div>
					</div>
				{/if}
			</Card.Content>
		</Card.Root>
	{/if}
</div>
