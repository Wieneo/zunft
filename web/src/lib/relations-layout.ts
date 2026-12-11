import ELK, { type ElkNode, type ElkExtendedEdge } from 'elkjs/lib/elk-api.js';
import elkWorker from 'elkjs/lib/elk-worker.min.js?url';
import type { CatalogRepo, RepoLink } from '#lib/api/client.js';
import { groupOf, shortName, type LinkKind } from '#lib/relations.js';

// The map's layout (D87), a bundled flow: every repository once and every link drawn, flowing
// left to right, what deploys or uses something to its left. ELK's layered algorithm places the
// boxes and routes the lines at right angles. Each box has a port per kind of link on each side,
// and lines that share a port share a trunk that branches like a tree, so a repository with many
// links has one line that splits instead of a fan. A link that would have to run back to the left
// (a loop) is left out of the layout and drawn as a dashed curve, which crosses the straight lines
// instead of running alongside them.

/** A repository linked with at least this many others, and with more than a third of them, is a hub. */
export const hubMin = 8;

/** The repositories on the map linked with many of the others: they're outlined. */
export function hubsOf(repos: CatalogRepo[], links: RepoLink[]): Set<string> {
	const on = new Set(repos.map((r) => r.id));
	const near = new Map<string, Set<string>>();
	for (const l of links) {
		if (!on.has(l.from) || !on.has(l.to) || l.status === 'hidden' || l.from === l.to) continue;
		(near.get(l.from) ?? near.set(l.from, new Set()).get(l.from)!).add(l.to);
		(near.get(l.to) ?? near.set(l.to, new Set()).get(l.to)!).add(l.from);
	}
	const linked = near.size;
	return new Set(
		[...near.entries()]
			.filter(([, n]) => n.size >= hubMin && n.size * 3 > linked - 1)
			.map(([id]) => id)
	);
}

type Point = { x: number; y: number };
export type MapNode = {
	id: string;
	label: string;
	hub: boolean;
	x: number;
	y: number;
	w: number;
	h: number;
};
export type MapGroup = { id: string; label: string; x: number; y: number; w: number; h: number };
/** A link drawn at right angles; key is the link's: from>to:kind. */
export type MapEdge = { key: string; from: string; to: string; kind: LinkKind; points: Point[] };
/** A link that runs back: a curve from its start through two control points to its end. */
export type MapLoop = MapEdge;
export type MapLayout = {
	width: number;
	height: number;
	nodes: MapNode[];
	groups: MapGroup[];
	edges: MapEdge[];
	loops: MapLoop[];
};

/** Box sizes: the label's width plus padding. */
export const box = { pad: 36, height: 40 };
const kinds: LinkKind[] = ['deploys', 'library', 'calls'];

const spacing = {
	'elk.layered.spacing.nodeNodeBetweenLayers': '100',
	'elk.spacing.nodeNode': '18',
	'elk.spacing.edgeEdge': '8',
	'elk.spacing.edgeNode': '16',
	'elk.layered.spacing.edgeNodeBetweenLayers': '16',
	'elk.layered.spacing.edgeEdgeBetweenLayers': '8',
	'elk.spacing.componentComponent': '56'
};

/** The gap between the pieces packed onto the map, and the boxes in a grid. */
const gap = { piece: 56, grid: 20 };
const groupPadding = { top: 44, side: 24 };
/** How far a loop's curve swings out, and the room kept below a piece for it. */
const swing = 90;

let elk: InstanceType<typeof ELK> | undefined;

/** A part of the map laid out on its own: linked repositories, or a grid of unlinked ones. */
type Piece = MapLayout & { size: number };

/**
 * Lays the map out. Every link counts, filtered or not, so filters only show and hide lines and
 * the boxes stay where they are; the same repositories and links always come out the same way.
 *
 * Repositories linked with each other are laid out together; parts not linked with the rest are
 * laid out on their own, and repositories without links go into a grid per group. The pieces are
 * packed in rows as wide as the map's area, biggest first, so the map uses the screen's width
 * instead of growing into one tall column.
 */
export async function layoutMap(opts: {
	repos: CatalogRepo[];
	links: RepoLink[];
	grouped: boolean;
	/** How wide the rows may get, in layout px: the area's width at the zoom the map opens at. */
	rowWidth: number;
	measure: (text: string) => number;
}): Promise<MapLayout> {
	elk ??= new ELK({ workerUrl: elkWorker });
	const repos = [...opts.repos].sort(
		(a, b) => groupOf(a).localeCompare(groupOf(b)) || a.name.localeCompare(b.name)
	);
	const byId = new Map(repos.map((r) => [r.id, r]));
	const hubs = hubsOf(repos, opts.links);
	const sizes = new Map<string, MapNode>();
	for (const r of repos) {
		const label = shortName(r.name);
		const w = Math.ceil(opts.measure(label) + box.pad);
		sizes.set(r.id, { id: r.id, label, hub: hubs.has(r.id), x: 0, y: 0, w, h: box.height });
	}

	// One line per pair and kind.
	const links = new Map<string, Omit<MapEdge, 'points'>>();
	for (const l of opts.links) {
		if (l.status === 'hidden' || l.from === l.to || !byId.has(l.from) || !byId.has(l.to)) continue;
		const key = `${l.from}>${l.to}:${l.kind}`;
		if (!links.has(key)) links.set(key, { key, from: l.from, to: l.to, kind: l.kind });
	}

	// Parts: repositories joined by links.
	const parent = new Map(repos.map((r) => [r.id, r.id]));
	const find = (id: string): string => {
		let p = parent.get(id)!;
		while (p !== parent.get(p)) p = parent.get(p)!;
		parent.set(id, p);
		return p;
	};
	for (const e of links.values()) parent.set(find(e.from), find(e.to));
	const parts = new Map<string, CatalogRepo[]>();
	for (const r of repos) parts.set(find(r.id), [...(parts.get(find(r.id)) ?? []), r]);

	const pieces: Piece[] = [];
	const alone = new Map<string, CatalogRepo[]>();
	for (const members of parts.values()) {
		if (members.length === 1) {
			const g = opts.grouped ? groupOf(members[0]) : '';
			alone.set(g, [...(alone.get(g) ?? []), members[0]]);
			continue;
		}
		const ids = new Set(members.map((r) => r.id));
		const own = [...links.values()].filter((e) => ids.has(e.from));
		pieces.push(await part(members, own, sizes, opts.grouped));
	}
	for (const [g, members] of alone) pieces.push(grid(members, sizes, g, opts.rowWidth / 2));
	return pack(pieces, Math.max(opts.rowWidth, ...pieces.map((p) => p.width)));
}

/**
 * Linked repositories, laid out by ELK, with groups as boxes in them. A first pass finds the links
 * that run back to the left; the second leaves them out, and they're drawn as curves.
 */
async function part(
	members: CatalogRepo[],
	edges: Omit<MapEdge, 'points'>[],
	sizes: Map<string, MapNode>,
	grouped: boolean
): Promise<Piece> {
	const node = (r: CatalogRepo): ElkNode => ({
		id: r.id,
		width: sizes.get(r.id)!.w,
		height: sizes.get(r.id)!.h,
		layoutOptions: { 'elk.portConstraints': 'FIXED_SIDE' },
		ports: kinds.flatMap((k) => [
			{ id: `${r.id}.in.${k}`, width: 1, height: 1, layoutOptions: { 'elk.port.side': 'WEST' } },
			{ id: `${r.id}.out.${k}`, width: 1, height: 1, layoutOptions: { 'elk.port.side': 'EAST' } }
		])
	});
	const groupNames = new Map<string, string>();
	let children: ElkNode[];
	if (grouped) {
		const byGroup = new Map<string, CatalogRepo[]>();
		for (const r of members) byGroup.set(groupOf(r), [...(byGroup.get(groupOf(r)) ?? []), r]);
		children = [...byGroup.entries()].map(([g, rs], i) => {
			groupNames.set(`g${i}`, g);
			return {
				id: `g${i}`,
				layoutOptions: {
					...spacing,
					'elk.padding': `[top=${groupPadding.top},left=${groupPadding.side},bottom=${groupPadding.side},right=${groupPadding.side}]`
				},
				children: rs.map(node)
			};
		});
	} else {
		children = members.map(node);
	}
	const graph = (es: Omit<MapEdge, 'points'>[]): ElkNode => ({
		id: 'root',
		layoutOptions: {
			'elk.algorithm': 'layered',
			'elk.direction': 'RIGHT',
			'elk.edgeRouting': 'ORTHOGONAL',
			'elk.layered.mergeEdges': 'true',
			'elk.layered.nodePlacement.strategy': 'NETWORK_SIMPLEX',
			'elk.layered.cycleBreaking.strategy': 'GREEDY',
			'elk.hierarchyHandling': grouped ? 'INCLUDE_CHILDREN' : 'SEPARATE_CHILDREN',
			'elk.json.shapeCoords': 'ROOT',
			'elk.json.edgeCoords': 'ROOT',
			'elk.padding': '[top=0,left=0,bottom=0,right=0]',
			...spacing
		},
		children,
		edges: es.map((e): ElkExtendedEdge => ({
			id: e.key,
			sources: [`${e.from}.out.${e.kind}`],
			targets: [`${e.to}.in.${e.kind}`]
		}))
	});
	const route = (e: ElkExtendedEdge): Point[] => {
		const s = e.sections?.[0];
		return s
			? [s.startPoint, ...(s.bendPoints ?? []), s.endPoint].map((p) => ({ x: p.x, y: p.y }))
			: [];
	};

	let out = await elk!.layout(graph(edges));
	const back = new Set(
		(out.edges ?? []).flatMap((e) => {
			const p = route(e);
			return p.length && p[p.length - 1].x < p[0].x ? [e.id] : [];
		})
	);
	if (back.size) out = await elk!.layout(graph(edges.filter((e) => !back.has(e.key))));

	const nodes: MapNode[] = [];
	const groups: MapGroup[] = [];
	const place = (n: ElkNode) => {
		const m = sizes.get(n.id);
		if (m) nodes.push({ ...m, x: Math.round(n.x ?? 0), y: Math.round(n.y ?? 0) });
		else if (groupNames.has(n.id))
			groups.push({
				id: n.id,
				label: groupNames.get(n.id)!,
				x: n.x ?? 0,
				y: n.y ?? 0,
				w: n.width ?? 0,
				h: n.height ?? 0
			});
		for (const c of n.children ?? []) place(c);
	};
	for (const c of out.children ?? []) place(c);
	const byKey = new Map(edges.map((e) => [e.key, e]));
	const drawn: MapEdge[] = (out.edges ?? []).flatMap((e) => {
		const m = byKey.get(e.id);
		const points = route(e);
		return m && points.length ? [{ ...m, points }] : [];
	});

	// The loops: out of the side that faces the other box, into its bottom.
	const at = new Map(nodes.map((n) => [n.id, n]));
	const loops: MapLoop[] = edges
		.filter((e) => back.has(e.key))
		.flatMap((e) => {
			const a = at.get(e.from),
				b = at.get(e.to);
			if (!a || !b) return [];
			const left = b.x + b.w / 2 < a.x + a.w / 2;
			const start = { x: left ? a.x : a.x + a.w, y: a.y + a.h / 2 };
			const end = { x: b.x + b.w / 2, y: b.y + b.h + 1 };
			return [
				{
					...e,
					points: [
						start,
						{ x: start.x + (left ? -swing : swing), y: start.y },
						{ x: end.x, y: end.y + swing },
						end
					]
				}
			];
		});

	return {
		width: Math.ceil(out.width ?? 0),
		height: Math.ceil(out.height ?? 0) + (loops.length ? swing : 0),
		nodes,
		groups,
		edges: drawn,
		loops,
		size: members.length
	};
}

/** Repositories without links: a grid, in their group's box. */
function grid(
	members: CatalogRepo[],
	sizes: Map<string, MapNode>,
	group: string,
	maxWidth: number
): Piece {
	const inset = group ? groupPadding : { top: 0, side: 0 };
	const limit = Math.max(maxWidth, ...members.map((r) => sizes.get(r.id)!.w));
	const nodes: MapNode[] = [];
	let x = 0,
		y = 0,
		row = 0,
		width = 0;
	for (const r of members) {
		const m = sizes.get(r.id)!;
		if (x > 0 && x + m.w > limit) {
			x = 0;
			y += row + gap.grid;
			row = 0;
		}
		nodes.push({ ...m, x: inset.side + x, y: inset.top + y });
		x += m.w + gap.grid;
		width = Math.max(width, x - gap.grid);
		row = Math.max(row, m.h);
	}
	const w = width + 2 * inset.side,
		h = y + row + inset.top + inset.side;
	const groups: MapGroup[] = group ? [{ id: `grid:${group}`, label: group, x: 0, y: 0, w, h }] : [];
	return { width: w, height: h, nodes, groups, edges: [], loops: [], size: members.length };
}

/** Packs the pieces in rows no wider than the map's area: the biggest first. */
function pack(pieces: Piece[], rowWidth: number): MapLayout {
	pieces.sort(
		(a, b) => b.edges.length + b.loops.length - (a.edges.length + a.loops.length) || b.size - a.size
	);
	const out: MapLayout = { width: 0, height: 0, nodes: [], groups: [], edges: [], loops: [] };
	let x = 0,
		y = 0,
		row = 0,
		n = 0;
	for (const p of pieces) {
		if (x > 0 && x + p.width > rowWidth) {
			x = 0;
			y += row + gap.piece;
			row = 0;
		}
		const dx = x,
			dy = y,
			k = n++;
		const move = (q: Point) => ({ x: q.x + dx, y: q.y + dy });
		out.nodes.push(...p.nodes.map((m) => ({ ...m, x: m.x + dx, y: m.y + dy })));
		out.groups.push(
			...p.groups.map((g) => ({ ...g, id: `${k}:${g.id}`, x: g.x + dx, y: g.y + dy }))
		);
		out.edges.push(...p.edges.map((e) => ({ ...e, points: e.points.map(move) })));
		out.loops.push(...p.loops.map((e) => ({ ...e, points: e.points.map(move) })));
		x += p.width + gap.piece;
		out.width = Math.max(out.width, x - gap.piece);
		row = Math.max(row, p.height);
	}
	out.height = y + row;
	return out;
}
