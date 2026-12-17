import {
	api,
	unwrap,
	type ChangeSet,
	type ChatThread,
	type OutboxItem,
	type ReviewRequest,
	type RunItem,
	type WorkItem
} from '#lib/api/client.js';

export type MemoryView = 'review' | 'team' | 'repo' | 'global' | 'personal';

export const meQuery = () => ({
	queryKey: ['me'],
	queryFn: () => unwrap(api.GET('/api/me'))
});

export const statusQuery = () => ({
	queryKey: ['status'],
	queryFn: () => unwrap(api.GET('/api/status')),
	refetchInterval: 30_000
});

export const approvalsSummaryQuery = () => ({
	queryKey: ['approvals-summary'],
	queryFn: () => unwrap(api.GET('/api/approvals/summary')),
	refetchInterval: 60_000
});

export const memoryQuery = (view: MemoryView, q = '') => ({
	queryKey: ['memory', view, q],
	queryFn: () => unwrap(api.GET('/api/memory', { params: { query: { view, q, limit: 100 } } }))
});

export const tokensQuery = () => ({
	queryKey: ['tokens'],
	queryFn: () => unwrap(api.GET('/api/tokens'))
});

export const capacityQuery = () => ({
	queryKey: ['capacity'],
	queryFn: () => unwrap(api.GET('/api/capacity')),
	refetchInterval: 10_000
});

/** A run that may still change: poll while it does. */
export const runActive = (status?: string) => status === 'queued' || status === 'running';

export const servicesQuery = () => ({
	queryKey: ['services'],
	queryFn: () => unwrap(api.GET('/api/services'))
});

export const unconfirmedFactsQuery = () => ({
	queryKey: ['service-facts', 'unconfirmed'],
	queryFn: () => unwrap(api.GET('/api/service-facts/unconfirmed'))
});

export const findingsQuery = () => ({
	queryKey: ['findings'],
	queryFn: () => unwrap(api.GET('/api/findings', { params: { query: { limit: 500 } } })),
	refetchInterval: 60_000
});

/** Findings nobody has looked at yet: they wait in Work's New findings. */
export const newFindingsQuery = () => ({
	queryKey: ['findings', 'new'],
	queryFn: () =>
		unwrap(api.GET('/api/findings', { params: { query: { status: 'new', limit: 500 } } })),
	refetchInterval: 60_000
});

export const findingQuery = (id: string) => ({
	queryKey: ['finding', id],
	queryFn: () => unwrap(api.GET('/api/findings/{id}', { params: { path: { id } } }))
});

export const findingStatsQuery = () => ({
	queryKey: ['findings', 'stats'],
	queryFn: () => unwrap(api.GET('/api/findings/stats'))
});

// A summary that's queued or being written.
export const busySummary = (status?: string) => status === 'queued' || status === 'running';

export const catalogReposQuery = () => ({
	queryKey: ['catalog-repos'],
	queryFn: () => unwrap(api.GET('/api/catalog/repos')),
	// Poll while a summary is queued or being written.
	refetchInterval: (q: { state: { data?: { summaryState: string }[] } }) =>
		q.state.data?.some((r) => busySummary(r.summaryState)) ? 10_000 : false
});

// How repositories hang together (D87): every link, and one repository's with what isn't linked.
export const relationsQuery = () => ({
	queryKey: ['relations'],
	queryFn: () => unwrap(api.GET('/api/relations'))
});

export const repoRelationsQuery = (id: string) => ({
	queryKey: ['repo-relations', id],
	queryFn: () => unwrap(api.GET('/api/repos/{id}/relations', { params: { path: { id } } }))
});

// The Compactor (D90): findings it found handled elsewhere, waiting for a person, and a
// repository's newest check.
export const pendingJudgementsQuery = () => ({
	queryKey: ['finding-judgements'],
	queryFn: () => unwrap(api.GET('/api/finding-judgements'))
});

export const repoCompactionQuery = (id: string) => ({
	queryKey: ['repo-compaction', id],
	queryFn: () => unwrap(api.GET('/api/repos/{id}/compaction', { params: { path: { id } } }))
});

export const jiraProjectsQuery = () => ({
	queryKey: ['jira-projects'],
	queryFn: () => unwrap(api.GET('/api/jira/projects')),
	// Poll while a project waits for its first poll.
	refetchInterval: (q: { state: { data?: { syncedAt?: string | null; syncError: string }[] } }) =>
		q.state.data?.some((p) => !p.syncedAt && !p.syncError) ? 3000 : false
});

export const sourcesQuery = () => ({
	queryKey: ['sources'],
	queryFn: () => unwrap(api.GET('/api/sources')),
	// Poll while a source waits for its first listing.
	refetchInterval: (q: { state: { data?: { syncedAt?: string | null; syncError: string }[] } }) =>
		q.state.data?.some((s) => !s.syncedAt && !s.syncError) ? 3000 : false
});

export const githubAppQuery = () => ({
	queryKey: ['github-app'],
	queryFn: () => unwrap(api.GET('/api/sources/app')),
	// Poll while a configured App waits for its first listing.
	refetchInterval: (q: {
		state: { data?: { configured: boolean; syncedAt?: string | null; error: string } };
	}) => (q.state.data?.configured && !q.state.data.syncedAt && !q.state.data.error ? 3000 : false)
});

export const casesQuery = () => ({
	queryKey: ['cases'],
	queryFn: () => unwrap(api.GET('/api/cases')),
	refetchInterval: 30_000
});

export const designQuery = (id: string) => ({
	queryKey: ['design', id],
	queryFn: () => unwrap(api.GET('/api/designs/{id}', { params: { path: { id } } })),
	refetchInterval: 15_000
});

export const caseQuery = (id: string) => ({
	queryKey: ['case', id],
	queryFn: () => unwrap(api.GET('/api/cases/{id}', { params: { path: { id } } })),
	refetchInterval: 15_000
});

export const engineerQuestionsQuery = () => ({
	queryKey: ['engineer-questions'],
	queryFn: () => unwrap(api.GET('/api/engineer-questions')),
	refetchInterval: 30_000
});

export const dependencyRequestsQuery = () => ({
	queryKey: ['dependency-requests'],
	queryFn: () => unwrap(api.GET('/api/dependency-requests')),
	refetchInterval: 30_000
});

/** What holds for a repository's dependency requests without asking (D120, D123). */
export const repoDependenciesQuery = (id: string) => ({
	queryKey: ['repo-dependencies', id],
	queryFn: () => unwrap(api.GET('/api/repos/{id}/dependencies', { params: { path: { id } } }))
});

export const consultsQuery = () => ({
	queryKey: ['consults'],
	queryFn: () => unwrap(api.GET('/api/consults', { params: { query: { limit: 500 } } })),
	refetchInterval: 30_000
});

export const consultStatsQuery = () => ({
	queryKey: ['consults', 'stats'],
	queryFn: () => unwrap(api.GET('/api/consults/stats'))
});

export const internalNamesQuery = () => ({
	queryKey: ['internal-names'],
	queryFn: () => unwrap(api.GET('/api/internal-names'))
});

export const reposQuery = () => ({
	queryKey: ['repos'],
	queryFn: () => unwrap(api.GET('/api/repos'))
});

export const reviewRequestsQuery = () => ({
	queryKey: ['review-requests'],
	queryFn: async () =>
		(await unwrap(
			api.GET('/api/review-requests', { params: { query: { limit: 100 } } })
		)) as ReviewRequest[],
	refetchInterval: (q: { state: { data?: ReviewRequest[] } }) =>
		q.state.data?.some((r) => reviewBusy(r)) ? 3000 : false
});

export const reviewRequestQuery = (id: string) => ({
	queryKey: ['review-request', id],
	queryFn: async () =>
		(await unwrap(
			api.GET('/api/review-requests/{id}', { params: { path: { id } } })
		)) as ReviewRequest,
	refetchInterval: (q: { state: { data?: ReviewRequest } }) =>
		reviewBusy(q.state.data) ? 3000 : false
});

/** The review whose state the page shows: a split (in parts) if it's newer than the latest run. */
export function reviewMode(rr?: ReviewRequest | null): 'planning' | 'run' | 'split' {
	const run = rr?.latestRun;
	const c = rr?.split;
	if (c && (!run || c.createdAt > run.createdAt)) return 'split';
	return run ? 'run' : 'planning';
}

/** The review's state as a run status, for the status badge. */
export function reviewStatus(rr: ReviewRequest): string {
	switch (reviewMode(rr)) {
		case 'planning':
			return 'queued';
		case 'split': {
			const s = rr.split?.status ?? 'running';
			return s === 'done' ? 'succeeded' : s;
		}
		default:
			return rr.latestRun?.status ?? 'queued';
	}
}

/** A review that's being planned or run: the page polls. */
export function reviewBusy(rr?: ReviewRequest | null): boolean {
	if (!rr) return false;
	switch (reviewMode(rr)) {
		case 'planning':
			return true;
		case 'split':
			return rr.split?.status === 'running';
		default:
			return runActive(rr.latestRun?.status);
	}
}

/** A change set that waits for its upload or its checks. */
export const changeSetBusy = (status?: string) =>
	status === 'pending' || status === 'checking' || status === 'reviewing';

/** An outbox item that's being carried out. */
export const outboxBusy = (status?: string) => status === 'acked' || status === 'running';

/** The review an outbox item posts on a pull request (step 5b), editable until the ack. */
export const outboxReviewQuery = (id: string) => ({
	queryKey: ['outbox-review', id],
	queryFn: async () =>
		await unwrap(api.GET('/api/outbox/{id}/review', { params: { path: { id } } }))
});

export const outboxQuery = (status: 'pending' | '' = 'pending') => ({
	queryKey: ['outbox', status],
	queryFn: async () =>
		(await unwrap(
			api.GET('/api/outbox', { params: { query: { status, limit: 100 } } })
		)) as OutboxItem[],
	refetchInterval: 30_000
});

export const workItemsQuery = () => ({
	queryKey: ['work-items'],
	queryFn: async () =>
		(await unwrap(api.GET('/api/work-items', { params: { query: { limit: 100 } } }))) as WorkItem[],
	refetchInterval: (q: { state: { data?: WorkItem[] } }) =>
		q.state.data?.some(
			(w) =>
				runActive(w.latestRun?.status) ||
				changeSetBusy(w.changeSet?.status) ||
				outboxBusy(w.outbox?.status)
		)
			? 3000
			: false
});

export const workItemQuery = (id: string) => ({
	queryKey: ['work-item', id],
	queryFn: async () =>
		(await unwrap(api.GET('/api/work-items/{id}', { params: { path: { id } } }))) as WorkItem,
	refetchInterval: (q: { state: { data?: WorkItem } }) =>
		runActive(q.state.data?.latestRun?.status) ||
		changeSetBusy(q.state.data?.changeSet?.status) ||
		outboxBusy(q.state.data?.outbox?.status)
			? 3000
			: false
});

export const changeSetQuery = (id: string) => ({
	queryKey: ['change-set', id],
	queryFn: () => unwrap(api.GET('/api/change-sets/{id}', { params: { path: { id } } })),
	refetchInterval: (q: { state: { data?: ChangeSet } }) =>
		changeSetBusy(q.state.data?.status) ? 3000 : false
});

export const runsQuery = () => ({
	queryKey: ['runs'],
	queryFn: async () =>
		(await unwrap(api.GET('/api/runs', { params: { query: { limit: 100 } } }))) as RunItem[],
	refetchInterval: (q: { state: { data?: RunItem[] } }) =>
		q.state.data?.some((r) => runActive(r.status)) ? 3000 : 30_000
});

export const runQuery = (id: string) => ({
	queryKey: ['run', id],
	queryFn: async () =>
		(await unwrap(api.GET('/api/runs/{id}', { params: { path: { id } } }))) as RunItem,
	refetchInterval: (q: { state: { data?: RunItem } }) =>
		runActive(q.state.data?.status) || changeSetBusy(q.state.data?.changeSet?.status) ? 2000 : false
});

export const runEventsQuery = (id: string, active: boolean) => ({
	queryKey: ['run-events', id],
	queryFn: () =>
		unwrap(api.GET('/api/runs/{id}/events', { params: { path: { id }, query: { limit: 1000 } } })),
	refetchInterval: active ? 2000 : (false as const)
});

// The chat (D117). A thread whose last answer is still being made elsewhere (another window, or
// before a reload) is read again until it's done; the answer made here streams in by itself.
export const chatThreadsQuery = () => ({
	queryKey: ['chat-threads'],
	queryFn: () => unwrap(api.GET('/api/chat/threads'))
});

export const chatThreadQuery = (id: string, streaming: boolean) => ({
	queryKey: ['chat-thread', id],
	queryFn: () => unwrap(api.GET('/api/chat/threads/{id}', { params: { path: { id } } })),
	refetchInterval: (q: { state: { data?: ChatThread } }) =>
		!streaming && q.state.data?.turns.at(-1)?.status === 'running' ? 2000 : (false as const)
});
