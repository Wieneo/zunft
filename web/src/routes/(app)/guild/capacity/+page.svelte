<script lang="ts">
	import { createQuery } from '@tanstack/svelte-query';
	import * as Card from '#lib/components/ui/card/index.js';
	import * as Table from '#lib/components/ui/table/index.js';
	import { Badge } from '#lib/components/ui/badge/index.js';
	import { Button } from '#lib/components/ui/button/index.js';
	import PageHeader from '#lib/components/PageHeader.svelte';
	import LimitChart from '#lib/components/LimitChart.svelte';
	import { capacityQuery } from '#lib/queries.js';
	import { formatMs, formatTime, formatTokens, timeAgo } from '#lib/format.js';

	// The settings' reference in the docs.
	const settingsDocs = 'https://zunft-org.github.io/zunft/reference/configuration/#model';
	const capacity = createQuery(() => capacityQuery());
	const data = $derived(capacity.data);
	const gate = $derived(data?.gate ?? null);
	const settings = $derived(data?.settings);
	// Re-read the clock with every refresh, so the chart ends at the latest data.
	const now = $derived(capacity.dataUpdatedAt || Date.now());

	// Callers by name.
	const roleNames: Record<string, string> = {
		qa: 'QA',
		engineer: 'Engineer',
		indexer: 'Indexer',
		auditor: 'Auditor',
		compactor: 'Compactor',
		architect: 'Architect'
	};
	function callerName(kind: string, name: string): string {
		if (kind === 'service' && name === 'mem0') return 'Mem0';
		if (kind === 'run') return `${roleNames[name] ?? name} runs`;
		// People (D116): the chat, and their harnesses on Zunft's model endpoint. One group each,
		// never a person; their calls take no slot at the gate.
		if (kind === 'person') return name === 'chat' ? "People's chats" : "People's harnesses";
		return name;
	}
	function endpointName(endpoint: string, kind: string, name: string): string {
		if (endpoint === 'embeddings') return 'Embeddings';
		return kind === 'service' && name === 'mem0' ? 'Fact extraction' : 'Chat';
	}
	const nightStart = $derived(settings?.night.split('-')[0] ?? '');

	let showAllCalls = $state(false);
	const recent = $derived(showAllCalls ? (data?.recent ?? []) : (data?.recent ?? []).slice(0, 15));
</script>

<PageHeader
	title="Model capacity"
	description="How much of the model Zunft uses: its limit on calls at once, below a hard cap that leaves room for engineers' own tools."
/>

<div class="flex flex-col gap-5">
	<section
		class="flex flex-wrap items-center gap-x-10 gap-y-5 rounded-xl bg-foreground p-6 text-white"
		aria-label="Model calls now"
	>
		{#if !data}
			<span class="text-[#c9c6e6]">Loading…</span>
		{:else if !settings?.upstream}
			<p class="text-[#c9c6e6]">
				No model is configured. Set <code class="font-mono">ZUNFT_LLM_URL</code> to your model
				gateway (e.g. LiteLLM), a local model, or <code class="font-mono">fake</code>.
			</p>
		{:else if !gate}
			<p class="text-[#c9c6e6]">
				The model proxy hasn't started yet. It runs in every server replica and reports within
				seconds of starting.
			</p>
		{:else if gate.stale}
			<p class="text-[#c9c6e6]">
				The model proxy hasn't reported for a minute (last {timeAgo(gate.updatedAt)}). It runs in
				every server replica (<code class="font-mono">zunft serve</code> or
				<code class="font-mono">zunft dev</code>).
			</p>
		{:else}
			<div class="flex flex-col">
				<span class="text-6xl leading-none font-semibold tracking-tight">
					{gate.limit}<span class="ml-2 text-3xl text-[#c9c6e6]">of {gate.hardCap}</span>
				</span>
				<span class="text-[#c9c6e6]">model calls at once allowed now</span>
			</div>
			<dl class="flex gap-8">
				<div class="flex flex-col">
					<dt class="text-sm text-[#c9c6e6]">Running</dt>
					<dd class="text-2xl font-semibold">{gate.inFlight}</dd>
				</div>
				<div class="flex flex-col">
					<dt class="text-sm text-[#c9c6e6]">Waiting</dt>
					<dd class="text-2xl font-semibold">{gate.queued}</dd>
				</div>
			</dl>
			<p class="min-w-0 flex-[1_1_280px] text-[#c9c6e6]">
				{#if gate.night}
					Night: the hard cap is {gate.hardCap} until working hours start.
				{:else}
					Working hours: the hard cap is {gate.hardCap}, and {settings.hardCapNight} from {nightStart}.
				{/if}
				The limit grows while calls are fast and every slot is busy, and halves when a call is slow or
				fails.
			</p>
		{/if}
	</section>

	<div class="flex flex-wrap items-start gap-5">
		<Card.Root class="min-w-0 flex-[999_1_560px]">
			<Card.Header>
				<Card.Title>Calls at once, last 24 hours</Card.Title>
			</Card.Header>
			<Card.Content class="flex flex-col gap-4">
				{#if data && settings}
					<LimitChart
						limits={data.limits}
						since={data.since}
						{now}
						current={gate && !gate.stale ? gate : null}
						night={settings.night}
						timeZone={settings.timeZone}
					/>
					{#if data.limits.length}
						<details class="text-sm">
							<summary class="cursor-pointer text-muted-foreground">Changes as a table</summary>
							<Table.Root class="mt-2">
								<Table.Header>
									<Table.Row>
										<Table.Head>Time</Table.Head>
										<Table.Head class="text-right">Limit</Table.Head>
										<Table.Head class="text-right">Hard cap</Table.Head>
										<Table.Head>Reason</Table.Head>
									</Table.Row>
								</Table.Header>
								<Table.Body>
									{#each data.limits as l (l.id)}
										<Table.Row>
											<Table.Cell class="whitespace-nowrap">{formatTime(l.at)}</Table.Cell>
											<Table.Cell class="text-right tabular-nums">{l.limit}</Table.Cell>
											<Table.Cell class="text-right tabular-nums">{l.hardCap}</Table.Cell>
											<Table.Cell class="text-muted-foreground">{l.reason}</Table.Cell>
										</Table.Row>
									{/each}
								</Table.Body>
							</Table.Root>
						</details>
					{/if}
				{/if}
			</Card.Content>
		</Card.Root>

		<Card.Root class="min-w-0 flex-[1_1_300px]">
			<Card.Header>
				<Card.Title>Settings</Card.Title>
				<Card.Description>
					Set with <code class="font-mono">ZUNFT_LLM_*</code> environment variables, described in
					the
					<a class="underline" href={settingsDocs} target="_blank" rel="noreferrer">docs</a>.
				</Card.Description>
			</Card.Header>
			<Card.Content>
				{#if settings}
					<dl class="grid grid-cols-[auto_1fr] gap-x-4 gap-y-2 text-sm">
						<dt class="text-muted-foreground">Model</dt>
						<dd class="font-mono break-all">{settings.model || '–'}</dd>
						<dt class="text-muted-foreground">Embeddings</dt>
						<dd class="font-mono break-all">{settings.embeddingModel || settings.model || '–'}</dd>
						<dt class="text-muted-foreground">Endpoint</dt>
						<dd class="font-mono break-all">{settings.upstream || 'none'}</dd>
						<dt class="text-muted-foreground">Hard cap</dt>
						<dd>{settings.hardCapDay} by day, {settings.hardCapNight} at night</dd>
						<dt class="text-muted-foreground">Night</dt>
						<dd>
							{settings.night}
							<span class="text-muted-foreground">({settings.timeZone || 'server time'})</span>
						</dd>
						<dt class="text-muted-foreground">Starts at</dt>
						<dd>{settings.startLimit} calls at once</dd>
						<dt class="text-muted-foreground">Slow means</dt>
						<dd>
							first token after {settings.targetTtftSeconds} s, or under
							{settings.targetTokensPerSecond} tokens per second
						</dd>
					</dl>
				{/if}
			</Card.Content>
		</Card.Root>
	</div>

	<Card.Root>
		<Card.Header>
			<Card.Title>By caller, last 24 hours</Card.Title>
			<Card.Description>Medians, with the 95th percentile after the slash.</Card.Description>
		</Card.Header>
		<Card.Content class="overflow-x-auto">
			<Table.Root>
				<Table.Header>
					<Table.Row>
						<Table.Head>Caller</Table.Head>
						<Table.Head class="text-right">Calls</Table.Head>
						<Table.Head class="text-right">Errors</Table.Head>
						<Table.Head class="text-right">Slow</Table.Head>
						<Table.Head class="text-right">Wait</Table.Head>
						<Table.Head class="text-right">Duration</Table.Head>
						<Table.Head class="text-right">First token</Table.Head>
						<Table.Head class="text-right">Tokens/s</Table.Head>
						<Table.Head class="text-right">Tokens in / out</Table.Head>
					</Table.Row>
				</Table.Header>
				<Table.Body>
					{#each data?.callers ?? [] as u (u.kind + u.name + u.endpoint)}
						<Table.Row>
							<Table.Cell>
								<span class="font-medium">{callerName(u.kind, u.name)}</span>
								<span class="text-muted-foreground">
									· {endpointName(u.endpoint, u.kind, u.name)}
								</span>
							</Table.Cell>
							<Table.Cell class="text-right tabular-nums">{u.calls}</Table.Cell>
							<Table.Cell class="text-right tabular-nums">{u.errors}</Table.Cell>
							<Table.Cell class="text-right tabular-nums">{u.slow}</Table.Cell>
							<Table.Cell class="text-right whitespace-nowrap tabular-nums">
								{#if u.endpoint === 'chat'}
									{formatMs(u.waitP50Ms)} / {formatMs(u.waitP95Ms)}
								{:else}
									–
								{/if}
							</Table.Cell>
							<Table.Cell class="text-right whitespace-nowrap tabular-nums">
								{formatMs(u.durationP50Ms)} / {formatMs(u.durationP95Ms)}
							</Table.Cell>
							<Table.Cell class="text-right whitespace-nowrap tabular-nums">
								{u.ttftP50Ms ? formatMs(u.ttftP50Ms) : '–'}
							</Table.Cell>
							<Table.Cell class="text-right tabular-nums">
								{u.tokensPerSecondP50 ? Math.round(u.tokensPerSecondP50) : '–'}
							</Table.Cell>
							<Table.Cell class="text-right whitespace-nowrap tabular-nums">
								{formatTokens(u.promptTokens)} / {u.endpoint === 'chat'
									? formatTokens(u.outputTokens)
									: '–'}
							</Table.Cell>
						</Table.Row>
					{:else}
						<Table.Row>
							<Table.Cell colspan={9} class="py-8 text-center text-muted-foreground">
								{capacity.isPending ? 'Loading…' : 'No model calls in the last 24 hours.'}
							</Table.Cell>
						</Table.Row>
					{/each}
				</Table.Body>
			</Table.Root>
		</Card.Content>
	</Card.Root>

	<Card.Root>
		<Card.Header>
			<Card.Title>Recent calls</Card.Title>
			<Card.Description>
				Prompts and answers aren't kept here; run transcripts come with runs.
			</Card.Description>
		</Card.Header>
		<Card.Content class="overflow-x-auto">
			<Table.Root>
				<Table.Header>
					<Table.Row>
						<Table.Head>Time</Table.Head>
						<Table.Head>Caller</Table.Head>
						<Table.Head>Outcome</Table.Head>
						<Table.Head class="text-right">Wait</Table.Head>
						<Table.Head class="text-right">First token</Table.Head>
						<Table.Head class="text-right">Duration</Table.Head>
						<Table.Head class="text-right">Tokens in / out</Table.Head>
					</Table.Row>
				</Table.Header>
				<Table.Body>
					{#each recent as c (c.id)}
						<Table.Row>
							<Table.Cell class="whitespace-nowrap">{formatTime(c.startedAt)}</Table.Cell>
							<Table.Cell class="whitespace-nowrap">
								{callerName(c.kind, c.name)}
								<span class="text-muted-foreground">
									· {endpointName(c.endpoint, c.kind, c.name)}
								</span>
							</Table.Cell>
							<Table.Cell>
								{#if c.status !== 200}
									<span class="font-medium text-destructive">
										{c.status ? `Error ${c.status}` : 'No answer'}
									</span>
									{#if c.error}<span class="text-muted-foreground"> · {c.error}</span>{/if}
								{:else if c.slow}
									<Badge variant="outline" class="border-warning text-warning">Slow</Badge>
								{:else}
									<span class="text-muted-foreground">OK</span>
								{/if}
							</Table.Cell>
							<Table.Cell class="text-right whitespace-nowrap tabular-nums">
								{c.endpoint === 'chat' ? formatMs(c.queueWaitMs) : '–'}
							</Table.Cell>
							<Table.Cell class="text-right whitespace-nowrap tabular-nums">
								{c.ttftMs != null ? formatMs(c.ttftMs) : '–'}
							</Table.Cell>
							<Table.Cell class="text-right whitespace-nowrap tabular-nums">
								{formatMs(c.durationMs)}
							</Table.Cell>
							<Table.Cell class="text-right whitespace-nowrap tabular-nums">
								{c.promptTokens != null ? formatTokens(c.promptTokens) : '–'} /
								{c.outputTokens != null ? formatTokens(c.outputTokens) : '–'}
							</Table.Cell>
						</Table.Row>
					{:else}
						<Table.Row>
							<Table.Cell colspan={7} class="py-8 text-center text-muted-foreground">
								{capacity.isPending ? 'Loading…' : 'No model calls yet.'}
							</Table.Cell>
						</Table.Row>
					{/each}
				</Table.Body>
			</Table.Root>
			{#if !showAllCalls && (data?.recent.length ?? 0) > 15}
				<Button variant="ghost" size="sm" class="mt-2" onclick={() => (showAllCalls = true)}>
					Show all {data?.recent.length}
				</Button>
			{/if}
		</Card.Content>
	</Card.Root>
</div>
