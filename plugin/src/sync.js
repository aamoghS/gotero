// The Zotero side of a sync: sources, library, identifier lookup, writes, state.
// plan() only reads. apply() re-checks every paper against the library before it writes.
var GoteroSync = (core, session) => {
	const ORCID_API = 'https://pub.orcid.org/v3.0';
	const FIELDS = ['DOI', 'extra', 'title', 'date', 'url', 'archiveID'];
	// Automatic runs stop looking up a DOI that has failed this often.
	const MAX_FAILURES = 3;

	class Stopped extends Error {}

	function checkStopped() {
		if (session.stopped) throw new Stopped();
	}

	// GET with a size cap and a timeout, without cookies. The body is counted as it is decompressed,
	// so a small compressed response cannot grow past the cap.
	async function fetchText(url, { maxBytes, accept }) {
		checkStopped();
		const fail = (why) => new Error(`${why}: ${new URL(url).host}`);
		let reader;
		let over = false;
		const cancel = () => {
			over = true;
			reader?.cancel().catch(() => {});
		};
		const read = async () => {
			// A hop may be plain http or a private address, so no redirect is followed.
			const response = await fetch(url, { headers: { Accept: accept }, credentials: 'omit', cache: 'no-store', redirect: 'manual' });
			reader = response.body?.getReader();
			// Headers can arrive after the timeout or shutdown has given up on them.
			if (over) {
				cancel();
				throw fail('Timed out');
			}
			checkStopped();
			if (response.type === 'opaqueredirect' || (response.status >= 300 && response.status < 400)) {
				throw Object.assign(fail('Redirect'), { redirect: true });
			}
			if (response.status !== 200) throw fail(`HTTP ${response.status}`);
			const decoder = new TextDecoder();
			const parts = [];
			for (let size = 0; ;) {
				const { done, value } = await reader.read();
				checkStopped();
				if (done) return parts.join('') + decoder.decode();
				size += value.byteLength;
				if (size > maxBytes) throw fail('Too large');
				parts.push(decoder.decode(value, { stream: true }));
			}
		};
		session.requests.add(cancel);
		try {
			return await timeLimit(read(), 30000);
		}
		finally {
			session.requests.delete(cancel);
			cancel();
		}
	}

	async function searchOrcid(given, family) {
		const query = core.searchQuery(given, family);
		if (!query) return [];
		const text = await fetchText(`${ORCID_API}/expanded-search/?q=${encodeURIComponent(query)}&rows=10`,
			{ maxBytes: 1_000_000, accept: 'application/json' });
		return core.parseSearch(JSON.parse(text));
	}

	// Read both sources. A source that fails leaves a message in errors and does not stop the other.
	async function gather(config) {
		const papers = [];
		const errors = [];
		const read = async (name, load) => {
			try {
				papers.push(...await load());
			}
			catch (e) {
				checkStopped();
				Zotero.debug(`gotero: ${name}: ${e}`);
				errors.push(e.redirect ? `${name} redirects, use the final address` : `${name} failed`);
			}
		};
		if (config.orcid) {
			await read('ORCID', async () => core.parseWorks(JSON.parse(await fetchText(
				`${ORCID_API}/${config.orcid}/works`, { maxBytes: 20_000_000, accept: 'application/json' }))));
		}
		if (config.page) {
			await read('Page', async () => core.extractPageDois(await fetchText(
				config.page, { maxBytes: 5_000_000, accept: 'text/html' })).map(core.pagePaper));
		}
		return { papers: core.mergePapers(papers), errors };
	}

	function userLibrary() {
		const library = Zotero.Libraries.userLibrary;
		if (!library.editable) throw new Error('Library is read-only');
		return library;
	}

	async function libraryIndex() {
		const skipped = ['attachment', 'note', 'annotation'].map((type) => Zotero.ItemTypes.getID(type)).filter(Boolean);
		const rows = await Zotero.DB.queryAsync(
			`SELECT I.itemID AS itemID, I.key AS key, F.fieldName AS field, V.value AS value,
				DI.itemID IS NOT NULL AS trashed, PI.itemID IS NOT NULL AS published
			FROM items I
			JOIN itemData D ON D.itemID = I.itemID
			JOIN itemDataValues V ON V.valueID = D.valueID
			JOIN fieldsCombined F ON F.fieldID = D.fieldID
			LEFT JOIN deletedItems DI ON DI.itemID = I.itemID
			LEFT JOIN publicationsItems PI ON PI.itemID = I.itemID
			WHERE I.libraryID = ? AND I.itemTypeID NOT IN (${skipped.join(',')})
				AND F.fieldName IN (${FIELDS.map(() => '?').join(',')})`,
			[userLibrary().libraryID, ...FIELDS]);
		const creators = await Zotero.DB.queryAsync(
			`SELECT IC.itemID AS itemID, C.lastName AS lastName, C.fieldMode AS fieldMode, CT.creatorType AS creatorType
				FROM itemCreators IC
				JOIN creators C ON C.creatorID = IC.creatorID
				JOIN creatorTypes CT ON CT.creatorTypeID = IC.creatorTypeID
				JOIN items I ON I.itemID = IC.itemID
				WHERE I.libraryID = ?
				ORDER BY IC.itemID, IC.orderIndex`,
			[userLibrary().libraryID]);
		return core.buildIndex(
			rows.map((r) => ({
				itemID: r.itemID, key: r.key, field: r.field, value: r.value, trashed: r.trashed, published: r.published,
			})),
			creators.map((r) => ({ itemID: r.itemID, lastName: r.lastName, fieldMode: r.fieldMode, creatorType: r.creatorType })));
	}

	function timeLimit(promise, ms) {
		let timer;
		return Promise.race([
			promise,
			new Promise((_, reject) => {
				timer = setTimeout(() => reject(new Error('Timed out')), ms);
			}),
		]).finally(() => clearTimeout(timer));
	}

	// Zotero's own identifier lookup. libraryID false means nothing is saved.
	async function lookup(doi) {
		const translate = new Zotero.Translate.Search();
		translate.setIdentifier({ DOI: doi });
		const translators = await translate.getTranslators();
		if (!translators.length) throw new Error('No translator');
		translate.setTranslator(translators);
		const items = await timeLimit(translate.translate({ libraryID: false, saveAttachments: false }), 60000);
		return items[0] ?? null;
	}

	// The item to create for a paper, trying its published DOI first.
	async function metadata(paper) {
		if (!paper.dois.length) return core.itemFromOrcid(paper);
		let failure;
		for (const doi of paper.dois) {
			checkStopped();
			try {
				const item = core.cleanTranslated(await lookup(doi), Zotero.Prefs.get('automaticTags'));
				if (item) {
					// A new item must carry the DOI it was found by.
					if (!item.DOI && !item.extra?.includes(doi)) item.extra = `DOI: ${doi}\n${item.extra ?? ''}`.trim();
					return item;
				}
			}
			catch (e) {
				failure = e;
			}
		}
		throw failure ?? new Error('Not found');
	}

	async function plan(config, data, { manual = false } = {}) {
		await Zotero.Schema.schemaUpdatePromise;
		userLibrary();
		const { papers, errors } = await gather(config);
		checkStopped();
		const index = await libraryIndex();
		const result = { add: [], mark: [], review: [], seen: [], rejected: [], failed: [], failures: { ...data.failures }, errors };
		const family = core.foldName(config.family);
		const dead = (doi) => result.failures[doi.toLowerCase()] >= MAX_FAILURES;
		// A record without authors proves nothing, so only one with authors is remembered as a stranger's.
		const reject = (paper, creators) => {
			if (core.named(creators).length) result.rejected.push(...paper.dois);
		};

		// Sorts one paper into the result. Returns false when it still needs to be added.
		const sort = (paper, item) => {
			const { action, entry } = core.decide(paper, index, data.handled);
			// Only the lookup can say who wrote a paper that has a DOI.
			if (action === 'add' || (action === 'review' && !item && paper.dois.length)) return false;
			if (action === 'review') result.review.push({ paper: { ...paper, title: paper.title || entry.title }, entry });
			else if (action !== 'mark') result.seen.push({ paper, entry });
			else if (paper.page && !core.familyMatches(entry.creators, config.family)) reject(paper, entry.creators);
			else if (!result.mark.some((m) => m.entry.itemID === entry.itemID)) {
				result.mark.push({ paper: { ...paper, title: paper.title || item?.title || entry.title }, entry });
			}
			return true;
		};

		const unknown = [];
		for (const paper of papers) {
			if (sort(paper)) continue;
			// Found on the page before and by someone else: do not look it up again.
			if (paper.page && paper.dois.every((doi) => data.rejected[doi.toLowerCase()] === family)) continue;
			if (!manual && paper.dois.length && paper.dois.every(dead)) continue;
			unknown.push(paper);
		}

		const looked = await core.pool(unknown, 3, metadata);
		checkStopped();
		const planned = [];
		for (const [i, { value: item, error }] of looked.entries()) {
			const paper = unknown[i];
			for (const doi of paper.dois.map((d) => d.toLowerCase())) {
				if (error) result.failures[doi] = (result.failures[doi] ?? 0) + 1;
				else delete result.failures[doi];
			}
			if (error) {
				Zotero.debug(`gotero: ${paper.dois[0] ?? paper.title}: ${error}`);
				result.failed.push(paper);
				continue;
			}
			if (paper.page && !core.familyMatches(item.creators, config.family)) {
				reject(paper, item.creators);
				continue;
			}
			// The title is now known, so a copy without a DOI can be found.
			const known = {
				...paper,
				title: paper.title || item.title || '',
				year: paper.year || String(Zotero.Date.strToDate(item.date ?? '').year ?? ''),
				creators: item.creators ?? [],
			};
			if (sort(known, item)) continue;
			planned.push({ paper: known, item });
		}
		result.add = core.mergePreprints(planned);
		return result;
	}

	function remember(data, paper, entry) {
		for (const key of core.keysFor(paper, entry)) data.handled[key] = 1;
	}

	async function mark(itemID) {
		const item = await Zotero.Items.getAsync(itemID);
		item.inPublications = true;
		await item.saveTx({ skipSelect: true });
	}

	async function create(json, libraryID) {
		const item = new Zotero.Item(Zotero.ItemTypes.getID(json.itemType) ? json.itemType : 'document');
		item.libraryID = libraryID;
		item.fromJSON({ ...json, itemType: item.itemType });
		item.inPublications = true;
		await item.saveTx({ skipSelect: true });
		return item;
	}

	// Write a plan. One failure does not stop the rest, and state is saved after each write.
	async function apply(planned, config, store) {
		checkStopped();
		const { libraryID } = userLibrary();
		const index = await libraryIndex();
		const counts = { added: 0, marked: 0, failed: planned.failed.length, review: 0, fresh: [], titles: [] };
		const review = [...planned.review];
		const family = core.foldName(config.family);
		for (const doi of planned.rejected) store.data.rejected[doi.toLowerCase()] = family;
		store.data.failures = planned.failures;
		for (const { paper, entry } of planned.seen) remember(store.data, paper, entry);

		for (const { paper, item: json } of [...planned.mark, ...planned.add]) {
			checkStopped();
			userLibrary();
			try {
				const { action, entry } = core.decide(paper, index, store.data.handled);
				if (action === 'mark') {
					await mark(entry.itemID);
					counts.marked++;
					counts.titles.push(entry.title || paper.title || paper.dois[0]);
					remember(store.data, paper, entry);
				}
				else if (action === 'review') review.push({ paper, entry });
				else if (action !== 'add') remember(store.data, paper, entry);
				else if (json) {
					const item = await create(json, libraryID);
					counts.added++;
					counts.titles.push(json.title || paper.title || paper.dois[0]);
					remember(store.data, paper, item);
				}
				await store.save();
			}
			catch (e) {
				Zotero.logError(e);
				counts.failed++;
			}
		}
		// Automatic runs mention each of these once.
		counts.review = review.length;
		for (const { paper } of review) {
			const [key] = core.keysFor(paper);
			if (!store.data.reported[key]) counts.fresh.push(paper.title);
			store.data.reported[key] = 1;
		}
		await store.save();
		return counts;
	}

	return { Stopped, searchOrcid, plan, apply };
};
