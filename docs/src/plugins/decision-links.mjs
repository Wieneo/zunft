// Design decisions are numbered (D1, D2, …) and the docs cite them by number. This links every
// such number in the text to its row on the decisions page, and gives each row of that page's
// table an anchor (#d42).

const pattern = /\bD([1-9][0-9]{0,3})\b/g;
const skip = new Set(['link', 'linkReference', 'inlineCode', 'code', 'heading', 'html']);

/** @param {{ base: string }} options */
export function decisionLinks({ base }) {
	const root = base.endsWith('/') ? base : base + '/';
	const page = root + 'project/decisions/';
	return () => (tree, file) => {
		const onDecisionsPage = (file.path ?? '').endsWith('/project/decisions.md');
		if (onDecisionsPage) anchorRows(tree);
		link(tree, (n) => (onDecisionsPage ? '#d' + n : page + '#d' + n));
	};
}

function anchorRows(node) {
	if (node.type === 'tableRow') {
		const first = node.children?.[0]?.children;
		if (first?.length === 1 && first[0].type === 'text' && /^D[0-9]+$/.test(first[0].value)) {
			node.data = { ...node.data, hProperties: { id: first[0].value.toLowerCase() } };
		}
		return;
	}
	for (const child of node.children ?? []) anchorRows(child);
}

function link(node, href) {
	if (!node.children) return;
	const out = [];
	for (const child of node.children) {
		if (child.type === 'text') {
			out.push(...split(child.value, href));
		} else {
			if (!skip.has(child.type)) link(child, href);
			out.push(child);
		}
	}
	node.children = out;
}

function split(value, href) {
	const nodes = [];
	let last = 0;
	for (const m of value.matchAll(pattern)) {
		if (m.index > last) nodes.push({ type: 'text', value: value.slice(last, m.index) });
		nodes.push({ type: 'link', url: href(m[1]), children: [{ type: 'text', value: m[0] }] });
		last = m.index + m[0].length;
	}
	if (last === 0) return [{ type: 'text', value }];
	if (last < value.length) nodes.push({ type: 'text', value: value.slice(last) });
	return nodes;
}
