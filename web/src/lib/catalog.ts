import type { ServiceFact } from '#lib/api/client.js';

/** A fact as a sentence: "billing-api uses ledger-api". */
export function factSentence(f: ServiceFact) {
	const verbs: Record<ServiceFact['kind'], string> = {
		repo: 'lives in the repository',
		workload: 'runs as',
		image: 'ships as the image',
		chart: 'is deployed by the Helm chart',
		program: 'is the Go program',
		owner: 'is owned by',
		depends_on: 'uses',
		alert_rule: 'is watched by the alert rule'
	};
	return `${f.service} ${verbs[f.kind]} ${f.value}`;
}
