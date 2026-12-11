<script lang="ts">
	import { createQuery, useQueryClient } from '@tanstack/svelte-query';
	import { toast } from 'svelte-sonner';
	import * as Card from '#lib/components/ui/card/index.js';
	import * as Dialog from '#lib/components/ui/dialog/index.js';
	import * as Select from '#lib/components/ui/select/index.js';
	import * as Table from '#lib/components/ui/table/index.js';
	import { Button } from '#lib/components/ui/button/index.js';
	import { Input } from '#lib/components/ui/input/index.js';
	import { Label } from '#lib/components/ui/label/index.js';
	import PageHeader from '#lib/components/PageHeader.svelte';
	import { api, unwrap, type CreatedToken } from '#lib/api/client.js';
	import { tokensQuery } from '#lib/queries.js';
	import { formatDateTime, timeAgo } from '#lib/format.js';

	const qc = useQueryClient();
	const tokens = createQuery(() => tokensQuery());

	let name = $state('');
	let validDays = $state('90');
	let busy = $state(false);
	let created = $state<CreatedToken | null>(null);
	// What the dialog shows; kept while it animates closed, so it doesn't flash empty.
	let shownToken = $state<CreatedToken | null>(null);

	const validities = [
		{ value: '30', label: '30 days' },
		{ value: '90', label: '90 days' },
		{ value: '180', label: '180 days' },
		{ value: '365', label: '1 year' }
	];

	async function create(e: SubmitEvent) {
		e.preventDefault();
		busy = true;
		try {
			shownToken = created = await unwrap(
				api.POST('/api/tokens', { body: { name, validDays: Number(validDays) } })
			);
			name = '';
			void qc.invalidateQueries({ queryKey: ['tokens'] });
		} catch (err) {
			toast.error(err instanceof Error ? err.message : String(err));
		} finally {
			busy = false;
		}
	}

	async function revoke(id: string) {
		try {
			await unwrap(api.DELETE('/api/tokens/{id}', { params: { path: { id } } }));
			toast.success('Token revoked. It can no longer be used.');
			void qc.invalidateQueries({ queryKey: ['tokens'] });
		} catch (err) {
			toast.error(err instanceof Error ? err.message : String(err));
		}
	}

	async function copy(text: string) {
		try {
			await navigator.clipboard.writeText(text);
			toast.success('Copied to clipboard.');
		} catch {
			toast.error('Copy failed. Select the text manually.');
		}
	}

	const mcpURL = $derived(`${location.origin}/mcp`);
	const crush = $derived(`{
  "options": { "disable_metrics": true },
  "mcp": {
    "zunft": {
      "type": "http",
      "url": "${mcpURL}",
      "headers": { "Authorization": "Bearer $ZUNFT_TOKEN" }
    }
  }
}`);
	const opencode = $derived(`{
  "$schema": "https://opencode.ai/config.json",
  "mcp": {
    "servers": {
      "zunft": {
        "type": "remote",
        "url": "${mcpURL}",
        "oauth": false,
        "headers": { "Authorization": "Bearer {env:ZUNFT_TOKEN}" }
      }
    }
  }
}`);
</script>

<PageHeader
	title="Your tokens"
	description="Your personal tokens: they let your OpenCode or Crush reach Zunft's MCP server as you. A token is displayed once, at creation. Revoke tokens that are no longer in use."
/>

<div class="flex flex-wrap items-start gap-5">
	<Card.Root class="min-w-0 flex-[1_1_320px]">
		<Card.Header><Card.Title>New token</Card.Title></Card.Header>
		<Card.Content>
			<form class="flex flex-col gap-4" onsubmit={create}>
				<div class="flex flex-col gap-2">
					<Label for="tok-name">Name</Label>
					<Input
						id="tok-name"
						bind:value={name}
						required
						maxlength={80}
						placeholder="Crush on my laptop"
					/>
				</div>
				<div class="flex flex-col gap-2">
					<Label for="tok-valid">Valid for</Label>
					<Select.Root type="single" bind:value={validDays}>
						<Select.Trigger id="tok-valid" class="w-full">
							{validities.find((v) => v.value === validDays)?.label}
						</Select.Trigger>
						<Select.Content>
							{#each validities as v (v.value)}
								<Select.Item value={v.value} label={v.label}>{v.label}</Select.Item>
							{/each}
						</Select.Content>
					</Select.Root>
				</div>
				<Button type="submit" class="self-start" disabled={busy || !name.trim()}>
					Create token
				</Button>
			</form>
		</Card.Content>
	</Card.Root>

	<div class="min-w-0 flex-[999_1_560px] overflow-x-auto rounded-xl border">
		<Table.Root>
			<Table.Header>
				<Table.Row>
					<Table.Head>Name</Table.Head>
					<Table.Head>Token</Table.Head>
					<Table.Head>Created</Table.Head>
					<Table.Head>Expires</Table.Head>
					<Table.Head>Last used</Table.Head>
					<Table.Head><span class="sr-only">Actions</span></Table.Head>
				</Table.Row>
			</Table.Header>
			<Table.Body>
				{#each tokens.data ?? [] as t (t.id)}
					<Table.Row>
						<Table.Cell class="font-medium">{t.name}</Table.Cell>
						<Table.Cell class="font-mono text-xs">{t.prefix}…</Table.Cell>
						<Table.Cell class="whitespace-nowrap text-muted-foreground">
							{timeAgo(t.createdAt)}
						</Table.Cell>
						<Table.Cell class="whitespace-nowrap text-muted-foreground">
							{formatDateTime(t.expiresAt)}
						</Table.Cell>
						<Table.Cell class="whitespace-nowrap text-muted-foreground">
							{t.lastUsedAt ? timeAgo(t.lastUsedAt) : 'never'}
						</Table.Cell>
						<Table.Cell class="text-right">
							<Button
								size="sm"
								variant="ghost"
								class="text-destructive"
								onclick={() => revoke(t.id)}
							>
								Revoke
							</Button>
						</Table.Cell>
					</Table.Row>
				{:else}
					<Table.Row>
						<Table.Cell colspan={6} class="py-10 text-center text-muted-foreground">
							{tokens.isPending ? 'Loading…' : 'No tokens.'}
						</Table.Cell>
					</Table.Row>
				{/each}
			</Table.Body>
		</Table.Root>
	</div>
</div>

<Dialog.Root
	open={created !== null}
	onOpenChange={(o) => {
		if (!o) created = null;
	}}
>
	<Dialog.Content class="sm:max-w-2xl">
		{#if shownToken}
			<Dialog.Header>
				<Dialog.Title>Your new token</Dialog.Title>
				<Dialog.Description>
					This token is displayed only once. Store it in the environment variable
					<code class="font-mono">ZUNFT_TOKEN</code> and add the MCP server to your tool's configuration.
				</Dialog.Description>
			</Dialog.Header>
			<div class="flex flex-col gap-4">
				<div class="flex gap-2">
					<code
						class="min-w-0 flex-1 rounded-md border bg-muted px-3 py-2 font-mono text-sm break-all"
					>
						{shownToken.secret}
					</code>
					<Button variant="outline" onclick={() => copy(shownToken!.secret)}>Copy</Button>
				</div>
				<div class="flex flex-col gap-2">
					<span class="text-sm font-medium">Crush: <code class="font-mono">crush.json</code></span>
					<pre
						class="overflow-x-auto rounded-md border bg-muted p-3 font-mono text-xs">{crush}</pre>
				</div>
				<div class="flex flex-col gap-2">
					<span class="text-sm font-medium">
						OpenCode: <code class="font-mono">opencode.json</code>
					</span>
					<pre
						class="overflow-x-auto rounded-md border bg-muted p-3 font-mono text-xs">{opencode}</pre>
					<p class="text-xs text-muted-foreground">
						Older OpenCode versions expect the server directly under <code class="font-mono">
							mcp
						</code>
						instead of <code class="font-mono">mcp.servers</code>.
					</p>
				</div>
			</div>
			<Dialog.Footer>
				<Button onclick={() => (created = null)}>Done</Button>
			</Dialog.Footer>
		{/if}
	</Dialog.Content>
</Dialog.Root>
