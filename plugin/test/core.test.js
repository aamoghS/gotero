import { describe, expect, test } from 'bun:test'
import core from '../src/core.js'

const DOI = '10.1109/TPS.1987.4316723'

describe('parseOrcidId', () => {
  test('accepts a valid iD with or without URL and hyphens', () => {
    for (const input of [
      '0000-0002-1825-0097',
      ' https://orcid.org/0000-0002-1825-0097 ',
      'orcid.org/0000-0002-1825-0097/',
      '0000000218250097',
    ]) {
      expect(core.parseOrcidId(input)).toBe('0000-0002-1825-0097')
    }
  })

  test('accepts an X check digit in either case', () => {
    expect(core.parseOrcidId('0000-0002-1694-233x')).toBe('0000-0002-1694-233X')
  })

  test('rejects a wrong check digit and odd input', () => {
    for (const input of [
      '0000-0002-1825-0098',
      '0000-0002-1825-009',
      '0000-0002-1825-00977',
      'https://evil.example/0000-0002-1825-0097',
      '0000-0002-1825-0097/../x',
      '',
      null,
      undefined,
      42,
    ]) {
      expect(core.parseOrcidId(input)).toBeNull()
    }
  })
})

describe('parsePageUrl', () => {
  test('keeps https, adds it when the scheme is missing', () => {
    expect(core.parsePageUrl('https://example.edu/~me/')).toEqual({ url: 'https://example.edu/~me/' })
    expect(core.parsePageUrl('example.edu/pubs')).toEqual({ url: 'https://example.edu/pubs' })
    expect(core.parsePageUrl('localhost:8000/p').problem).toBeUndefined()
  })

  test('allows http only for localhost', () => {
    expect(core.parsePageUrl('http://localhost:8000/p.html').url).toBe('http://localhost:8000/p.html')
    expect(core.parsePageUrl('http://127.0.0.1:8000/').url).toBe('http://127.0.0.1:8000/')
    expect(core.parsePageUrl('http://example.edu/')).toEqual({ problem: 'https' })
    expect(core.parsePageUrl('http://localhost.evil.example/')).toEqual({ problem: 'https' })
  })

  test('names Google Scholar', () => {
    expect(core.parsePageUrl('https://scholar.google.com/citations?user=abc')).toEqual({ problem: 'scholar' })
    expect(core.parsePageUrl('scholar.google.co.uk/citations?user=abc')).toEqual({ problem: 'scholar' })
  })

  test('rejects other schemes, credentials and garbage', () => {
    for (const input of ['javascript:alert(1)', 'file:///c:/x', 'data:text/html,x', 'https://u:p@example.edu/', 'http://', 'not a url']) {
      expect(core.parsePageUrl(input).url).toBeUndefined()
    }
  })

  test('is empty for empty input', () => {
    expect(core.parsePageUrl('  ')).toEqual({})
    expect(core.parsePageUrl(undefined)).toEqual({})
  })
})

describe('normalizeDoi', () => {
  test('strips prefixes and trailing punctuation', () => {
    expect(core.normalizeDoi(`https://doi.org/${DOI}`)).toBe(DOI)
    expect(core.normalizeDoi(`http://dx.doi.org/${DOI}.`)).toBe(DOI)
    expect(core.normalizeDoi(` doi: ${DOI}),`)).toBe(DOI)
  })

  test('keeps balanced brackets inside a DOI', () => {
    const sici = '10.1002/(SICI)1097-0142(19960101)77:1<102::AID-CNCR18>3.0.CO;2-0'
    expect(core.normalizeDoi(sici)).toBe(sici)
    expect(core.normalizeDoi('10.1000/abc(1)')).toBe('10.1000/abc(1)')
  })

  test('rejects non-DOIs', () => {
    for (const input of ['', '10.1/x', '11.1234/x', '10.1234/', '10.1234/a b', `10.1234/${'a'.repeat(400)}`, '10.1234/a\u0000b', null, {}]) {
      expect(core.normalizeDoi(input)).toBeNull()
    }
  })
})

describe('extractPageDois', () => {
  test('finds doi.org links, doi: text and citation_doi meta tags', () => {
    const html = `
      <meta content="10.1000/meta1" name="citation_doi">
      <meta name='DC.title' content='10.1000/ignored-meta'>
      <a href="https://doi.org/10.1000/link1">one</a>
      <a href="http://dx.doi.org/10.1000%2Flink2?utm_source=x#top">two</a>
      <p>DOI: 10.1000/text1.</p>
      <p><b>doi</b>:&nbsp;<span>10.1000/text2</span></p>
      See https://doi.org/10.1000/bare1, and more.`
    expect(core.extractPageDois(html).sort()).toEqual(
      ['10.1000/bare1', '10.1000/link1', '10.1000/link2', '10.1000/meta1', '10.1000/text1', '10.1000/text2'].sort(),
    )
  })

  test('turns arXiv links and ids into arXiv DOIs without the version', () => {
    const html = `
      <a href="https://arxiv.org/abs/1706.03762v5">a</a>
      <a href="https://arxiv.org/pdf/2005.14165.pdf">b</a>
      <span>arXiv:hep-th/9901001v2</span>
      <a href="https://doi.org/10.48550/arXiv.1706.03762">same as a</a>`
    expect(core.extractPageDois(html).sort()).toEqual(
      ['10.48550/arXiv.1706.03762', '10.48550/arXiv.2005.14165', '10.48550/arXiv.hep-th/9901001'].sort(),
    )
  })

  test('decodes an escaped DOI in a link', () => {
    const html = '<a href="https://doi.org/10.1002/(SICI)1097-0142(19960101)77:1&lt;102::AID-CNCR18&gt;3.0.CO;2-0">x</a>'
    expect(core.extractPageDois(html)).toEqual(['10.1002/(SICI)1097-0142(19960101)77:1<102::AID-CNCR18>3.0.CO;2-0'])
  })

  test('ignores comments, scripts and styles', () => {
    const html = `<!-- https://doi.org/10.1000/comment -->
      <script>var u = "https://doi.org/10.1000/script"</script>
      <STYLE>/* doi: 10.1000/style */</STYLE>
      <a href="https://doi.org/10.1000/real">x</a><!-- doi: 10.1000/unclosed`
    expect(core.extractPageDois(html)).toEqual(['10.1000/real'])
  })

  test('survives bad escapes and entities', () => {
    const html = '<a href="https://doi.org/10.1000/%E0%A4%A">x</a> doi: 10.1000/a&#99999999;b &#0; doi: 10.1000/ok'
    expect(core.extractPageDois(html)).toContain('10.1000/ok')
  })

  test('dedupes without regard to case and caps the count', () => {
    expect(core.extractPageDois('doi: 10.1000/ABC doi: 10.1000/abc')).toEqual(['10.1000/ABC'])
    const many = Array.from({ length: 2000 }, (_, i) => `doi: 10.1000/n${i}`).join(' ')
    expect(core.extractPageDois(many)).toHaveLength(core.MAX_PAGE_DOIS)
  })

  test('stays fast on hostile pages', () => {
    const start = performance.now()
    for (const html of [
      '<!--'.repeat(200_000),
      '<script'.repeat(100_000),
      '<'.repeat(1_000_000),
      '<style'.repeat(100_000),
      '<!-- <script <style '.repeat(50_000),
      '<meta "'.repeat(100_000),
      '<meta name="citation_doi" '.repeat(50_000),
      'doi:'.repeat(200_000),
      'doi.org/'.repeat(100_000),
      `doi: 10.1000/${')'.repeat(500_000)}`,
      `arXiv:${'a-'.repeat(200_000)}`,
      `doi: 10.${'1'.repeat(500_000)}`,
    ]) {
      core.extractPageDois(html)
    }
    expect(performance.now() - start).toBeLessThan(5000)
  })

  test('returns nothing for non-text', () => {
    expect(core.extractPageDois(null)).toEqual([])
    expect(core.extractPageDois(undefined)).toEqual([])
  })
})

describe('names and titles', () => {
  test('family names match without case or accents', () => {
    expect(core.familyMatches([{ firstName: 'A', lastName: 'Müller' }], 'muller')).toBe(true)
    expect(core.familyMatches([{ firstName: 'A', lastName: 'Sørensen' }], 'SORENSEN')).toBe(true)
    expect(core.familyMatches([{ firstName: 'A', lastName: 'O’Brien' }], "O'Brien")).toBe(true)
    expect(core.familyMatches([{ name: 'Josiah Carberry' }], 'Carberry')).toBe(true)
    expect(core.familyMatches([{ lastName: 'Josiah Carberry', fieldMode: 1 }], 'carberry')).toBe(true)
  })

  test('family names do not match on part of a name', () => {
    expect(core.familyMatches([{ firstName: 'Lee', lastName: 'Leeds' }], 'Lee')).toBe(false)
    expect(core.familyMatches([{ name: 'Ashlee' }], 'Lee')).toBe(false)
    expect(core.familyMatches([], 'Lee')).toBe(false)
    expect(core.familyMatches([{ lastName: '' }], '')).toBe(false)
    expect(core.familyMatches(null, 'Lee')).toBe(false)
  })

  test('title keys ignore markup, case and punctuation, and skip short titles', () => {
    expect(core.titleKey('The <i>Memory</i> Bus: Considered Harmful!')).toBe('the memory bus considered harmful')
    expect(core.titleKey('Editorial')).toBe('')
    expect(core.titleKey(undefined)).toBe('')
  })

  test('splits an account name', () => {
    expect(core.splitName('Josiah Stinkney Carberry')).toEqual({ given: 'Josiah Stinkney', family: 'Carberry' })
    expect(core.splitName('Carberry, Josiah')).toEqual({ given: 'Josiah', family: 'Carberry' })
    expect(core.splitName('jcarberry')).toEqual({ given: '', family: 'jcarberry' })
    expect(core.splitName('')).toEqual({ given: '', family: '' })
    expect(core.splitName(undefined)).toEqual({ given: '', family: '' })
  })
})

const ext = (type, value, relationship = 'self') => ({
  'external-id-type': type,
  'external-id-value': value,
  'external-id-relationship': relationship,
})
const summary = ({ put, type = 'journal-article', title = 'A long enough paper title', year = '2020', index = '0', ids = [], url }) => ({
  'put-code': put,
  type,
  'display-index': index,
  title: { title: { value: title } },
  'publication-date': year ? { year: { value: year } } : null,
  url: url ? { value: url } : null,
  'external-ids': { 'external-id': ids },
})
const group = (...summaries) => ({ 'external-ids': { 'external-id': [] }, 'work-summary': summaries })

describe('parseWorks', () => {
  test('makes one paper from one group and prefers the published version', () => {
    const papers = core.parseWorks({
      group: [
        group(
          summary({ put: 1, type: 'preprint', index: '5', title: 'Draft title of the paper', ids: [ext('doi', '10.48550/arXiv.2001.00001')] }),
          summary({ put: 2, title: 'Final title of the paper', ids: [ext('doi', '10.1000/published')] }),
        ),
      ],
    })
    expect(papers).toHaveLength(1)
    expect(papers[0].dois).toEqual(['10.1000/published', '10.48550/arXiv.2001.00001'])
    expect(papers[0].title).toBe('Final title of the paper')
    expect(papers[0].puts).toEqual(['2', '1'])
  })

  test('uses only self identifiers', () => {
    const [paper] = core.parseWorks({
      group: [group(summary({ put: 1, type: 'book-chapter', ids: [ext('doi', '10.1000/book', 'part-of'), ext('doi', '10.1000/other', 'version-of'), ext('isbn', '9780000000000')] }))],
    })
    expect(paper.dois).toEqual([])
  })

  test('adds the DOI of an arXiv identifier as an alias', () => {
    const [paper] = core.parseWorks({ group: [group(summary({ put: 1, ids: [ext('arxiv', 'arXiv:1706.03762v2')] }))] })
    expect(paper.dois).toEqual(['10.48550/arXiv.1706.03762'])
  })

  test('keeps an http URL and drops any other', () => {
    const [a, b] = core.parseWorks({
      group: [
        group(summary({ put: 1, title: 'The first long paper title', url: 'http://example.org/p' })),
        group(summary({ put: 2, title: 'The second long paper title', url: 'javascript:alert(1)' })),
      ],
    })
    expect(a.url).toBe('http://example.org/p')
    expect(b.url).toBe('')
  })

  test('merges groups that share a DOI', () => {
    const papers = core.parseWorks({
      group: [group(summary({ put: 1, ids: [ext('doi', '10.1000/A')] })), group(summary({ put: 2, ids: [ext('doi', 'https://doi.org/10.1000/a')] }))],
    })
    expect(papers).toHaveLength(1)
    expect(papers[0].puts).toEqual(['1', '2'])
  })

  test('survives hostile shapes', () => {
    for (const input of [null, {}, { group: null }, { group: 'x' }, { group: [null, {}, { 'work-summary': [null] }, { 'work-summary': 'x' }] }]) {
      expect(core.parseWorks(input)).toEqual([])
    }
    const [paper] = core.parseWorks({ group: [group({ 'put-code': 3, title: { title: { value: 'x'.repeat(5000) } }, 'external-ids': { 'external-id': [null, 5] } })] })
    expect(paper.title.length).toBeLessThanOrEqual(1000)
    expect(paper.dois).toEqual([])
  })

  test('drops a work with neither title nor DOI', () => {
    expect(core.parseWorks({ group: [group(summary({ put: 1, title: '   ' }))] })).toEqual([])
  })
})

const paper = (over = {}) => ({ dois: [DOI], title: 'Bulk and surface plasmons in structured materials', year: '1987', type: 'journal-article', url: '', puts: ['9'], page: false, ...over })
const row = (itemID, field, value, over = {}) => ({ itemID, key: `KEY${itemID}`, field, value, trashed: 0, published: 0, ...over })
const by = (itemID, lastName, fieldMode = 0) => ({ itemID, lastName, fieldMode })
const authors = (...names) => names.map((lastName) => ({ firstName: 'A', lastName, creatorType: 'author' }))

describe('buildIndex and decide', () => {
  const decide = (p, rows, handled = {}, creators = []) => core.decide(p, core.buildIndex(rows, creators), handled)
  const record = (p, entry) => Object.fromEntries(core.keysFor(p, entry).map((k) => [k, 1]))

  test('adds a paper the library does not have', () => {
    expect(decide(paper(), []).action).toBe('add')
  })

  test('marks an item found by DOI field, Extra line, DOI link or case', () => {
    for (const rows of [
      [row(1, 'DOI', DOI.toLowerCase())],
      [row(1, 'DOI', `https://doi.org/${DOI}`)],
      [row(1, 'extra', `Citation Key: x\nDOI: ${DOI}\n`)],
      [row(1, 'url', `https://doi.org/${DOI}`)],
    ]) {
      const result = decide(paper(), rows)
      expect(result.action).toBe('mark')
      expect(result.entry.itemID).toBe(1)
    }
  })

  test('finds an arXiv item without a DOI', () => {
    const arxiv = paper({ dois: ['10.48550/arXiv.1706.03762'], title: '' })
    for (const rows of [
      [row(1, 'archiveID', 'arXiv:1706.03762')],
      [row(1, 'extra', 'arXiv: 1706.03762 [cs]')],
      [row(1, 'extra', 'arXiv:1706.03762v5')],
      [row(1, 'url', 'http://arxiv.org/abs/1706.03762')],
    ]) {
      expect(decide(arxiv, rows).action).toBe('mark')
    }
  })

  test('leaves a published item alone', () => {
    expect(decide(paper(), [row(1, 'DOI', DOI, { published: 1 })]).action).toBe('present')
    expect(decide(paper(), [row(1, 'DOI', DOI), row(2, 'DOI', DOI, { published: 1 })]).action).toBe('present')
  })

  test('never restores or touches a trashed item', () => {
    expect(decide(paper(), [row(1, 'DOI', DOI, { trashed: 1 })]).action).toBe('trashed')
    expect(decide(paper(), [row(1, 'DOI', DOI, { trashed: 1, published: 1 })]).action).toBe('trashed')
    expect(decide(paper(), [row(1, 'DOI', DOI, { trashed: 1 }), row(2, 'DOI', DOI)]).action).toBe('mark')
  })

  test('does not bring back a paper the user removed or deleted', () => {
    const handled = record(paper(), { key: 'KEY1' })
    expect(decide(paper(), [row(1, 'DOI', DOI)], handled).action).toBe('handled')
    expect(decide(paper(), [], handled).action).toBe('handled')
    expect(decide(paper({ dois: ['10.1000/new'] }), [], handled).action).toBe('handled')
    expect(decide(paper({ dois: [], puts: ['other'] }), [], handled).action).toBe('handled')
    expect(decide(paper({ dois: [DOI.toUpperCase()], puts: [] }), [], handled).action).toBe('handled')
  })

  test('does not re-mark an item that was handled under another DOI', () => {
    const rows = [row(1, 'title', paper().title), row(1, 'date', '1987-00-00 1987')]
    expect(decide(paper({ dois: ['10.1000/late'], puts: [] }), rows, { 'item:KEY1': 1 }).action).toBe('handled')
  })

  test('a handled title does not block a different paper with a DOI', () => {
    expect(decide(paper({ dois: ['10.1000/other'], puts: ['x'] }), [], record(paper())).action).toBe('add')
  })

  test('falls back to title, year and author so nothing is added twice', () => {
    const rows = [row(1, 'title', 'Bulk and Surface Plasmons in Structured Materials.'), row(1, 'date', '1987-03-00 March 1987')]
    const who = [by(1, 'Quinn'), by(1, 'Carberry')]
    const mine = { creators: authors('Carberry') }
    expect(decide(paper(mine), rows, {}, who).action).toBe('mark')
    expect(decide(paper({ ...mine, dois: [] }), rows, {}, who).action).toBe('mark')
    expect(decide(paper({ ...mine, year: '2001' }), rows, {}, who).action).toBe('add')
    expect(decide(paper({ creators: [{ name: 'Josiah Carberry' }] }), rows, {}, who).action).toBe('mark')
    expect(decide(paper(mine), rows, {}, [by(1, 'Josiah Carberry', 1)]).action).toBe('mark')
  })

  test("never marks a stranger's item on a title alone", () => {
    const title = 'Introduction to the special issue'
    const theirs = [row(1, 'title', title), row(1, 'date', '2019-00-00 2019'), row(1, 'DOI', '10.1000/theirs')]
    const who = [by(1, 'Stranger')]
    // Mine has no DOI, so nothing says who wrote it: not marked, not added twice, and reported.
    const mine = paper({ dois: [], title, year: '2019', puts: ['77'] })
    expect(decide(mine, theirs, {}, who)).toMatchObject({ action: 'review', entry: { itemID: 1 } })
    // A looked-up record by other people is a different work.
    expect(decide(paper({ title, year: '2019', creators: authors('Carberry') }), [row(1, 'title', title), row(1, 'date', '2019')], {}, who).action).toBe('add')
    // A preprint against someone else's article with the same title.
    const attention = [row(1, 'title', 'Attention in neural machines'), row(1, 'date', '2023')]
    const preprint = paper({ dois: ['10.48550/arXiv.2401.00001'], title: 'Attention in neural machines', year: '2024', creators: authors('Carberry') })
    expect(decide(preprint, attention, {}, who).action).toBe('add')
    expect(decide(preprint, attention).action).toBe('review')
  })

  test('a shared DOI marks whoever the authors are', () => {
    expect(decide(paper({ creators: authors('Carberry') }), [row(1, 'DOI', DOI)], {}, [by(1, 'Stranger')]).action).toBe('mark')
  })

  test('an unproven title match that is already public or in the trash', () => {
    const rows = (over) => [row(1, 'title', paper().title, over), row(1, 'date', '1987', over)]
    expect(decide(paper({ dois: [] }), rows({ published: 1 })).action).toBe('present')
    expect(decide(paper({ dois: [] }), rows({ trashed: 1 })).action).toBe('review')
    expect(decide(paper({ dois: [], creators: authors('Carberry') }), rows({ trashed: 1 }), {}, [by(1, 'Carberry')]).action).toBe('trashed')
    expect(decide(paper({ creators: authors('Carberry') }), rows({ trashed: 1 }), {}, [by(1, 'Stranger')]).action).toBe('add')
  })

  test('keeps creators in order for the first author', () => {
    const index = core.buildIndex([row(1, 'title', paper().title)], [by(1, 'Quinn'), by(1, 'Carberry'), by(2, 'Nobody')])
    expect(index.byTitle.values().next().value[0].creators.map((c) => c.lastName)).toEqual(['Quinn', 'Carberry'])
    expect(core.firstAuthor([{ lastName: 'Quinn' }, { lastName: 'Carberry' }])).toBe('Quinn')
    expect(core.firstAuthor([{ name: 'The Collaboration' }])).toBe('The Collaboration')
    expect(core.firstAuthor([])).toBe('')
    expect(core.firstAuthor(undefined)).toBe('')
  })

  test('title fallback keeps two published DOIs apart', () => {
    const rows = [row(1, 'title', paper().title), row(1, 'date', '1987-00-00 1987'), row(1, 'DOI', '10.1000/different')]
    const who = [by(1, 'Carberry')]
    const mine = { creators: authors('Carberry') }
    expect(decide(paper(mine), rows, {}, who).action).toBe('add')
    expect(decide(paper({ ...mine, dois: [] }), rows, {}, who).action).toBe('mark')
    expect(decide(paper({ ...mine, dois: ['10.48550/arXiv.2001.00001'], year: '1986' }), rows, {}, who).action).toBe('mark')
  })
})

describe('mergePreprints', () => {
  test('keeps the published version of two planned papers with one title', () => {
    const merged = core.mergePreprints([
      { paper: paper({ dois: ['10.48550/arXiv.2001.00001'], year: '1986', puts: ['1'] }), json: 'preprint' },
      { paper: paper({ puts: ['2'] }), json: 'published' },
    ])
    expect(merged).toHaveLength(1)
    expect(merged[0].json).toBe('published')
    expect(merged[0].paper.dois).toEqual([DOI, '10.48550/arXiv.2001.00001'])
    expect(merged[0].paper.puts).toEqual(['2', '1'])
  })

  test('keeps two published papers with one title', () => {
    expect(core.mergePreprints([{ paper: paper() }, { paper: paper({ dois: ['10.1000/other'] }) }])).toHaveLength(2)
  })

  test('keeps a preprint by other authors apart', () => {
    expect(core.mergePreprints([
      { paper: paper({ creators: authors('Carberry') }) },
      { paper: paper({ dois: ['10.48550/arXiv.2001.00001'], creators: authors('Quinn') }) },
    ])).toHaveLength(2)
  })
})

describe('mergePapers', () => {
  test('a page DOI already on ORCID does not need a name check', () => {
    const merged = core.mergePapers([paper({ page: false }), paper({ dois: [DOI.toLowerCase()], title: '', puts: [], page: true })])
    expect(merged).toHaveLength(1)
    expect(merged[0].page).toBe(false)
    expect(merged[0].title).toBe(paper().title)
  })
})

describe('config', () => {
  test('reads both sources', () => {
    const { config, problems } = core.readConfig({ orcid: '0000-0002-1825-0097', pageURL: 'example.edu', familyName: ' Carberry ' })
    expect(config).toEqual({ orcid: '0000-0002-1825-0097', page: 'https://example.edu/', family: 'Carberry' })
    expect(problems).toEqual([])
  })

  test('drops a bad source and says why', () => {
    expect(core.readConfig({ orcid: '123' }).problems).toEqual(['orcid'])
    expect(core.readConfig({ pageURL: 'example.edu' })).toEqual({ config: { orcid: '', page: '', family: '' }, problems: ['family'] })
    expect(core.readConfig({ pageURL: 'https://scholar.google.com/x', familyName: 'a' }).problems).toEqual(['scholar'])
    expect(core.readConfig({}).problems).toEqual([])
  })

  test('the signature changes with any source', () => {
    const base = { orcid: '0000-0002-1825-0097', page: 'https://example.edu/', family: 'Carberry' }
    const sign = (over) => core.signature({ ...base, ...over })
    expect(sign({})).toBe(sign({ family: 'carberry' }))
    expect(new Set([sign({}), sign({ orcid: '' }), sign({ page: '' }), sign({ family: 'Smith' })]).size).toBe(4)
  })

  test('the signature changes with the Zotero account', () => {
    const config = { orcid: '0000-0002-1825-0097', page: '', family: '' }
    expect(core.signature(config, false)).toBe(core.signature(config))
    expect(new Set([core.signature(config), core.signature(config, 1), core.signature(config, 2)]).size).toBe(3)
  })
})

describe('ORCID name search', () => {
  test('escapes the Lucene query', () => {
    expect(core.searchQuery('Josiah', 'Carberry')).toBe('given-names:"Josiah" AND family-name:"Carberry"')
    expect(core.searchQuery('', 'Carberry')).toBe('family-name:"Carberry"')
    expect(core.searchQuery('a" OR *:* OR "', 'b\\')).toBe('given-names:"a\\" OR *:* OR \\"" AND family-name:"b\\\\"')
    expect(core.searchQuery('Josiah', '  ')).toBe('')
    expect(core.searchQuery(undefined, undefined)).toBe('')
  })

  test('reads matches and drops bad iDs', () => {
    const results = core.parseSearch({
      'expanded-result': [
        { 'orcid-id': '0000-0002-1825-0097', 'given-names': 'Josiah', 'family-names': 'Carberry', 'institution-name': ['Brown University', 'Brown University', 'Wesleyan University'] },
        { 'orcid-id': 'nope', 'given-names': 'x' },
        null,
        { 'orcid-id': '0000-0002-1028-6941', 'credit-name': 'J. Carberry' },
      ],
    })
    expect(results).toEqual([
      { orcid: '0000-0002-1825-0097', name: 'Josiah Carberry', institutions: 'Brown University, Wesleyan University' },
      { orcid: '0000-0002-1028-6941', name: 'J. Carberry', institutions: '' },
    ])
    expect(core.parseSearch({ 'expanded-result': null, 'num-found': 0 })).toEqual([])
    expect(core.parseSearch(null)).toEqual([])
  })
})

describe('items', () => {
  test('builds an item from an ORCID work without a DOI', () => {
    expect(core.itemFromOrcid(paper({ dois: [], type: 'conference-paper', url: 'https://example.org/p' }))).toEqual({
      itemType: 'conferencePaper',
      title: paper().title,
      date: '1987',
      url: 'https://example.org/p',
    })
    expect(core.itemFromOrcid(paper({ dois: [], type: 'toString', year: '', url: '' }))).toEqual({ itemType: 'document', title: paper().title })
  })

  test('strips what a looked-up item may not set', () => {
    const json = core.cleanTranslated(
      {
        itemType: 'journalArticle',
        title: 't',
        attachments: [{}],
        notes: [{}],
        id: 1,
        key: 'K',
        collections: ['x'],
        relations: {},
        deleted: true,
        inPublications: false,
        creators: [{ lastName: 'a' }],
        tags: ['x', { tag: 'y' }, { tag: ' ' }, null],
      },
      true,
    )
    expect(json).toEqual({
      itemType: 'journalArticle',
      title: 't',
      creators: [{ lastName: 'a', creatorType: 'author' }],
      tags: [{ tag: 'x', type: 1 }, { tag: 'y', type: 1 }],
    })
    expect(core.cleanTranslated({ itemType: 'book', tags: ['x'] }, false).tags).toEqual([])
    expect(core.cleanTranslated({ itemType: 'attachment' }, true)).toBeNull()
    expect(core.cleanTranslated(undefined, true)).toBeNull()
  })
})

describe('bidi control characters', () => {
  const evil = (text) => `\u202e${text}\u2066\u200f\u061c`

  test('are removed from ORCID titles, search results and DOIs', () => {
    const [work] = core.parseWorks({ group: [group(summary({ put: 1, title: evil('A long enough paper title') }))] })
    expect(work.title).toBe('A long enough paper title')
    const [match] = core.parseSearch({ 'expanded-result': [{ 'orcid-id': '0000-0002-1825-0097', 'credit-name': evil('J. Carberry'), 'institution-name': [evil('Brown')] }] })
    expect(match).toEqual({ orcid: '0000-0002-1825-0097', name: 'J. Carberry', institutions: 'Brown' })
    expect(core.normalizeDoi(evil(DOI))).toBe(DOI)
  })

  test('are removed from every field of a looked-up item', () => {
    const json = core.cleanTranslated({ itemType: 'book', title: evil('t'), extra: evil('x'), creators: [{ firstName: evil('A'), lastName: evil('B') }], tags: [evil('tag')] }, true)
    expect(json).toEqual({ itemType: 'book', title: 't', extra: 'x', creators: [{ firstName: 'A', lastName: 'B', creatorType: 'author' }], tags: [{ tag: 'tag', type: 1 }] })
    expect(core.plain(evil('kept'))).toBe('kept')
  })
})

describe('runtime helpers', () => {
  test('summarizes a run', () => {
    expect(core.summarize({ added: 2, marked: 1, failed: 0 })).toBe('Added 3')
    expect(core.summarize({ added: 0, marked: 0, failed: 0 })).toBe('Nothing new')
    expect(core.summarize({ added: 1, marked: 0, failed: 2 })).toBe('Added 1, 2 failed')
    expect(core.summarize({ added: 0, marked: 0, failed: 2 })).toBe('2 failed')
    expect(core.summarize({ added: 0, marked: 0, failed: 0, review: 1 })).toBe('1 not added, same title in library')
  })

  test('knows when a run is due', () => {
    expect(core.isDue(1000, 0, 100)).toBe(true)
    expect(core.isDue(1000, 950, 100)).toBe(false)
    expect(core.isDue(1000, 900, 100)).toBe(true)
    expect(core.isDue(1000, 5000, 100)).toBe(true)
  })

  test('runs a pool with a limit and keeps going past failures', async () => {
    let active = 0
    let most = 0
    const results = await core.pool([1, 2, 3, 4, 5, 6, 7], 3, async (n) => {
      active++
      most = Math.max(most, active)
      await Promise.resolve()
      await Promise.resolve()
      active--
      if (n === 2) throw new Error('boom')
      return n * 10
    })
    expect(most).toBe(3)
    expect(results.map((r) => r.value ?? r.error.message)).toEqual([10, 'boom', 30, 40, 50, 60, 70])
    expect(await core.pool([], 3, async () => 1)).toEqual([])
  })
})

describe('editors and translators', () => {
  const person = (lastName, creatorType) => ({ firstName: 'A', lastName, creatorType })

  test('count only when nobody else is listed', () => {
    for (const creatorType of ['editor', 'seriesEditor', 'translator', 'contributor']) {
      expect(core.familyMatches([person('Stranger', 'bookAuthor'), person('Lee', creatorType)], 'Lee')).toBe(false)
      expect(core.familyMatches([person('Lee', creatorType)], 'Lee')).toBe(true)
    }
    expect(core.familyMatches([person('Lee', 'bookAuthor'), person('Stranger', 'editor')], 'Lee')).toBe(true)
    expect(core.familyMatches([person('Stranger', 'author'), person('Lee', 'inventor')], 'Lee')).toBe(true)
  })

  test('do not make a title match', () => {
    const title = 'A chapter on the memory bus'
    const rows = [row(1, 'title', title), row(1, 'date', '2020')]
    const theirs = [{ ...by(1, 'Stranger'), creatorType: 'bookAuthor' }, { ...by(1, 'Lee'), creatorType: 'editor' }]
    const mine = paper({ dois: [], title, year: '2020', creators: [person('Lee', 'author')] })
    expect(core.decide(mine, core.buildIndex(rows, theirs), {}).action).toBe('add')
    expect(core.firstAuthor([person('Ed', 'editor'), person('Writer', 'bookAuthor')])).toBe('Writer')
  })
})

describe('family names written differently', () => {
  const title = 'A chapter on the memory bus'
  const action = (mine, theirs) => core.decide(paper({ dois: [], title, year: '2020', creators: authors(mine) }),
    core.buildIndex([row(1, 'title', title), row(1, 'date', '2020')], [by(1, theirs)]), {}).action

  test('are left to the user, never added twice or published', () => {
    for (const [a, b] of [['Müller', 'Mueller'], ['Sørensen', 'Soerensen'], ['van der Berg', 'Berg']]) {
      expect(action(a, b)).toBe('review')
      expect(action(b, a)).toBe('review')
    }
  })

  test('are not confused with other names', () => {
    for (const [a, b] of [['Müller', 'Miller'], ['Berg', 'Goldberg'], ['Lee', 'Stranger']]) expect(action(a, b)).toBe('add')
    expect(action('Müller', 'Muller')).toBe('mark')
  })
})

describe('hostile sizes', () => {
  test('many DOIs with long bracket runs are trimmed quickly', () => {
    const html = `doi:10.1234/${')'.repeat(290)} `.repeat(6500)
    const start = performance.now()
    expect(core.extractPageDois(html)).toEqual([])
    expect(performance.now() - start).toBeLessThan(1500)
  })

  test('trimming keeps only closing brackets that were opened', () => {
    expect(core.normalizeDoi('10.1000/a(b))))')).toBe('10.1000/a(b)')
    expect(core.normalizeDoi('10.1000/a).).')).toBe('10.1000/a')
    expect(core.normalizeDoi('10.1000/[a(b)].')).toBe('10.1000/[a(b)]')
  })

  test('thousands of planned papers merge quickly', () => {
    const planned = Array.from({ length: 2000 }, (_, i) => ({
      item: {},
      paper: { dois: [`10.1000/p${i}`], puts: [], title: `On the dynamics of systems under varying conditions, part ${i}: a study of methods`, year: '2020' },
    }))
    const start = performance.now()
    expect(core.mergePreprints(planned)).toHaveLength(2000)
    expect(performance.now() - start).toBeLessThan(1500)
  })
})
