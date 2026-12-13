// A small reader of the Markdown models write: headings, paragraphs, lists, quotes, tables,
// fenced code, and inside a line code, bold, italics and links. It turns a text into blocks and
// spans that a component renders as elements. Nothing in the text is ever taken as HTML, so what a
// model writes can't run in the page. A text that stops mid-way (an answer while it streams)
// reads up to where it is: an open fence is code so far.

export type Span =
	| { type: 'text'; text: string }
	| { type: 'code'; text: string }
	| { type: 'strong'; spans: Span[] }
	| { type: 'em'; spans: Span[] }
	| { type: 'link'; href: string; spans: Span[] };

export type Block =
	| { type: 'heading'; level: number; spans: Span[] }
	| { type: 'paragraph'; spans: Span[] }
	| { type: 'code'; lang: string; text: string }
	| { type: 'list'; items: { level: number; marker: string; spans: Span[] }[] }
	| { type: 'quote'; blocks: Block[] }
	| { type: 'table'; head: Span[][]; rows: Span[][][] }
	| { type: 'rule' };

// One pattern for everything inside a line, tried from the left: code first, since nothing inside
// it counts; then bold, italics, a link with its text, and an address on its own.
const inline =
	/(`+)(.+?)\1(?!`)|\*\*(?=\S)(.+?)\*\*|__(?=\S)(.+?)__|(?<![\w*])\*(?=[^\s*])(.+?)\*(?![\w*])|(?<!\w)_(?=[^\s_])(.+?)_(?!\w)|\[([^\]]+)\]\(([^)\s]+)\)|(https?:\/\/[^\s<>()[\]]+[^\s<>()[\].,;:!?'"])/g;

/** A link is followed only to a web address or a place in Zunft. */
function safe(href: string): boolean {
	return /^https?:\/\//.test(href) || /^\/(?!\/)/.test(href);
}

export function spans(text: string): Span[] {
	const out: Span[] = [];
	const plain = (s: string) => {
		if (!s) return;
		const last = out[out.length - 1];
		if (last?.type === 'text') last.text += s;
		else out.push({ type: 'text', text: s });
	};
	let at = 0;
	for (const m of text.matchAll(inline)) {
		plain(text.slice(at, m.index));
		at = m.index + m[0].length;
		if (m[2] !== undefined) out.push({ type: 'code', text: m[2].trim() || m[2] });
		else if (m[3] !== undefined) out.push({ type: 'strong', spans: spans(m[3]) });
		else if (m[4] !== undefined) out.push({ type: 'strong', spans: spans(m[4]) });
		else if (m[5] !== undefined) out.push({ type: 'em', spans: spans(m[5]) });
		else if (m[6] !== undefined) out.push({ type: 'em', spans: spans(m[6]) });
		else if (m[7] !== undefined) {
			if (safe(m[8])) out.push({ type: 'link', href: m[8], spans: spans(m[7]) });
			else plain(m[0]);
		} else out.push({ type: 'link', href: m[9], spans: [{ type: 'text', text: m[9] }] });
	}
	plain(text.slice(at));
	return out;
}

const fence = /^\s{0,3}(```+|~~~+)\s*([\w+#.-]*)\s*$/;
const heading = /^\s{0,3}(#{1,6})\s+(.*?)\s*#*\s*$/;
const rule = /^\s{0,3}([-*_])(?:\s*\1){2,}\s*$/;
const item = /^(\s*)([-*+]|\d{1,9}[.)])\s+(.*)$/;
const divider = /^\s*\|?\s*:?-+:?\s*(\|\s*:?-+:?\s*)*\|?\s*$/;

function cells(line: string): string[] {
	const t = line.trim().replace(/^\|/, '').replace(/\|$/, '');
	return t.split(/(?<!\\)\|/).map((c) => c.trim().replaceAll('\\|', '|'));
}

export function blocks(text: string): Block[] {
	const lines = text.replaceAll('\r\n', '\n').split('\n');
	const out: Block[] = [];
	let i = 0;
	while (i < lines.length) {
		const line = lines[i];
		if (!line.trim()) {
			i++;
			continue;
		}
		const f = fence.exec(line);
		if (f) {
			const body: string[] = [];
			i++;
			while (i < lines.length && !(lines[i].trim().startsWith(f[1]) && fence.test(lines[i]))) {
				body.push(lines[i++]);
			}
			i++; // the closing fence, or the end of a text still being written
			out.push({ type: 'code', lang: f[2], text: body.join('\n') });
			continue;
		}
		const h = heading.exec(line);
		if (h) {
			out.push({ type: 'heading', level: h[1].length, spans: spans(h[2]) });
			i++;
			continue;
		}
		if (rule.test(line)) {
			out.push({ type: 'rule' });
			i++;
			continue;
		}
		if (/^\s{0,3}>/.test(line)) {
			const body: string[] = [];
			while (i < lines.length && /^\s{0,3}>/.test(lines[i])) {
				body.push(lines[i++].replace(/^\s{0,3}>\s?/, ''));
			}
			out.push({ type: 'quote', blocks: blocks(body.join('\n')) });
			continue;
		}
		if (line.includes('|') && i + 1 < lines.length && divider.test(lines[i + 1])) {
			const head = cells(line).map(spans);
			const rows: Span[][][] = [];
			i += 2;
			while (i < lines.length && lines[i].includes('|') && lines[i].trim()) {
				rows.push(cells(lines[i++]).map(spans));
			}
			out.push({ type: 'table', head, rows });
			continue;
		}
		if (item.test(line)) {
			const items: { level: number; marker: string; text: string }[] = [];
			while (i < lines.length) {
				const m = item.exec(lines[i]);
				if (m) {
					const marker = /\d/.test(m[2]) ? m[2].replace(')', '.') : '•';
					items.push({ level: Math.min(Math.floor(m[1].length / 2), 4), marker, text: m[3] });
				} else if (lines[i].trim() && /^\s+/.test(lines[i]) && !fence.test(lines[i])) {
					items[items.length - 1].text += ' ' + lines[i].trim(); // an item that goes on
				} else if (!lines[i].trim() && i + 1 < lines.length && item.test(lines[i + 1])) {
					// A blank line between two items doesn't end the list.
				} else break;
				i++;
			}
			out.push({
				type: 'list',
				items: items.map((it) => ({ level: it.level, marker: it.marker, spans: spans(it.text) }))
			});
			continue;
		}
		const para: string[] = [];
		while (
			i < lines.length &&
			lines[i].trim() &&
			!fence.test(lines[i]) &&
			!heading.test(lines[i]) &&
			!rule.test(lines[i]) &&
			!/^\s{0,3}>/.test(lines[i]) &&
			!(para.length && item.test(lines[i]))
		) {
			para.push(lines[i++].trim());
		}
		out.push({ type: 'paragraph', spans: spans(para.join('\n')) });
	}
	return out;
}
