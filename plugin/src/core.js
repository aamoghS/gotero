// Pure logic: no Zotero, no DOM, no network. Loaded by bootstrap.js and by `bun test`.
// Everything that reads remote or user text treats it as hostile.
var GoteroCore = (() => {
	const MAX_PAGE_DOIS = 500;
	const MAX_WORKS = 2000;
	const MAX_HTML = 5_000_000;
	const LOCAL_HOSTS = ['localhost', '127.0.0.1', '[::1]'];
	const ARXIV_ID = '(\\d{4}\\.\\d{4,5}|[a-z]{1,20}(?:-[a-z]{1,10})?(?:\\.[a-z]{2})?/\\d{7})';
	const PREPRINT_DOI = /^10\.(48550\/|1101\/(\d{4}\.\d{2}\.\d{2}\.)?\d+(v\d+)?$|64898\/|21203\/rs\.|31219\/osf\.io|31234\/osf\.io|26434\/chemrxiv|2139\/ssrn|20944\/preprints|36227\/techrxiv)/i;

	const str = (value) => (typeof value === 'string' ? value : '');
	const isObject = (value) => !!value && typeof value === 'object' && !Array.isArray(value);
	const list = (value) => (Array.isArray(value) ? value : []);
	// Bidi controls can make remote text read as something else.
	const BIDI = /[\u061c\u200e\u200f\u202a-\u202e\u2066-\u2069]/g;
	const plain = (value) => {
		if (typeof value === 'string') return value.replace(BIDI, '');
		if (Array.isArray(value)) return value.map(plain);
		if (!isObject(value)) return value;
		return Object.fromEntries(Object.entries(value).map(([key, inner]) => [key, plain(inner)]));
	};
	const clip = (value, max) => plain(str(value)).replace(/[\u0000-\u001f\u007f]+/g, ' ').trim().slice(0, max);
	const httpUrl = (value) => (/^https?:\/\/[^\s]+$/i.test(str(value)) && value.length <= 2000 ? value : '');

	function parseOrcidId(input) {
		const bare = str(input).trim()
			.replace(/^(https?:\/\/)?(www\.)?orcid\.org\//i, '')
			.replace(/\/$/, '')
			.replace(/[-\s]/g, '')
			.toUpperCase();
		if (!/^\d{15}[\dX]$/.test(bare)) return null;
		// ISO 7064 MOD 11-2
		let total = 0;
		for (const digit of bare.slice(0, 15)) total = (total + Number(digit)) * 2;
		const check = (12 - (total % 11)) % 11;
		if (bare[15] !== (check === 10 ? 'X' : String(check))) return null;
		return bare.match(/.{4}/g).join('-');
	}

	function parsePageUrl(input) {
		const text = str(input).trim();
		if (!text) return {};
		let url;
		try {
			url = new URL(/^[a-z][a-z0-9+.-]*:\/\//i.test(text) ? text : `https://${text}`);
		}
		catch {
			return { problem: 'url' };
		}
		if (url.username || url.password || !url.hostname) return { problem: 'url' };
		if (/(^|\.)scholar\.google\./i.test(url.hostname)) return { problem: 'scholar' };
		if (url.protocol === 'https:') return { url: url.href };
		if (url.protocol !== 'http:') return { problem: 'url' };
		return LOCAL_HOSTS.includes(url.hostname) ? { url: url.href } : { problem: 'https' };
	}

	// Remove trailing punctuation, and closing brackets that have no opening one.
	// Counts once: a page can hold thousands of candidates.
	function trimDoi(doi) {
		const counts = {};
		for (const char of doi) counts[char] = (counts[char] ?? 0) + 1;
		let end = doi.length;
		for (; end; end--) {
			const last = doi[end - 1];
			const close = ')]}>'.indexOf(last);
			if (close >= 0 && (counts['([{<'[close]] ?? 0) < counts[last]) counts[last]--;
			else if (!'.,;:!?\'"'.includes(last)) break;
		}
		return doi.slice(0, end);
	}

	function normalizeDoi(value) {
		if (typeof value !== 'string' || value.length > 400) return null;
		let doi = trimDoi(plain(value).trim()
			.replace(/^doi\s*:\s*/i, '')
			.replace(/^(https?:\/\/)?(dx\.)?doi\.org\//i, ''));
		if (/^10\.48550\/arxiv\./i.test(doi)) doi = doi.replace(/v\d+$/i, '');
		if (doi.length > 200 || !/^10\.\d{4,9}(\.\d+)*\/[^\s\u0000-\u001f\u007f]+$/.test(doi)) return null;
		return doi;
	}

	const arxivDoi = (id) => normalizeDoi(`10.48550/arXiv.${id}`);
	const isPreprintDoi = (doi) => PREPRINT_DOI.test(doi);

	function uniqueDois(dois) {
		const seen = new Map();
		for (const doi of dois) {
			if (doi && !seen.has(doi.toLowerCase())) seen.set(doi.toLowerCase(), doi);
		}
		return [...seen.values()];
	}

	// Published DOIs before preprint DOIs, otherwise in the order given.
	const rankDois = (dois) => uniqueDois(dois).sort((a, b) => isPreprintDoi(a) - isPreprintDoi(b));

	function decodeEntities(text) {
		const named = { amp: '&', lt: '<', gt: '>', quot: '"', apos: "'", nbsp: ' ' };
		return text.replace(/&(#x[0-9a-f]{1,6}|#\d{1,7}|amp|lt|gt|quot|apos|nbsp);/gi, (all, name) => {
			if (name[0] !== '#') return named[name.toLowerCase()];
			const code = name[1] === 'x' || name[1] === 'X' ? parseInt(name.slice(2), 16) : Number(name.slice(1));
			return code > 0 && code <= 0x10ffff ? String.fromCodePoint(code) : all;
		});
	}

	// Drop comments, scripts and styles in one pass; an unclosed one drops the rest.
	function stripBlocks(html) {
		const open = /<!--|<script\b|<style\b/gi;
		let out = '';
		let from = 0;
		let match;
		while ((match = open.exec(html))) {
			out += `${html.slice(from, match.index)} `;
			const closer = match[0] === '<!--' ? /-->/g : new RegExp(`</${match[0].slice(1)}`, 'gi');
			closer.lastIndex = open.lastIndex;
			if (!closer.exec(html)) return out;
			from = open.lastIndex = closer.lastIndex;
		}
		return out + html.slice(from);
	}

	function citationMetaDois(html) {
		const meta = /<meta\b/gi;
		const attribute = /\s*([^\s=<>"'/]+)(?:\s*=\s*(?:"([^"]{0,2000})"|'([^']{0,2000})'|([^\s"'<>]{1,2000})))?/y;
		const dois = [];
		for (let tags = 0; tags < 2000 && meta.exec(html); tags++) {
			const values = {};
			attribute.lastIndex = meta.lastIndex;
			for (let i = 0, found; i < 20 && (found = attribute.exec(html)); i++) {
				values[found[1].toLowerCase()] = found[2] ?? found[3] ?? found[4] ?? '';
			}
			if (str(values.name).toLowerCase() === 'citation_doi') {
				dois.push(normalizeDoi(decodeEntities(str(values.content))));
			}
		}
		return dois;
	}

	function linkDoi(raw) {
		let doi = decodeEntities(raw).split(/[\s"?#]/)[0];
		try {
			doi = decodeURIComponent(doi);
		}
		catch {
			// A stray % leaves the text as it is.
		}
		return normalizeDoi(doi);
	}

	function extractPageDois(html) {
		if (typeof html !== 'string') return [];
		const markup = stripBlocks(html.slice(0, MAX_HTML));
		const text = decodeEntities(markup.replace(/<[^<>]*>/g, ' '));
		const found = [
			...citationMetaDois(markup),
			...Array.from(markup.matchAll(/\bdoi\.org\/(10(?:\.|%2E)\d{4,9}[^\s"'<>]{1,300})/gi), (m) => linkDoi(m[1])),
			...Array.from(text.matchAll(/\bdoi\s*:\s*(10\.\d{4,9}[^\s"]{1,300})/gi), (m) => normalizeDoi(m[1])),
			...Array.from(markup.matchAll(new RegExp(`\\barxiv\\.org/(?:abs|pdf|html)/${ARXIV_ID}`, 'gi')), (m) => arxivDoi(m[1])),
			...Array.from(text.matchAll(new RegExp(`\\barxiv:\\s{0,3}${ARXIV_ID}`, 'gi')), (m) => arxivDoi(m[1])),
		];
		return uniqueDois(found).slice(0, MAX_PAGE_DOIS);
	}

	function foldName(text) {
		const plain = { 'ø': 'o', 'ł': 'l', 'đ': 'd', 'ħ': 'h', 'æ': 'ae', 'œ': 'oe', 'ß': 'ss', 'ı': 'i' };
		return str(text).normalize('NFKD').replace(/\p{M}+/gu, '').toLowerCase()
			.replace(/[øłđħæœßı]/g, (char) => plain[char])
			.replace(/[‘’ʼ′]/g, "'")
			.replace(/\p{Pd}/gu, '-')
			.replace(/\s+/g, ' ').trim();
	}

	// Editors and translators count only when nobody else is listed. Authors go by many
	// types (a chapter's are bookAuthor), so the others are ruled out by name.
	const SECONDARY = ['editor', 'seriesEditor', 'translator', 'contributor'];
	function authorsOf(creators) {
		const all = list(creators).filter(Boolean);
		const primary = all.filter((creator) => !SECONDARY.includes(creator.creatorType));
		return primary.length ? primary : all;
	}

	function familyMatches(creators, family) {
		const wanted = foldName(family);
		if (!wanted) return false;
		return authorsOf(creators).some((creator) => {
			const last = foldName(creator.lastName ?? creator.name);
			if (last === wanted) return true;
			// A single-field name holds the given names too.
			const single = creator.fieldMode === 1 || creator.name !== undefined;
			return single && last.endsWith(` ${wanted}`);
		});
	}

	const familyOf = (creator) => creator?.lastName ?? creator?.name ?? '';

	const firstAuthor = (creators) => plain(str(familyOf(authorsOf(creators)[0])));

	const named = (creators) => authorsOf(creators).filter((creator) => foldName(familyOf(creator)));

	// Umlauts are also written ae, oe and ue, and "van der Berg" as Berg.
	function similarFamily(a, b) {
		const [x, y] = [a, b].map((creator) => foldName(familyOf(creator)).replace(/([aou])e/g, '$1'));
		return x === y || x.endsWith(` ${y}`) || y.endsWith(` ${x}`);
	}

	// true or false when both sides name authors, null when one side does not or
	// the names only look alike.
	function sameAuthors(a, b) {
		const [x, y] = [named(a), named(b)];
		if (!x.length || !y.length) return null;
		if (x.some((c) => familyMatches(y, familyOf(c))) || y.some((c) => familyMatches(x, familyOf(c)))) return true;
		return x.some((c) => y.some((d) => similarFamily(c, d))) ? null : false;
	}

	// Short titles such as "Editorial" are too common to identify a paper.
	function titleKey(title) {
		const key = foldName(decodeEntities(str(title).slice(0, 2000).replace(/<[^<>]*>/g, '')))
			.replace(/[^\p{L}\p{N}]+/gu, ' ').trim();
		return key.length >= 15 ? key : '';
	}

	function splitName(full) {
		const name = str(full).trim().replace(/\s+/g, ' ');
		if (name.includes(',')) {
			const [family, given = ''] = name.split(',');
			return { given: given.trim(), family: family.trim() };
		}
		const parts = name.split(' ');
		const family = parts.pop();
		return { given: parts.join(' '), family };
	}

	function selfDois(holder) {
		const found = { published: [], preprint: [] };
		for (const id of list(holder?.['external-ids']?.['external-id'])) {
			if (id?.['external-id-relationship'] !== 'self') continue;
			const value = clip(id['external-id-value'], 400);
			let doi = null;
			if (id['external-id-type'] === 'doi') doi = normalizeDoi(value);
			else if (id['external-id-type'] === 'arxiv') {
				const match = value.match(new RegExp(`(?:^|arxiv:|/abs/)\\s*${ARXIV_ID}(v\\d+)?$`, 'i'));
				doi = match && arxivDoi(match[1]);
			}
			if (doi) found[isPreprintDoi(doi) ? 'preprint' : 'published'].push(doi);
		}
		return found;
	}

	function parseGroup(group) {
		const summaries = list(group?.['work-summary']).filter(isObject);
		if (!summaries.length) return null;
		summaries.sort((a, b) => (a.type === 'preprint') - (b.type === 'preprint')
			|| (Number(b['display-index']) || 0) - (Number(a['display-index']) || 0));

		const published = [];
		const preprints = [];
		for (const summary of summaries) {
			const dois = selfDois(summary);
			(summary.type === 'preprint' ? preprints : published).push(...dois.published);
			preprints.push(...dois.preprint);
		}
		const grouped = selfDois(group);
		published.push(...grouped.published);
		preprints.push(...grouped.preprint);

		const first = (read) => summaries.map(read).find(Boolean) || '';
		const paper = {
			dois: uniqueDois([...published, ...preprints]),
			title: first((s) => clip(s.title?.title?.value, 1000)),
			year: first((s) => (/^\d{4}$/.test(s['publication-date']?.year?.value) ? s['publication-date'].year.value : '')),
			type: clip(summaries[0].type, 50),
			url: first((s) => httpUrl(s.url?.value)),
			puts: summaries.map((s) => String(s['put-code'])).filter((put) => /^\d{1,20}$/.test(put)),
			page: false,
		};
		return paper.title || paper.dois.length ? paper : null;
	}

	// Join papers that share a DOI. A paper needs the page name check only if every part of it came from the page.
	function mergePapers(papers) {
		const merged = new Set();
		const byDoi = new Map();
		for (const paper of papers) {
			const [found, ...others] = new Set(paper.dois.map((d) => byDoi.get(d.toLowerCase())).filter(Boolean));
			const target = found ?? { ...paper };
			for (const other of found ? [...others, paper] : []) {
				absorb(target, other);
				merged.delete(other);
			}
			merged.add(target);
			for (const doi of target.dois) byDoi.set(doi.toLowerCase(), target);
		}
		return [...merged];
	}

	function absorb(target, other) {
		target.dois = rankDois([...target.dois, ...other.dois]);
		target.puts = [...new Set([...target.puts, ...other.puts])];
		target.title ||= other.title;
		target.year ||= other.year;
		target.url ||= other.url;
		target.type ||= other.type;
		target.page = target.page && other.page;
	}

	function parseWorks(json) {
		return mergePapers(list(json?.group).slice(0, MAX_WORKS).map(parseGroup).filter(Boolean));
	}

	const pagePaper = (doi) => ({ dois: [doi], title: '', year: '', type: '', url: '', puts: [], page: true });

	const preprintOnly = (dois) => dois.length > 0 && dois.every(isPreprintDoi);

	// Whether two records with the same title are one paper. Two published DOIs never are.
	function sameByTitle(a, b) {
		const known = a.year && b.year;
		if (preprintOnly(a.dois) || preprintOnly(b.dois)) return !known || Math.abs(a.year - b.year) <= 2;
		if (a.dois.length && b.dois.length) return false;
		return !known || a.year === b.year;
	}

	// Among papers about to be added, fold a preprint into its published version.
	function mergePreprints(planned) {
		const kept = [];
		const ordered = [...planned].sort((a, b) => preprintOnly(a.paper.dois) - preprintOnly(b.paper.dois));
		for (const entry of ordered) {
			const key = titleKey(entry.paper.title);
			const same = key && kept.find((k) => k.key === key && sameByTitle(k.paper, entry.paper)
				&& sameAuthors(k.paper.creators, entry.paper.creators) !== false);
			if (same) absorb(same.paper, entry.paper);
			else kept.push({ ...entry, key, paper: { ...entry.paper } });
		}
		return kept;
	}

	// rows: {itemID, key, field, value, trashed, published} for top-level regular items.
	// creators: {itemID, lastName, fieldMode, creatorType}, in author order.
	function buildIndex(rows, creators = []) {
		const entries = new Map();
		for (const row of rows) {
			let entry = entries.get(row.itemID);
			if (!entry) {
				entry = { itemID: row.itemID, key: row.key, dois: [], title: '', year: '', creators: [], trashed: !!row.trashed, published: !!row.published };
				entries.set(row.itemID, entry);
			}
			const value = String(row.value ?? '');
			if (row.field === 'DOI') entry.dois.push(normalizeDoi(value));
			else if (row.field === 'url') entry.dois.push(...extractPageDois(value));
			else if (row.field === 'title') entry.title = value;
			else if (row.field === 'date') entry.year = value.match(/^(?!0000)\d{4}/)?.[0] ?? '';
			else if (row.field === 'archiveID' || row.field === 'extra') {
				for (const line of value.split('\n')) {
					const doi = line.match(/^\s*DOI\s*:\s*(\S+)/i);
					if (doi) entry.dois.push(normalizeDoi(doi[1]));
					const arxiv = line.match(new RegExp(`^\\s*arxiv\\s*:\\s*${ARXIV_ID}`, 'i'));
					if (arxiv) entry.dois.push(arxivDoi(arxiv[1]));
				}
			}
		}

		for (const { itemID, lastName, fieldMode, creatorType } of creators) {
			entries.get(itemID)?.creators.push({ lastName, fieldMode, creatorType });
		}

		const index = { byDoi: new Map(), byTitle: new Map() };
		const add = (map, key, entry) => map.set(key, [...(map.get(key) ?? []), entry]);
		for (const entry of entries.values()) {
			entry.dois = rankDois(entry.dois);
			for (const doi of entry.dois) add(index.byDoi, doi.toLowerCase(), entry);
			const key = titleKey(entry.title);
			if (key) add(index.byTitle, key, entry);
		}
		return index;
	}

	// The names under which a paper is remembered once gotero has dealt with it.
	function keysFor(paper, entry) {
		const keys = [
			...paper.dois.map((doi) => `doi:${doi.toLowerCase()}`),
			...paper.puts.map((put) => `put:${put}`),
		];
		const title = titleKey(paper.title);
		if (title) keys.push(`title:${title}|${paper.year}`);
		if (entry) keys.push(`item:${entry.key}`);
		return keys;
	}

	function wasHandled(paper, handled) {
		// A title alone identifies a paper only when it has no DOI.
		return keysFor(paper).some((key) => Object.hasOwn(handled, key) && !(paper.dois.length && key.startsWith('title:')));
	}

	// present: already in My Publications. handled: the user has decided. trashed: never touched.
	// review: the title is in the library, but nothing shows it is the same work.
	function decide(paper, index, handled) {
		const matches = [...new Set(paper.dois.flatMap((doi) => index.byDoi.get(doi.toLowerCase()) ?? []))];
		const unproven = [];
		if (!matches.length) {
			// A title alone is not proof: the authors must overlap too.
			for (const entry of index.byTitle.get(titleKey(paper.title)) ?? []) {
				if (!sameByTitle(paper, entry)) continue;
				const shared = sameAuthors(paper.creators, entry.creators);
				if (shared) matches.push(entry);
				else if (shared === null) unproven.push(entry);
			}
		}
		const live = matches.filter((entry) => !entry.trashed);
		// Whatever is already public is the user's own.
		const published = live.find((entry) => entry.published)
			?? unproven.find((entry) => entry.published && !entry.trashed);
		if (published) return { action: 'present', entry: published };
		if (wasHandled(paper, handled) || [...live, ...unproven].some((entry) => Object.hasOwn(handled, `item:${entry.key}`))) {
			return { action: 'handled' };
		}
		if (live.length) return { action: 'mark', entry: live[0] };
		if (matches.length) return { action: 'trashed', entry: matches[0] };
		if (unproven.length) return { action: 'review', entry: unproven[0] };
		return { action: 'add' };
	}

	function readConfig({ orcid, pageURL, familyName } = {}) {
		const problems = [];
		const id = parseOrcidId(orcid);
		if (str(orcid).trim() && !id) problems.push('orcid');
		const page = parsePageUrl(pageURL);
		const family = clip(familyName, 100);
		if (page.problem) problems.push(page.problem);
		else if (page.url && !family) problems.push('family');
		const url = page.url && family ? page.url : '';
		return { config: { orcid: id ?? '', page: url, family: url ? family : '' }, problems };
	}

	// What the user confirmed, for which Zotero account. Automatic runs stop when any of it changes.
	const signature = ({ orcid, page, family }, account) =>
		JSON.stringify([orcid, page, page ? foldName(family) : '', account || '']);

	function searchQuery(given, family) {
		const phrase = (value) => clip(value, 100).replace(/[\\"]/g, '\\$&');
		if (!phrase(family)) return '';
		const parts = [['given-names', phrase(given)], ['family-name', phrase(family)]];
		return parts.filter(([, value]) => value).map(([field, value]) => `${field}:"${value}"`).join(' AND ');
	}

	function parseSearch(json) {
		return list(json?.['expanded-result']).slice(0, 10).flatMap((result) => {
			const orcid = parseOrcidId(result?.['orcid-id']);
			if (!orcid) return [];
			const name = clip(result['credit-name'], 200)
				|| clip(`${str(result['given-names'])} ${str(result['family-names'])}`, 200);
			const institutions = [...new Set(list(result['institution-name']).map((n) => clip(n, 100)).filter(Boolean))];
			return [{ orcid, name, institutions: institutions.slice(0, 3).join(', ') }];
		});
	}

	const ITEM_TYPES = {
		'journal-article': 'journalArticle',
		'conference-paper': 'conferencePaper',
		'conference-abstract': 'conferencePaper',
		'conference-poster': 'presentation',
		'lecture-speech': 'presentation',
		'book': 'book',
		'edited-book': 'book',
		'book-chapter': 'bookSection',
		'preprint': 'preprint',
		'working-paper': 'preprint',
		'report': 'report',
		'dissertation': 'thesis',
		'dissertation-thesis': 'thesis',
		'magazine-article': 'magazineArticle',
		'newspaper-article': 'newspaperArticle',
		'website': 'webpage',
		'online-resource': 'webpage',
		'data-set': 'dataset',
		'software': 'computerProgram',
		'patent': 'patent',
	};

	function itemFromOrcid(paper) {
		const item = {
			itemType: Object.hasOwn(ITEM_TYPES, paper.type) ? ITEM_TYPES[paper.type] : 'document',
			title: paper.title,
		};
		if (paper.year) item.date = paper.year;
		if (paper.url) item.url = paper.url;
		return item;
	}

	// A translator result, reduced to the fields a new item may set.
	function cleanTranslated(json, automaticTags) {
		if (!isObject(json) || ['attachment', 'note', 'annotation'].includes(json.itemType)) return null;
		const item = plain(json);
		for (const field of ['attachments', 'notes', 'seeAlso', 'id', 'itemID', 'key', 'version', 'libraryID',
			'collections', 'relations', 'deleted', 'inPublications', 'dateAdded', 'dateModified', 'path', 'accessDate']) {
			delete item[field];
		}
		item.creators = list(item.creators).filter(isObject).map((c) => ({ ...c, creatorType: c.creatorType || 'author' }));
		item.tags = (automaticTags ? list(item.tags) : [])
			.map((t) => str(typeof t === 'string' ? t : t?.tag).trim())
			.filter(Boolean)
			.map((tag) => ({ tag, type: 1 }));
		return item;
	}

	function summarize({ added, marked, failed, review }) {
		const parts = [];
		if (added + marked) parts.push(`Added ${added + marked}`);
		if (review) parts.push(`${review} not added, same title in library`);
		if (failed) parts.push(`${failed} failed`);
		return parts.join(', ') || 'Nothing new';
	}

	const isDue = (now, lastRun, interval) => !lastRun || lastRun > now || now - lastRun >= interval;

	// Run fn over items, at most limit at a time. One failure does not stop the rest.
	async function pool(items, limit, fn) {
		const results = new Array(items.length);
		let next = 0;
		const worker = async () => {
			while (next < items.length) {
				const i = next++;
				try {
					results[i] = { value: await fn(items[i]) };
				}
				catch (error) {
					results[i] = { error };
				}
			}
		};
		await Promise.all(Array.from({ length: Math.min(limit, items.length) }, worker));
		return results;
	}

	return {
		MAX_PAGE_DOIS, parseOrcidId, parsePageUrl, normalizeDoi, isPreprintDoi, extractPageDois, foldName,
		familyMatches, titleKey, splitName, parseWorks, pagePaper, mergePapers, mergePreprints, buildIndex,
		keysFor, decide, readConfig, signature, searchQuery, parseSearch, itemFromOrcid, cleanTranslated,
		summarize, isDue, pool, plain, firstAuthor, named,
	};
})();

if (typeof module !== 'undefined') module.exports = GoteroCore;
