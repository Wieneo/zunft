import createClient, { type Middleware } from 'openapi-fetch';
import { goto } from '$app/navigation';
import { resolve } from '$app/paths';
import type { components, paths } from './schema';

export type Schemas = components['schemas'];
export type User = Schemas['User'];
export type Status = Schemas['Status'];
export type AuditEntry = Schemas['AuditEntry'];
export type AuditPage = Schemas['AuditPage'];
export type MemoryEntry = Schemas['Entry'];
export type Token = Schemas['Token'];
export type CreatedToken = Schemas['CreatedToken'];
export type ApprovalsSummary = Schemas['ApprovalsSummary'];
export type Capacity = Schemas['Capacity'];
export type CallerUsage = Schemas['CallerUsage'];
export type RecentCall = Schemas['RecentCall'];
export type LimitChange = Schemas['LimitChange'];
export type Repo = Schemas['Repo'];
export type InternalName = Schemas['Term'];
export type Service = Schemas['Service'];
export type ServiceFact = Schemas['Fact'];
export type Finding = Schemas['Finding'];
export type DetectorStats = Schemas['DetectorStats'];
export type Consult = Schemas['Consult'];
export type Source = Schemas['Source'];
export type JiraProject = Schemas['Project'];
export type JiraHit = Schemas['Hit'];
export type JiraIssue = Schemas['Issue'];
export type CatalogRepo = Schemas['CatalogRepo'];
export type RepoLink = Schemas['Link'];
export type LinkEvidence = Schemas['LinkEvidence'];
export type RepoLinks = Schemas['RepoLinks'];
export type Judgement = Schemas['Judgement'];
export type PendingJudgement = Schemas['PendingJudgement'];
export type Compaction = Schemas['Compaction'];
export type ConsultStats = Schemas['Stats'];
export type Review = Schemas['Review'];
export type ReviewComment = Schemas['Comment'];
export type Run = Schemas['Run'];
export type RunEvent = Schemas['Event'];
export type ReviewPart = Schemas['Part'];
export type ReviewSplit = Schemas['Split'];
// The API leaves these null until there's something to show.
export type ReviewRequest = Omit<Schemas['ReviewRequest'], 'latestRun' | 'review' | 'split'> & {
	latestRun: Run | null;
	review: Review | null;
	split: ReviewSplit | null;
};
export type ChangeSet = Schemas['ChangeSet'];
export type DependencyRequest = Schemas['DependencyRequest'];
export type EngineerQuestion = Schemas['EngineerQuestion'];
export type Case = Schemas['Case'];
export type CaseDetail = Schemas['CaseDetail'];
export type CaseGate = Schemas['CaseGate'];
export type CaseStage = Schemas['CaseStage'];
export type CaseTicket = Schemas['CaseTicket'];
export type CaseReview = Schemas['CaseReview'];
export type CaseEvent = Schemas['CaseEvent'];
export type Design = Schemas['Design'];
export type ChatThread = Schemas['Thread'];
export type ChatThreadSummary = Schemas['ThreadSummary'];
export type ChatTurn = Schemas['Turn'];
export type ChatLookup = Schemas['Lookup'];
export type ChatSource = Schemas['ChatSource'];
export type SuggestedCase = Schemas['SuggestedCase'];
export type DesignVersion = Schemas['DesignVersion'];
export type DesignOption = Schemas['DesignOption'];
export type FileChange = Schemas['FileChange'];
export type RunItem = Omit<Schemas['RunItem'], 'review' | 'changeSet'> & {
	review: Review | null;
	changeSet: ChangeSet | null;
};
export type OutboxItem = Schemas['Item'];
export type WorkItem = Omit<Schemas['WorkItemOut'], 'latestRun' | 'changeSet' | 'outbox'> & {
	latestRun: Run | null;
	changeSet: ChangeSet | null;
	/** The outbox item of the change set, once one was proposed. */
	outbox: OutboxItem | null;
};

export class ApiError extends Error {
	constructor(
		public status: number,
		message: string,
		/** Field-level validation errors, keyed by body field name. */
		public fields: Record<string, string> = {}
	) {
		super(message);
	}
}

const redirectOn401: Middleware = {
	onResponse({ response }) {
		if (response.status === 401 && location.pathname !== '/login') {
			void goto(resolve('/login'));
		}
	}
};

export const api = createClient<paths>({ baseUrl: '' });
api.use(redirectOn401);

type ProblemBody = {
	detail?: string;
	title?: string;
	errors?: { message?: string; location?: string }[];
};

function messageOf(err: unknown, status: number): string {
	const p = (err ?? {}) as ProblemBody;
	const details = (p.errors ?? []).map((e) => [e.location, e.message].filter(Boolean).join(': '));
	return [p.detail || p.title || `HTTP ${status}`, ...details].join(' – ');
}

/** Awaits an openapi-fetch call and returns its data or throws an ApiError. */
export async function unwrap<T>(
	call: Promise<{ data?: T; error?: unknown; response: Response }>
): Promise<T> {
	const { data, error, response } = await call;
	if (!response.ok) {
		const fields: Record<string, string> = {};
		for (const e of (error as ProblemBody | undefined)?.errors ?? []) {
			if (e.location?.startsWith('body.') && e.message) fields[e.location.slice(5)] = e.message;
		}
		throw new ApiError(response.status, messageOf(error, response.status), fields);
	}
	return data as T;
}
