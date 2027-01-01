/* global Services, GoteroCore, GoteroSync, GoteroPlugin, APP_SHUTDOWN */
var plugin;

function install() {}

function uninstall() {}

async function startup({ id, rootURI }) {
	for (const file of ['core.js', 'sync.js', 'plugin.js']) {
		Services.scriptloader.loadSubScriptWithOptions(rootURI + file, {
			target: globalThis,
			ignoreCache: true,
			// Plugins load from jar:file: URIs.
			allowUnsafeURL: true,
		});
	}
	const session = { stopped: false, requests: new Set() };
	plugin = GoteroPlugin({ id, rootURI, core: GoteroCore, sync: GoteroSync(GoteroCore, session), session });
	await plugin.start();
}

function shutdown(data, reason) {
	plugin?.stop(reason === APP_SHUTDOWN);
	plugin = null;
}

function onMainWindowLoad({ window }) {
	plugin?.addToWindow(window);
}

function onMainWindowUnload({ window }) {
	plugin?.removeFromWindow(window);
}
