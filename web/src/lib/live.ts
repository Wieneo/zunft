import type { QueryClient } from '@tanstack/svelte-query';

// Live updates: the server names the tables that changed (GET /api/events, server-sent events
// from Postgres notifications), and this reloads what the open pages show of them. Only queries a
// page is showing reload; the others are marked stale and load when opened.
export const keysByTable: Record<string, string[][]> = {
	cases: [['cases'], ['case']],
	designs: [['design'], ['cases'], ['case'], ['approvals-summary']],
	finding_checks: [['cases'], ['case'], ['findings'], ['finding']],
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
		['catalog-repos'],
		['cases'],
		['case'],
		['design']
	],
	review_requests: [['review-request'], ['review-requests'], ['cases'], ['case']],
	reviews: [
		['review-request'],
		['review-requests'],
		['run'],
		['outbox-review'],
		['cases'],
		['case']
	],
	review_splits: [['review-request'], ['review-requests'], ['cases'], ['case']],
	review_parts: [['review-request'], ['review-requests']],
	work_items: [['work-items'], ['work-item'], ['cases'], ['case']],
	change_sets: [
		['work-items'],
		['work-item'],
		['change-set'],
		['engineer-questions'],
		['approvals-summary'],
		['cases'],
		['case']
	],
	outbox_items: [
		['outbox'],
		['approvals-summary'],
		['work-items'],
		['work-item'],
		['change-set'],
		['outbox-review'],
		['cases'],
		['case']
	],
	pull_requests: [['work-items'], ['work-item'], ['review-request'], ['cases'], ['case']],
	pull_request_checks: [['work-items'], ['work-item'], ['outbox'], ['cases'], ['case']],
	pull_request_conflicts: [['work-items'], ['work-item'], ['cases'], ['case']],
	findings: [
		['findings'],
		['finding'],
		['catalog-repos'],
		['status'],
		['finding-judgements'],
		['cases'],
		['case']
	],
	finding_judgements: [['finding-judgements'], ['findings']],
	compactions: [['repo-compaction'], ['runs']],
	memory_entries: [['memory'], ['approvals-summary']],
	memory_refusals: [['refusals'], ['approvals-summary']],
	dependency_requests: [
		['dependency-requests'],
		['repo-dependencies'],
		['approvals-summary'],
		['cases'],
		['case']
	],
	dependency_commands: [['dependency-requests'], ['repo-dependencies']],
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
	llm_slots: [['capacity']],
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
