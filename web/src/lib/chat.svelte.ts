import type { QueryClient } from '@tanstack/svelte-query';
import type { ChatLookup, ChatTurn } from '#lib/api/client.js';

// The chat (D117): a question goes to POST /api/chat/ask, and the answer comes back as a stream of
// events while the model writes it and Zunft looks things up for it. The answer in the making
// lives here, outside any page, so it keeps coming while someone looks at another page of Zunft.
// Stopping it (or leaving Zunft) ends it on the server too; what there is of it is kept.

/** One of Zunft's tools at work for the answer, or done. */
export type LiveLookup = ChatLookup & { running: boolean };

/** An answer while it is made. */
export type LiveTurn = {
	/** The thread it belongs to; null until the server has named it (a new chat). */
	thread: string | null;
	question: string;
	text: string;
	/** The model works and shows nothing yet: no thinking, no text, no lookup running. */
	waiting: boolean;
	/** What the model thought so far, how long it thought before now, and since when it thinks
	 *  now (null while it doesn't). */
	thought: string;
	thoughtMs: number;
	thinkingSince: number | null;
	lookups: LiveLookup[];
	/** Earlier turns that no longer fit into what the model reads. */
	forgotten: number;
};

/** The model stopped thinking: its time so far is kept. */
function stopThinking(t: LiveTurn) {
	if (t.thinkingSince !== null) {
		t.thoughtMs += Date.now() - t.thinkingSince;
		t.thinkingSince = null;
	}
}

export const chat = $state<{ live: LiveTurn | null }>({ live: null });

let abort: AbortController | null = null;

/** Stops the answer in the making. */
export function stop() {
	abort?.abort();
}

type Event =
	| { type: 'turn'; thread: string; turn: number; forgotten: number }
	| { type: 'thinking'; text: string }
	| { type: 'text'; text: string }
	| { type: 'lookup'; running: boolean; lookup: ChatLookup }
	| { type: 'done'; turn: ChatTurn }
	| { type: 'error'; message: string };

/** Reads a stream of server-sent events, one JSON object each. */
export async function* events(body: ReadableStream<Uint8Array>): AsyncGenerator<Event> {
	const reader = body.getReader();
	const decoder = new TextDecoder();
	let rest = '';
	for (;;) {
		const { value, done } = await reader.read();
		if (done) return;
		rest += decoder.decode(value, { stream: true });
		for (;;) {
			const end = rest.indexOf('\n\n');
			if (end < 0) break;
			const block = rest.slice(0, end);
			rest = rest.slice(end + 2);
			for (const line of block.split('\n')) {
				if (line.startsWith('data: ')) yield JSON.parse(line.slice(6)) as Event;
			}
		}
	}
}

/**
 * Asks a question in a thread, or in a new one, and follows the answer until it ends. `opened`
 * is called once the server has named the thread, which for a new chat is the moment it exists.
 * It returns what went wrong, for the person, or null.
 */
export async function ask(
	qc: QueryClient,
	thread: string | null,
	question: string,
	opened: (thread: string) => void
): Promise<string | null> {
	if (chat.live) return 'Zunft is still answering your last question.';
	const live: LiveTurn = {
		thread,
		question,
		text: '',
		waiting: true,
		thought: '',
		thoughtMs: 0,
		thinkingSince: null,
		lookups: [],
		forgotten: 0
	};
	chat.live = live;
	abort = new AbortController();
	let failure: string | null = null;
	let id = thread;
	try {
		const res = await fetch('/api/chat/ask', {
			method: 'POST',
			headers: { 'Content-Type': 'application/json' },
			body: JSON.stringify({ thread: thread ?? '', question }),
			signal: abort.signal
		});
		if (!res.ok || !res.body) {
			const problem = (await res.json().catch(() => null)) as { detail?: string } | null;
			return problem?.detail ?? `Zunft answered with status ${res.status}.`;
		}
		for await (const e of events(res.body)) {
			// The state object is what the page reads: change it through the proxy.
			const now: LiveTurn | null = chat.live;
			if (!now) break;
			if (e.type === 'turn') {
				now.thread = id = e.thread;
				now.forgotten = e.forgotten;
				opened(e.thread);
				void qc.invalidateQueries({ queryKey: ['chat-threads'] });
			} else if (e.type === 'thinking') {
				now.waiting = false;
				now.thinkingSince ??= Date.now();
				now.thought += e.text;
			} else if (e.type === 'text') {
				now.waiting = false;
				stopThinking(now);
				now.text += e.text;
			} else if (e.type === 'lookup') {
				stopThinking(now);
				const at = now.lookups.findIndex((l) => l.id === e.lookup.id);
				const l: LiveLookup = { ...e.lookup, running: e.running };
				if (at < 0) now.lookups.push(l);
				else now.lookups[at] = l;
				// After a lookup the model reads its result before it shows anything again.
				now.waiting = !e.running;
			} else if (e.type === 'error') {
				failure = e.message;
			}
		}
	} catch (err) {
		// Stopped by the person: not a failure.
		if (!(err instanceof DOMException && err.name === 'AbortError')) {
			failure = 'The connection to Zunft broke off.';
		}
	} finally {
		abort = null;
		// The thread as the server keeps it replaces the answer in the making.
		if (id) await qc.invalidateQueries({ queryKey: ['chat-thread', id] });
		void qc.invalidateQueries({ queryKey: ['chat-threads'] });
		chat.live = null;
	}
	return failure;
}

/** What an answer rests on, in the words the page shows. */
export const basisLabel: Record<ChatTurn['basis'], { label: string; hint: string }> = {
	sources: {
		label: 'With sources',
		hint: 'Zunft looked these up for the answer. The answer is still the model’s reading of them.'
	},
	nothing: {
		label: 'Looked, found nothing',
		hint: 'Zunft looked, and none of its lookups found anything: the answer can only say so, or rest on the model alone.'
	},
	list: {
		label: 'From the list of repositories',
		hint: 'Nothing was looked up: the answer rests on the list of repositories Zunft gives the model with every question. What it says beyond that list is the model’s own.'
	},
	earlier: {
		label: 'From earlier in this chat',
		hint: 'Nothing was looked up for this answer; it rests on what Zunft looked up before.'
	},
	model: {
		label: 'From the model alone, not checked',
		hint: 'Nothing was looked up: the answer is what the model knows by itself, and nobody checked it.'
	}
};
