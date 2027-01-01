/* global document, window, Zotero, Zotero_Preferences */
var GoteroPane = {
	searches: 0,

	element: (name) => document.getElementById(`gotero-${name}`),

	init() {
		const $ = this.element;
		$('find-button').addEventListener('command', () => this.openFind());
		$('search').addEventListener('command', () => this.search());
		for (const input of [$('given-input'), $('surname-input')]) {
			input.addEventListener('keydown', (event) => {
				if (event.key !== 'Enter') return;
				event.preventDefault();
				this.search();
			});
		}
		$('matches').addEventListener('select', () => {
			$('use').disabled = !$('matches').selectedItem;
		});
		$('matches').addEventListener('dblclick', () => this.use());
		$('use').addEventListener('command', () => this.use());
		$('cancel').addEventListener('command', () => {
			$('find').hidden = true;
		});
		$('sync').addEventListener('command', () => Zotero.Gotero.run({ manual: true, window }));
		this.unsubscribe = Zotero.Gotero.onChange(() => this.refresh());
		this.refresh();
	},

	// A write below can let a finishing sync run, and refresh, halfway through. Repeat until it matches.
	refresh() {
		let shown;
		do {
			shown = Zotero.Gotero?.status();
			if (!shown) return;
			this.show(shown);
		} while (shown.running !== Zotero.Gotero?.status().running);
	},

	show(status) {
		const $ = this.element;
		$('problem').value = status.problems.join(', ');
		$('auto').disabled = !status.confirmed;
		$('interval').disabled = !status.confirmed;
		$('sync').disabled = status.running;
		$('last').value = status.running ? 'Syncing'
			: status.last ? `${new Date(status.last.time).toLocaleString()}: ${status.last.text}` : '';
	},

	openFind() {
		const $ = this.element;
		$('find').hidden = false;
		if (!$('given-input').value && !$('surname-input').value) {
			const { given, family } = Zotero.Gotero.accountName();
			$('given-input').value = given;
			$('surname-input').value = family;
		}
		$('given-input').focus();
	},

	async search() {
		const $ = this.element;
		const matches = $('matches');
		const current = ++this.searches;
		matches.hidden = true;
		matches.replaceChildren();
		$('use').disabled = true;
		const family = $('surname-input').value.trim();
		$('find-status').value = family ? 'Searching' : 'Family name required';
		if (!family) return;
		let found;
		try {
			found = await Zotero.Gotero.searchOrcid($('given-input').value, family);
		}
		catch (e) {
			Zotero.debug(`gotero: ORCID search: ${e}`);
			if (current === this.searches) $('find-status').value = 'Search failed';
			return;
		}
		if (current !== this.searches) return;
		$('find-status').value = found.length ? '' : 'No matches';
		for (const match of found) {
			const item = document.createXULElement('richlistitem');
			item.value = match.orcid;
			for (const [text, detail] of [[match.name], [match.orcid, true], [match.institutions, true]]) {
				if (!text) continue;
				const line = document.createXULElement('label');
				line.textContent = text;
				if (detail) line.className = 'gotero-detail';
				item.append(line);
			}
			matches.append(item);
		}
		matches.hidden = !found.length;
		// The user picks, even when there is only one match.
		matches.selectedIndex = -1;
	},

	use() {
		const $ = this.element;
		const orcid = $('matches').selectedItem?.value;
		if (!orcid) return;
		Zotero.Prefs.set('extensions.gotero.orcid', orcid, true);
		$('find').hidden = true;
	},

	// Sync with no source set opens the pane with this pending action.
	consume() {
		if (Zotero_Preferences.consumePendingAction() === 'gotero-find') this.openFind();
	},
};

// Events arrive from the preferences window. Inline handlers are avoided on purpose.
document.addEventListener('load', (event) => {
	if (event.target.id === 'gotero-pane') GoteroPane.init();
}, true);
document.addEventListener('showing', (event) => {
	if (event.target.id === 'gotero-pane') GoteroPane.consume();
}, true);
document.addEventListener('action', (event) => {
	if (event.target.querySelector?.('#gotero-pane')) GoteroPane.consume();
}, true);
document.addEventListener('unload', (event) => {
	if (event.target.id === 'gotero-pane') GoteroPane.unsubscribe?.();
}, true);
