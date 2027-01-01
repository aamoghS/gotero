// Lifecycle and UI: settings pane, Tools menu, first-sync dialog, timer, notifications.
var GoteroPlugin = ({ id, rootURI, core, sync, session }) => {
	const PANE_ID = 'gotero-prefpane';
	const CONFIRM_TYPE = 'gotero:confirm';
	const PROBLEMS = {
		orcid: 'Invalid ORCID iD',
		scholar: 'Google Scholar is not supported',
		https: 'Use an https address',
		url: 'Invalid page address',
		family: 'Family name required',
	};
	const listeners = new Set();
	const popups = new Set();
	let chrome;
	let timer;
	let observers = [];
	let running = null;

	const pref = (name) => Zotero.Prefs.get(`extensions.gotero.${name}`, true);

	const statePath = () => PathUtils.join(Zotero.DataDirectory.dir, 'gotero.json');
	const fresh = () => ({ version: 1, confirmed: '', handled: {}, rejected: {}, reported: {}, failures: {}, lastRun: 0, lastResult: null });
	// What gotero has done in this library. Kept next to the database, written atomically.
	const store = {
		data: fresh(),
		async load() {
			const path = statePath();
			if (!await IOUtils.exists(path)) return;
			try {
				this.data = { ...fresh(), ...await IOUtils.readJSON(path) };
			}
			catch (e) {
				// Start over unconfirmed, so nothing is added without asking.
				Zotero.logError(e);
				await IOUtils.move(path, `${path}.bad`);
			}
		},
		save() {
			const path = statePath();
			return IOUtils.writeJSON(path, this.data, { tmpPath: `${path}.tmp` });
		},
	};

	const readConfig = () => core.readConfig({
		orcid: pref('orcid'), pageURL: pref('pageURL'), familyName: pref('familyName'),
	});

	const signature = (config) => core.signature(config, Zotero.Users.getCurrentUserID());

	const interval = () => 1000 * (pref('intervalSeconds') > 0
		? pref('intervalSeconds')
		: 3600 * Math.max(1, pref('intervalHours') || 24));

	function changed() {
		for (const listener of listeners) {
			try {
				listener();
			}
			catch (e) {
				Zotero.logError(e);
			}
		}
	}

	function notify(...lines) {
		const popup = new Zotero.ProgressWindow({ closeOnClick: true });
		popup.changeHeadline('gotero');
		// ProgressWindow turns <a> markup into links, and titles are remote text.
		for (const line of lines) popup.addDescription(core.plain(line).replaceAll('<', '\u2039'));
		popup.show();
		popup.startCloseTimer(8000);
		popups.add(popup);
	}

	async function finish(text) {
		store.data.lastResult = { time: Date.now(), text };
		await store.save();
	}

	function openFind() {
		Zotero.Utilities.Internal.openPreferences(PANE_ID, { action: 'gotero-find' });
	}

	// Resolves true when the user chooses to add what is listed.
	function confirm(planned, config, parent) {
		// Rows show what would become public: the item to create or the library item,
		// which can differ from what the source called it.
		const row = (title, year, creators, doi, note) => ({
			title: core.plain(title || doi || ''),
			// A paper without a title is already shown by its DOI.
			detail: [core.firstAuthor(creators), year, title && doi].filter(Boolean).join(', '),
			note,
		});
		const owned = ({ paper, entry }, note) => row(entry.title || paper.title, entry.year, entry.creators, entry.dois[0] ?? paper.dois[0], note);
		return new Promise((resolve) => {
			const io = {
				rows: [
					...planned.add.map(({ paper, item }) =>
						row(item.title || paper.title, Zotero.Date.strToDate(item.date ?? '').year, item.creators, paper.dois[0], '')),
					...planned.mark.map((found) => owned(found, 'gotero-in-library')),
					...planned.review.map((found) => owned(found, 'gotero-review')),
					...planned.failed.map((paper) => row(paper.title, paper.year, [], paper.dois[0], 'gotero-lookup-failed')),
				],
				count: planned.add.length + planned.mark.length,
				sources: [config.orcid && `ORCID ${config.orcid}`, config.page].filter(Boolean).join(', '),
				failed: planned.failed.length,
				errors: planned.errors,
				done: resolve,
			};
			(parent && !parent.closed ? parent : Zotero.getMainWindow()).openDialog(
				'chrome://gotero/content/confirm.xhtml', '', 'chrome,dialog,centerscreen,resizable,dependent', io);
		});
	}

	async function runOnce(manual, parent) {
		await Zotero.Schema.schemaUpdatePromise;
		const { config, problems } = readConfig();
		const said = problems.map((p) => PROBLEMS[p]);
		const sources = [config.orcid, config.page].filter(Boolean).length;
		if (!sources) {
			if (!manual) return;
			if (!problems.length) return openFind();
			await finish(said.join(', '));
			return notify(said.join(', '));
		}
		const wanted = signature(config);
		const confirmed = store.data.confirmed === wanted;
		// Automatic runs only repeat what the user has already seen and accepted.
		if (!manual) {
			if (!confirmed) return;
			store.data.lastRun = Date.now();
			await store.save();
		}

		const planned = await sync.plan(config, store.data, { manual });
		if (planned.errors.length === sources) {
			await finish(planned.errors.join(', '));
			return manual && notify(planned.errors.join(', '));
		}
		if (!confirmed && !await confirm(planned, config, parent)) return;
		// Lookups take minutes and the dialog can stay open: the settings or account may have changed.
		if (signature(readConfig().config) !== wanted || (!manual && !pref('auto'))) {
			return manual && notify('Settings changed, nothing added');
		}

		const counts = await sync.apply(planned, config, store);
		// A source that failed was never shown, so it has not been accepted.
		if (!planned.errors.length) store.data.confirmed = wanted;
		store.data.lastRun = Date.now();
		const text = [core.summarize(counts), ...planned.errors, ...said].join(', ');
		await finish(text);
		const total = counts.added + counts.marked;
		const unproven = manual ? planned.review.map(({ paper }) => paper.title) : counts.fresh;
		const lines = [
			...(total ? [`Added ${total} ${total === 1 ? 'paper' : 'papers'} to My Publications`] : []),
			...counts.titles.slice(0, 3),
			...unproven.slice(0, 3).map((title) => `Not added, same title in library: ${title}`),
		];
		if (lines.length) notify(...lines);
		else if (manual) notify(text);
	}

	function run({ manual = false, window: parent } = {}) {
		if (running) {
			Services.wm.getMostRecentWindow(CONFIRM_TYPE)?.focus();
			return running;
		}
		running = runOnce(manual, parent)
			.catch(async (e) => {
				if (session.stopped) return;
				Zotero.debug(`gotero: ${e}\n${e.stack}`);
				await finish(e.message);
				if (manual) notify(e.message);
			})
			.finally(() => {
				running = null;
				changed();
			});
		changed();
		return running;
	}

	function schedule() {
		timer = setTimeout(() => {
			if (pref('auto') && !running && api.status().confirmed
				&& core.isDue(Date.now(), store.data.lastRun, interval())) run();
			schedule();
		}, Math.min(interval(), 60000));
	}

	// What the settings pane uses.
	const api = {
		run,
		searchOrcid: sync.searchOrcid,
		accountName() {
			const signedIn = Zotero.Sync.Runner.enabled;
			const { given, family } = core.splitName(
				signedIn ? Zotero.Users.getCurrentName() || Zotero.Users.getCurrentUsername() : '');
			// ORCID records often hold only the first given name, and the search matches the phrase.
			return { given: given.split(' ')[0], family };
		},
		status() {
			const { config, problems } = readConfig();
			return {
				problems: problems.map((p) => PROBLEMS[p]),
				confirmed: !!(config.orcid || config.page) && store.data.confirmed === signature(config),
				running: !!running,
				last: store.data.lastResult,
			};
		},
		onChange(listener) {
			listeners.add(listener);
			return () => listeners.delete(listener);
		},
	};

	function addToWindow(window) {
		window.MozXULElement.insertFTLIfNeeded('gotero.ftl');
	}

	function removeFromWindow(window) {
		window.document.querySelector('[href="gotero.ftl"]')?.remove();
	}

	async function start() {
		const startup = Components.classes['@mozilla.org/addons/addon-manager-startup;1']
			.getService(Components.interfaces.amIAddonManagerStartup);
		chrome = startup.registerChrome(Services.io.newURI(`${rootURI}manifest.json`), [['content', 'gotero', 'content/']]);
		await store.load();
		if (session.stopped) return;
		Zotero.Gotero = api;
		// The pane reads status() from these prefs, so follow the prefs rather than its inputs.
		observers = ['orcid', 'pageURL', 'familyName']
			.map((name) => Zotero.Prefs.registerObserver(`extensions.gotero.${name}`, changed, true));
		await Zotero.PreferencePanes.register({
			pluginID: id,
			id: PANE_ID,
			label: 'gotero',
			image: `${rootURI}icon.svg`,
			src: `${rootURI}preferences.xhtml`,
			scripts: [`${rootURI}preferences.js`],
			stylesheets: [`${rootURI}preferences.css`],
		});
		if (session.stopped) return;
		Zotero.MenuManager.registerMenu({
			menuID: 'gotero-sync',
			pluginID: id,
			target: 'main/menubar/tools',
			menus: [{
				menuType: 'menuitem',
				l10nID: 'gotero-menu',
				onCommand: (event) => run({ manual: true, window: event.target.ownerDocument.defaultView }),
			}],
		});
		Zotero.getMainWindows().forEach(addToWindow);
		schedule();
	}

	// Zotero removes the menu item and the pane itself when a plugin shuts down.
	function stop(quitting) {
		session.stopped = true;
		clearTimeout(timer);
		for (const cancel of session.requests) cancel();
		session.requests.clear();
		if (quitting) return;
		for (const observer of observers) Zotero.Prefs.unregisterObserver(observer);
		for (const dialog of Services.wm.getEnumerator(CONFIRM_TYPE)) dialog.close();
		for (const popup of popups) popup.close();
		popups.clear();
		listeners.clear();
		Zotero.getMainWindows().forEach(removeFromWindow);
		chrome?.destruct();
		delete Zotero.Gotero;
	}

	return { start, stop, addToWindow, removeFromWindow };
};
