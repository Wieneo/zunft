import { describe, expect, it } from 'vitest';
import { blocks, spans } from './markdown';

describe('spans', () => {
	it('reads code, bold, italics and links in a line', () => {
		expect(
			spans('Use `retry.Payment` **three** times, *not* more: [docs](https://x.test/a).')
		).toEqual([
			{ type: 'text', text: 'Use ' },
			{ type: 'code', text: 'retry.Payment' },
			{ type: 'text', text: ' ' },
			{ type: 'strong', spans: [{ type: 'text', text: 'three' }] },
			{ type: 'text', text: ' times, ' },
			{ type: 'em', spans: [{ type: 'text', text: 'not' }] },
			{ type: 'text', text: ' more: ' },
			{ type: 'link', href: 'https://x.test/a', spans: [{ type: 'text', text: 'docs' }] },
			{ type: 'text', text: '.' }
		]);
	});

	it('leaves what only looks like markup', () => {
		expect(spans('2 * 3 * 4, snake_case_name and a_b')).toEqual([
			{ type: 'text', text: '2 * 3 * 4, snake_case_name and a_b' }
		]);
		// Nothing inside code counts.
		expect(spans('`**not bold**`')).toEqual([{ type: 'code', text: '**not bold**' }]);
	});

	it('follows links only to the web or into Zunft', () => {
		expect(spans('[x](javascript:alert(1)) [y](/work) https://x.test/a.')).toEqual([
			{ type: 'text', text: '[x](javascript:alert(1)) ' },
			{ type: 'link', href: '/work', spans: [{ type: 'text', text: 'y' }] },
			{ type: 'text', text: ' ' },
			{
				type: 'link',
				href: 'https://x.test/a',
				spans: [{ type: 'text', text: 'https://x.test/a' }]
			},
			{ type: 'text', text: '.' }
		]);
		expect(spans('<script>alert(1)</script>')).toEqual([
			{ type: 'text', text: '<script>alert(1)</script>' }
		]);
	});
});

describe('blocks', () => {
	it('reads headings, paragraphs, lists, quotes, rules and code', () => {
		const got = blocks(
			[
				'## Retries',
				'',
				'It retries',
				'three times.',
				'',
				'- one',
				'  - nested',
				'  goes on',
				'',
				'- two',
				'',
				'1. first',
				'2) second',
				'',
				'> quoted',
				'> lines',
				'',
				'---',
				'',
				'```go',
				'func retry() {}',
				'',
				'// # not a heading',
				'```',
				'after'
			].join('\n')
		);
		expect(got.map((b) => b.type)).toEqual([
			'heading',
			'paragraph',
			'list',
			'quote',
			'rule',
			'code',
			'paragraph'
		]);
		expect(got[1]).toEqual({
			type: 'paragraph',
			spans: [{ type: 'text', text: 'It retries\nthree times.' }]
		});
		// Items keep their own markers, so bullets and numbers after one another are one list.
		expect(got[2]).toEqual({
			type: 'list',
			items: [
				{ level: 0, marker: '•', spans: [{ type: 'text', text: 'one' }] },
				{ level: 1, marker: '•', spans: [{ type: 'text', text: 'nested goes on' }] },
				{ level: 0, marker: '•', spans: [{ type: 'text', text: 'two' }] },
				{ level: 0, marker: '1.', spans: [{ type: 'text', text: 'first' }] },
				{ level: 0, marker: '2.', spans: [{ type: 'text', text: 'second' }] }
			]
		});
		expect(got[3]).toEqual({
			type: 'quote',
			blocks: [{ type: 'paragraph', spans: [{ type: 'text', text: 'quoted\nlines' }] }]
		});
		expect(got[5]).toEqual({
			type: 'code',
			lang: 'go',
			text: 'func retry() {}\n\n// # not a heading'
		});
	});

	it('reads a table', () => {
		const got = blocks(
			'| Setting | Value |\n|---|---|\n| **Max** | 5 |\n| Wait | `30s` |\n\nDone.'
		);
		expect(got[0]).toEqual({
			type: 'table',
			head: [[{ type: 'text', text: 'Setting' }], [{ type: 'text', text: 'Value' }]],
			rows: [
				[
					[{ type: 'strong', spans: [{ type: 'text', text: 'Max' }] }],
					[{ type: 'text', text: '5' }]
				],
				[[{ type: 'text', text: 'Wait' }], [{ type: 'code', text: '30s' }]]
			]
		});
		expect(got[1].type).toBe('paragraph');
	});

	it('reads an answer that is still being written', () => {
		// An open fence is code so far.
		expect(blocks('Here:\n\n```go\nfunc a() {')).toEqual([
			{ type: 'paragraph', spans: [{ type: 'text', text: 'Here:' }] },
			{ type: 'code', lang: 'go', text: 'func a() {' }
		]);
		expect(blocks('')).toEqual([]);
	});
});
