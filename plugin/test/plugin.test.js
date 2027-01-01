// sync.js and plugin.js against a fake Zotero: library, lookups, files, prefs and dialog are in memory.
import { afterEach, describe, expect, test } from 'bun:test'
import { readFileSync } from 'node:fs'
import { join } from 'node:path'
import vm from 'node:vm'

const scripts = ['core.js', 'sync.js', 'plugin.js'].map((name) => readFileSync(join(import.meta.dir, '..', 'src', name), 'utf8'))
const ORCID = '0000-0002-1825-0097'
const PAGE = 'https://me.example/'
const PAGE_PREFS = { pageURL: PAGE, familyName: 'Lee' }

const running = []
afterEach(() => running.splice(0).forEach((env) => env.plugin.stop(false)))

// items: {id, fields: {DOI, title, date}, creators: [[lastName, creatorType]]}
function make({ prefs = {}, items = [], lookups = {}, works, page = '', fetchImpl, confirmed = false } = {}) {
  const env = { lookups, asked: [], published: [], dialogs: [], notified: [], menus: [], files: {}, answer: true, userID: 7 }
  const P = Object.fromEntries(Object.entries({ auto: false, ...prefs }).map(([k, v]) => [`extensions.gotero.${k}`, v]))
  env.setPref = (name, value) => { P[`extensions.gotero.${name}`] = value }

  class Item {
    fromJSON(json) { this.title = json.title }
    async saveTx() { env.published.push(this.title) }
  }
  const Zotero = {
    Libraries: { userLibrary: { editable: true, libraryID: 1 } },
    ItemTypes: { getID: () => 2 },
    DB: {
      queryAsync: async (sql) => sql.includes('itemCreators')
        ? items.flatMap((item) => item.creators.map(([lastName, creatorType = 'author']) => ({
          itemID: item.id, lastName, fieldMode: 0, ...(sql.includes('creatorTypes') ? { creatorType } : {}),
        })))
        : items.flatMap((item) => Object.entries(item.fields).map(([field, value]) => ({
          itemID: item.id, key: `K${item.id}`, field, value, trashed: 0, published: 0,
        }))),
    },
    Schema: { schemaUpdatePromise: Promise.resolve() },
    Prefs: { get: (name) => P[name] ?? '', registerObserver: () => 1, unregisterObserver() {} },
    Date: { strToDate: (text) => ({ year: /\d{4}/.exec(text)?.[0] }) },
    Items: { getAsync: async (id) => Object.assign(new Item(), { title: items.find((item) => item.id === id).fields.title }) },
    Item,
    Translate: {
      Search: class {
        setIdentifier({ DOI }) { this.doi = DOI }
        async getTranslators() { return [1] }
        setTranslator() {}
        async translate() {
          env.asked.push(this.doi)
          await env.onLookup?.()
          if (!env.lookups[this.doi]) throw new Error('404')
          return [structuredClone(env.lookups[this.doi])]
        }
      },
    },
    Users: { getCurrentUserID: () => env.userID },
    DataDirectory: { dir: '/data' },
    ProgressWindow: class {
      changeHeadline() {}
      addDescription(line) { env.notified.push(line) }
      show() {}
      startCloseTimer() {}
      close() {}
    },
    getMainWindow: () => ({
      openDialog: (url, name, features, io) => {
        env.dialogs.push(io)
        queueMicrotask(() => { env.onDialog?.(); io.done(env.answer) })
      },
    }),
    getMainWindows: () => [],
    PreferencePanes: { register: async () => env.onRegister?.() },
    MenuManager: { registerMenu: (menu) => env.menus.push(menu) },
    debug() {},
    logError(error) { throw error },
  }
  const context = vm.createContext({
    Zotero, URL, TextDecoder, clearTimeout, structuredClone,
    setTimeout: (fn, ms) => setTimeout(fn, env.maxWait ? Math.min(ms, env.maxWait) : ms),
    fetch: fetchImpl ?? (async (url) => new Response(url.includes('orcid') ? JSON.stringify(works) : page)),
    PathUtils: { join: (...parts) => parts.join('/') },
    IOUtils: {
      exists: async (path) => path in env.files,
      readJSON: async (path) => JSON.parse(env.files[path]),
      writeJSON: async (path, data) => { env.files[path] = JSON.stringify(data) },
    },
    Services: { wm: { getMostRecentWindow: () => null, getEnumerator: () => [] }, io: { newURI: (uri) => uri } },
    Components: {
      classes: { '@mozilla.org/addons/addon-manager-startup;1': { getService: () => ({ registerChrome: () => ({ destruct() {} }) }) } },
      interfaces: {},
    },
  })
  for (const script of scripts) vm.runInContext(script, context)
  const core = context.GoteroCore
  const session = { stopped: false, requests: new Set() }
  env.sync = context.GoteroSync(core, session)
  env.plugin = context.GoteroPlugin({ id: 'gotero', rootURI: 'root/', core, sync: env.sync, session })
  env.state = () => JSON.parse(env.files['/data/gotero.json'])
  if (confirmed) {
    const signature = core.signature(core.readConfig(prefs).config, env.userID)
    env.files['/data/gotero.json'] = JSON.stringify({ confirmed: signature })
  }
  running.push(env)
  env.start = async () => {
    await env.plugin.start()
    env.run = (options) => Zotero.Gotero.run(options)
    env.status = () => Zotero.Gotero.status()
  }
  env.zotero = Zotero
  return env
}

const work = (put, title, doi, year = '2020') => ({
  'work-summary': [{
    'put-code': put,
    type: 'journal-article',
    title: { title: { value: title } },
    'publication-date': { year: { value: year } },
    'external-ids': { 'external-id': [{ 'external-id-type': 'doi', 'external-id-value': doi, 'external-id-relationship': 'self' }] },
  }],
})
const works = (...groups) => ({ group: groups })
const by = (lastName, creatorType = 'author') => ({ firstName: 'A', lastName, creatorType })
const record = (title, creators, date = '2020') => ({ itemType: 'journalArticle', title, creators, date })
const link = (doi) => `<a href="https://doi.org/${doi}">paper</a>`

describe('who counts as an author', () => {
  test('an automatic run does not publish a chapter the user only edited', async () => {
    const env = make({
      prefs: { ...PAGE_PREFS, auto: true },
      confirmed: true,
      page: link('10.1000/chapter'),
      lookups: { '10.1000/chapter': record('A chapter by a stranger', [by('Stranger', 'bookAuthor'), by('Lee', 'editor')]) },
    })
    await env.start()
    await env.run()
    expect(env.published).toEqual([])
  })

  test('nor a library item the user only edited', async () => {
    const env = make({
      prefs: { ...PAGE_PREFS, auto: true },
      confirmed: true,
      page: link('10.1000/chapter'),
      items: [{ id: 5, fields: { DOI: '10.1000/chapter', title: 'A chapter by a stranger' }, creators: [['Stranger', 'bookAuthor'], ['Lee', 'editor']] }],
    })
    await env.start()
    await env.run()
    expect(env.published).toEqual([])
  })
})

describe('failed lookups', () => {
  const groups = works(work(1, 'First paper never shown', '10.1000/a'), work(2, 'Second paper never shown', '10.1000/b'))

  test('are listed in the first sync dialog', async () => {
    const env = make({ prefs: { orcid: ORCID }, works: groups })
    await env.start()
    await env.run({ manual: true })
    const [dialog] = env.dialogs
    expect(dialog.rows.map(({ title, note }) => [title, note])).toEqual([
      ['First paper never shown', 'gotero-lookup-failed'],
      ['Second paper never shown', 'gotero-lookup-failed'],
    ])
    expect(dialog.count).toBe(0)
    expect(env.status().confirmed).toBe(true)
  })

  test('are named when a later automatic run adds them, at most three', async () => {
    const titles = ['One', 'Two', 'Three', 'Four'].map((n) => `Paper number ${n} of mine`)
    const env = make({ prefs: { orcid: ORCID, auto: true }, works: works(...titles.map((title, i) => work(i, title, `10.1000/${i}`))) })
    await env.start()
    await env.run({ manual: true })
    titles.forEach((title, i) => { env.lookups[`10.1000/${i}`] = record(title, [by('Lee')]) })
    env.notified.length = 0
    await env.run()
    expect(env.notified).toEqual(['Added 4 papers to My Publications', ...titles.slice(0, 3)])
  })
})

describe('the confirm dialog', () => {
  test('shows the item that will be written, not the ORCID work', async () => {
    const env = make({
      prefs: { orcid: ORCID },
      works: works(work(1, 'My own paper about plasmons', '10.1000/typo'), work(2, 'The ORCID title of a kept paper', '10.1000/kept')),
      items: [{ id: 5, fields: { DOI: '10.1000/kept', title: 'The library title of a kept paper', date: '1999' }, creators: [['Lee']] }],
      lookups: { '10.1000/typo': record('An unrelated paper by a stranger', [by('Stranger')], '2011-05') },
    })
    env.answer = false
    await env.start()
    await env.run({ manual: true })
    expect(env.dialogs[0].rows.map(({ title, detail }) => [title, detail])).toEqual([
      ['An unrelated paper by a stranger', 'Stranger, 2011, 10.1000/typo'],
      ['The library title of a kept paper', 'Lee, 1999, 10.1000/kept'],
    ])
    expect(env.published).toEqual([])
  })
})

describe('settings that change during a run', () => {
  const setup = (options = {}) => make({
    prefs: { orcid: ORCID, auto: true },
    works: works(work(1, 'Paper on the wrong record', '10.1000/a')),
    lookups: { '10.1000/a': record('Paper on the wrong record', [by('Stranger')]) },
    ...options,
  })

  for (const [what, change] of [
    ['the iD is cleared', (env) => env.setPref('orcid', '')],
    ['automatic sync is turned off', (env) => env.setPref('auto', false)],
    ['the account changes', (env) => { env.userID = 8 }],
  ]) {
    test(`an automatic run writes nothing when ${what}`, async () => {
      const env = setup({ confirmed: true })
      await env.start()
      env.onLookup = () => change(env)
      await env.run()
      expect(env.asked).toEqual(['10.1000/a'])
      expect(env.published).toEqual([])
    })
  }

  test('accepting a dialog for an account that is no longer signed in adds nothing', async () => {
    const env = setup()
    await env.start()
    env.onDialog = () => { env.userID = 8 }
    await env.run({ manual: true })
    expect(env.published).toEqual([])
    expect(env.status().confirmed).toBe(false)
    expect(env.notified).toEqual(['Settings changed, nothing added'])
  })
})

describe('records without authors', () => {
  test('are not remembered as someone else\'s', async () => {
    const env = make({
      prefs: PAGE_PREFS,
      page: link('10.1000/early'),
      lookups: { '10.1000/early': record('My own early record', []) },
    })
    await env.start()
    await env.run({ manual: true })
    expect(env.state().rejected).toEqual({})
    env.lookups['10.1000/early'] = record('My own early record', [by('Lee')])
    await env.run({ manual: true })
    expect(env.published).toEqual(['My own early record'])
  })

  test('nor is a library item without them', async () => {
    const env = make({
      prefs: PAGE_PREFS,
      page: link('10.1000/early'),
      items: [{ id: 5, fields: { DOI: '10.1000/early', title: 'My own early record' }, creators: [] }],
    })
    await env.start()
    await env.run({ manual: true })
    expect(env.state().rejected).toEqual({})
    expect(env.published).toEqual([])
  })
})

describe('redirects', () => {
  test('are not followed, and the message asks for the final address', async () => {
    const hits = []
    const server = Bun.serve({
      hostname: '127.0.0.1',
      port: 0,
      fetch(request) {
        const { pathname } = new URL(request.url)
        hits.push(pathname)
        return pathname === '/start' ? Response.redirect(`http://127.0.0.1:${server.port}/internal`, 302) : new Response(link('10.1000/x'))
      },
    })
    try {
      const env = make({ prefs: { pageURL: `http://127.0.0.1:${server.port}/start`, familyName: 'Lee' }, fetchImpl: fetch })
      await env.start()
      await env.run({ manual: true })
      expect(hits).toEqual(['/start'])
      expect(env.asked).toEqual([])
      expect(env.notified).toEqual(['Page redirects, use the final address'])
    }
    finally {
      server.stop(true)
    }
  })

  test('are recognised in the shape a browser gives them', async () => {
    let asked
    const env = make({
      prefs: PAGE_PREFS,
      fetchImpl: async (url, init) => {
        asked = init.redirect
        return { type: 'opaqueredirect', status: 0, body: null, url }
      },
    })
    await env.start()
    await env.run({ manual: true })
    expect(asked).toBe('manual')
    expect(env.notified).toEqual(['Page redirects, use the final address'])
  })
})

describe('giving up', () => {
  test('a body whose headers arrive after the timeout is cancelled', async () => {
    let reads = 0
    let cancelled = false
    const reader = {
      read: async () => (++reads > 40 ? { done: true } : { done: false, value: new Uint8Array(1000) }),
      cancel: async () => { cancelled = true },
    }
    const env = make({
      prefs: PAGE_PREFS,
      fetchImpl: async (url) => {
        await Bun.sleep(60)
        return { status: 200, url, body: { getReader: () => reader } }
      },
    })
    env.maxWait = 10
    const planned = await env.sync.plan({ orcid: '', page: PAGE, family: 'Lee' }, { handled: {}, rejected: {}, reported: {} })
    await Bun.sleep(100)
    expect(planned.errors).toHaveLength(1)
    expect(cancelled).toBe(true)
    expect(reads).toBe(0)
  })

  test('stopping while the state loads leaves nothing behind', async () => {
    const env = make()
    const starting = env.plugin.start()
    env.plugin.stop(false)
    await starting
    expect(env.zotero.Gotero).toBeUndefined()
    expect(env.menus).toEqual([])
  })

  test('stopping while the pane registers adds no menu', async () => {
    const env = make()
    env.onRegister = () => env.plugin.stop(false)
    await env.plugin.start()
    expect(env.menus).toEqual([])
  })
})

describe('a DOI that never resolves', () => {
  const setup = () => make({ prefs: { ...PAGE_PREFS, auto: true }, confirmed: true, page: link('10.1000/dead') })

  test('is skipped by automatic runs after three failures; Sync now still tries', async () => {
    const env = setup()
    await env.start()
    for (let i = 0; i < 5; i++) await env.run()
    expect(env.asked).toHaveLength(3)
    await env.run({ manual: true })
    expect(env.asked).toHaveLength(4)
  })

  test('is forgotten as a failure once it resolves', async () => {
    const env = setup()
    await env.start()
    for (let i = 0; i < 3; i++) await env.run()
    env.lookups['10.1000/dead'] = record('It works after all', [by('Lee')])
    await env.run({ manual: true })
    expect(env.published).toEqual(['It works after all'])
    expect(env.state().failures).toEqual({})
  })
})
