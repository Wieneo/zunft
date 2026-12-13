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
	import Segmented from '#lib/components/Segmented.svelte';
	import { api, unwrap, type CreatedToken } from '#lib/api/client.js';
	import { statusQuery, tokensQuery } from '#lib/queries.js';
	import { formatDateTime, timeAgo } from '#lib/format.js';

	const qc = useQueryClient();
	const tokens = createQuery(() => tokensQuery());
	const status = createQuery(() => statusQuery());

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

	// Two ways to connect a tool (D116). With the model: the tool's model address is Zunft, and
	// the internal model comes with Zunft's tools in reach; nothing else to set up. Tools only:
	// the tool keeps its model address and gets Zunft's tools over MCP. One tool's configuration
	// shows at a time, OpenCode's first.
	type Way = 'model' | 'mcp';
	type Tool = 'opencode' | 'crush';
	let way = $state<Way>('model');
	let tool = $state<Tool>('opencode');
	const modelURL = $derived(`${location.origin}/v1`);
	const mcpURL = $derived(`${location.origin}/mcp`);
	const context = $derived(status.data?.contextWindow || 120000);
	// OpenCode's configuration as its current schema has it: `providers` with `package` and
	// `settings`, and MCP servers under `mcp.servers`. Sharing sessions is off, since it uploads
	// them to opencode.ai.
	const snippets = $derived<Record<Way, Record<Tool, string>>>({
		model: {
			opencode: `{
  "$schema": "https://opencode.ai/config.json",
  "share": "disabled",
  "providers": {
    "zunft": {
      "name": "Zunft",
      "package": "@opencode/ai/providers/openai-compatible",
      "settings": {
        "baseURL": "${modelURL}",
        "apiKey": "{env:ZUNFT_TOKEN}"
      },
      "models": {
        "zunft": {
          "modelID": "zunft",
          "name": "Zunft",
          "capabilities": { "tools": true },
          "compatibility": { "reasoningField": "reasoning_content" },
          "limit": { "context": ${context}, "output": 8192 }
        }
      }
    }
  },
  "model": "zunft/zunft"
}`,
			crush: `{
  "options": { "disable_metrics": true },
  "providers": {
    "zunft": {
      "name": "Zunft",
      "type": "openai-compat",
      "base_url": "${modelURL}",
      "api_key": "$ZUNFT_TOKEN",
      "models": [
        { "id": "zunft", "name": "Zunft", "context_window": ${context}, "default_max_tokens": 8192 }
      ]
    }
  },
  "models": {
    "large": { "model": "zunft", "provider": "zunft" },
    "small": { "model": "zunft", "provider": "zunft" }
  }
}`
		},
		mcp: {
			opencode: `{
  "$schema": "https://opencode.ai/config.json",
  "share": "disabled",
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
}`,
			crush: `{
  "options": { "disable_metrics": true },
  "mcp": {
    "zunft": {
      "type": "http",
      "url": "${mcpURL}",
      "headers": { "Authorization": "Bearer $ZUNFT_TOKEN" }
    }
  }
}`
		}
	});
	const files: Record<Tool, string> = { opencode: 'opencode.json', crush: 'crush.json' };
</script>

<PageHeader
	title="Your tokens"
	description="Your personal tokens: they let your OpenCode or Crush use the internal model through Zunft, or reach Zunft's MCP server, as you. A token is displayed once, at creation. Revoke tokens that are no longer in use."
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
						placeholder="OpenCode on my laptop"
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
	<!-- The dialog never grows past the window: what's between its title and its button scrolls. -->
	<Dialog.Content
		class="flex max-h-[calc(100dvh-2rem)] flex-col gap-0 overflow-hidden p-0 sm:max-w-2xl"
	>
		{#if shownToken}
			<div class="flex min-h-0 flex-col gap-5 overflow-y-auto px-7 pt-6 pb-6">
				<Dialog.Header>
					<Dialog.Title>Your new token</Dialog.Title>
					<Dialog.Description>
						It is displayed only once. Store it in the environment variable
						<code class="font-mono">ZUNFT_TOKEN</code>, then connect your tool.
					</Dialog.Description>
				</Dialog.Header>
				<div class="flex gap-2">
					<code
						class="min-w-0 flex-1 rounded-md border bg-muted px-3 py-2 font-mono text-sm break-all"
					>
						{shownToken.secret}
					</code>
					<Button variant="outline" onclick={() => copy(shownToken!.secret)}>Copy</Button>
				</div>

				<section class="flex min-w-0 flex-col gap-3" aria-label="Connect your tool">
					<div class="flex flex-wrap items-center gap-x-4 gap-y-2">
						<Segmented
							label="Your tool"
							items={[
								{ id: 'opencode', label: 'OpenCode' },
								{ id: 'crush', label: 'Crush' }
							]}
							value={tool}
							onchange={(id) => (tool = id)}
						/>
						<Segmented
							label="How to connect it"
							items={[
								{ id: 'model', label: 'With the model' },
								{ id: 'mcp', label: 'Tools only (MCP)' }
							]}
							value={way}
							onchange={(id) => (way = id)}
						/>
					</div>
					<p class="text-sm leading-6 text-muted-foreground">
						{#if way === 'model'}
							Your tool uses the internal model through Zunft. The model has Zunft's tools in reach
							(memory, repositories and their code, services, Jira, suggesting a case), and Zunft
							runs them: there is nothing else to set up.
						{:else}
							Your tool keeps its own model address and gets Zunft's tools as an MCP server.
						{/if}
					</p>
					<div class="flex min-w-0 flex-col gap-1.5">
						<div class="flex items-center gap-2">
							<span class="text-sm font-medium">
								<code class="font-mono">{files[tool]}</code>, in your project or your tool's global
								configuration
							</span>
							<span class="flex-1"></span>
							<Button variant="outline" size="sm" onclick={() => copy(snippets[way][tool])}>
								Copy
							</Button>
						</div>
						<pre
							class="overflow-x-auto rounded-md border bg-muted p-3 font-mono text-xs leading-5">{snippets[
								way
							][tool]}</pre>
						<p class="text-xs leading-5 text-muted-foreground">
							{#if tool === 'opencode'}
								Written for OpenCode's current configuration (<code class="font-mono">
									providers
								</code>, <code class="font-mono">mcp.servers</code>). Older versions use
								<code class="font-mono">provider</code> with <code class="font-mono">npm</code> and
								<code class="font-mono">options</code>, and put MCP servers directly under
								<code class="font-mono">mcp</code>.
							{:else if way === 'model'}
								The <code class="font-mono">models</code> block pins Crush to Zunft, so it never falls
								back to another provider.
							{:else}
								Add it to the <code class="font-mono">crush.json</code> that has your model's provider.
							{/if}
						</p>
					</div>
				</section>
			</div>
			<Dialog.Footer class="border-t px-7 py-4">
				<Button onclick={() => (created = null)}>Done</Button>
			</Dialog.Footer>
		{/if}
	</Dialog.Content>
</Dialog.Root>
