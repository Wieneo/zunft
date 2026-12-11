import type { QueryClient } from '@tanstack/svelte-query';

// Live updates: the server names the tables that changed (GET /api/events, server-sent events
// from Postgres notifications), and this reloads what the open pages show of them. Only queries a
// page is showing reload; the others are marked stale and load when opened.
const keysByTable: Record<string, string[][]> = {
	runs: [
		['runs'],
		['engineer-questions'],
		['run'],
		['review-request'],
		['review-requests'],
		['work-items'],
		['work-item'],
		['repo-summary'],
		['repo-audit'],
		['catalog-repos']
	],
	review_requests: [['review-request'], ['review-requests']],
	reviews: [['review-request'], ['review-requests'], ['run'], ['outbox-review']],
	review_splits: [['review-request'], ['review-requests']],
	review_parts: [['review-request'], ['review-requests']],
	work_items: [['work-items'], ['work-item']],
	change_sets: [
		['work-items'],
		['work-item'],
		['change-set'],
		['engineer-questions'],
		['approvals-summary']
	],
	outbox_items: [
		['outbox'],
		['approvals-summary'],
		['work-items'],
		['work-item'],
		['change-set'],
		['outbox-review']
	],
	pull_requests: [['work-items'], ['work-item'], ['review-request']],
	pull_request_checks: [['work-items'], ['work-item'], ['outbox']],
	findings: [['findings'], ['finding'], ['catalog-repos'], ['status'], ['finding-judgements']],
	finding_judgements: [['finding-judgements'], ['findings']],
	compactions: [['repo-compaction'], ['runs']],
	memory_entries: [['memory'], ['approvals-summary']],
	consults: [['consults'], ['approvals-summary']],
	dependency_requests: [['dependency-requests'], ['approvals-summary']],
	services: [
		['services'],
		['service-facts'],
		['catalog-repos'],
		['internal-names'],
		['relations'],
		['repo-relations']
	],
	service_facts: [
		['services'],
		['service-facts'],
		['catalog-repos'],
		['approvals-summary'],
		['internal-names'],
		['relations'],
		['repo-relations']
	],
	repos: [
		['repos'],
		['catalog-repos'],
		['internal-names'],
		['sources'],
		['relations'],
		['repo-relations']
	],
	repo_links: [['relations'], ['repo-relations']],
	repo_connections: [['relations'], ['repo-relations']],
	repo_summaries: [['repo-summary'], ['catalog-repos'], ['relations'], ['repo-relations']],
	repo_audits: [['repo-audit']],
	sources: [['sources'], ['catalog-repos']],
	jira_projects: [['jira-projects'], ['internal-names']],
	jira_issues: [['jira-issues'], ['jira-issue'], ['jira-projects']],
	blocklist_terms: [['internal-names']],
	name_kinds: [['internal-names']],
	audit_log: [['audit']],
	worker_heartbeats: [['status']],
	api_tokens: [['tokens']]
};

// connect keeps the event stream open while the app is, and returns a function that closes it.
// The browser reconnects by itself; after a reconnect everything reloads, since changes may have
// been missed meanwhile.
export function connect(qc: QueryClient): () => void {
	const source = new EventSource('/api/events');
	let opened = false;
	source.addEventListener('open', () => {
		if (opened) void qc.invalidateQueries();
		opened = true;
	});
	source.addEventListener('change', (e) => {
		let tables: string[];
		try {
			tables = (JSON.parse((e as MessageEvent<string>).data) as { tables: string[] }).tables;
		} catch {
			return;
		}
		if (tables.includes('*')) {
			void qc.invalidateQueries();
			return;
		}
		const seen = new Set<string>();
		for (const t of tables) {
			for (const key of keysByTable[t] ?? []) {
				const id = key.join('/');
				if (!seen.has(id)) {
					seen.add(id);
					void qc.invalidateQueries({ queryKey: key });
				}
			}
		}
	});
	return () => source.close();
}
