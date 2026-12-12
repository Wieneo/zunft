import { describe, expect, it } from 'vitest';
import { factSentence } from '#lib/catalog.js';

describe('factSentence', () => {
	it('reads a fact as a sentence', () => {
		expect(
			factSentence({ service: 'billing-api', kind: 'depends_on', value: 'ledger-api' } as never)
		).toBe('billing-api uses ledger-api');
	});
});
