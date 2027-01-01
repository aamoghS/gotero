/* global window, document */
(() => {
	const io = window.arguments[0].wrappedJSObject ?? window.arguments[0];
	let accepted = false;

	const line = (text, className) => {
		const element = document.createXULElement('description');
		element.textContent = text;
		if (className) element.className = className;
		return element;
	};

	document.addEventListener('dialogaccept', () => {
		accepted = true;
	});
	window.addEventListener('unload', () => io.done(accepted));
	window.addEventListener('load', async () => {
		const list = document.getElementById('gotero-list');
		const inLibrary = await document.l10n.formatValue('gotero-in-library');
		for (const row of io.rows) {
			const item = document.createXULElement('richlistitem');
			const detail = [row.detail, row.inLibrary && inLibrary].filter(Boolean).join(', ');
			item.append(line(row.title), line(detail, 'gotero-detail'));
			list.append(item);
		}
		list.hidden = !io.rows.length;
		document.l10n.setAttributes(document.getElementById('gotero-title'), 'gotero-confirm-title', { count: io.rows.length });
		const notes = io.errors.map((name) => `${name} failed`);
		if (io.failed) notes.unshift(await document.l10n.formatValue('gotero-failed', { count: io.failed }));
		document.getElementById('gotero-note').textContent = notes.join(', ');
		document.getElementById('gotero-confirm').getButton('accept').label = io.rows.length ? 'Add' : 'OK';
		await document.l10n.translateFragment(document.documentElement);
		window.sizeToContent();
	}, { once: true });
})();
