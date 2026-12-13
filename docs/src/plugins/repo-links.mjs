// Links between the docs are written as relative links to the Markdown files, so they work when
// the files are read on GitHub too. This turns them into the site's addresses, and a relative
// link to anything else in the repository (code, ROADMAP.md) into its address on GitHub. A link
// to a file that doesn't exist fails the build.

import fs from 'node:fs';
import path from 'node:path';
import { fileURLToPath } from 'node:url';

const repoRoot = path.resolve(fileURLToPath(new URL('../../..', import.meta.url)));
const contentDir = path.join(repoRoot, 'docs', 'src', 'content', 'docs');
const github = 'https://github.com/zunft-org/zunft';

/** @param {{ base: string }} options */
export function repoLinks({ base }) {
	const root = base.endsWith('/') ? base : base + '/';
	return () => (tree, file) => {
		const from = file.path;
		if (!from) return;
		walk(tree, (node) => {
			if (node.type !== 'link' && node.type !== 'definition') return;
			const url = node.url;
			if (!url || /^[a-z][a-z0-9+.-]*:/i.test(url) || url.startsWith('#') || url.startsWith('/')) {
				return;
			}
			const [target, hash] = url.split('#');
			const abs = path.resolve(path.dirname(from), decodeURIComponent(target));
			if (!fs.existsSync(abs)) {
				throw new Error(`${path.relative(repoRoot, from)}: the link ${url} points to nothing`);
			}
			const anchor = hash ? '#' + hash : '';
			if (abs.startsWith(contentDir + path.sep) && /\.mdx?$/.test(abs)) {
				const slug = path
					.relative(contentDir, abs)
					.replace(/\.mdx?$/, '')
					.split(path.sep)
					.join('/')
					.replace(/(^|\/)index$/, '');
				node.url = root + (slug ? slug + '/' : '') + anchor;
			} else if (abs.startsWith(repoRoot + path.sep)) {
				const rel = path.relative(repoRoot, abs).split(path.sep).join('/');
				const kind = fs.statSync(abs).isDirectory() ? 'tree' : 'blob';
				node.url = `${github}/${kind}/main/${rel}${anchor}`;
			}
		});
	};
}

function walk(node, visit) {
	visit(node);
	for (const child of node.children ?? []) walk(child, visit);
}
