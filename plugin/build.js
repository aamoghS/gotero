// Zip src/ into dist/gotero.xpi. Entries are stored, sorted and dated 1980-01-01,
// so the same source always gives the same bytes. Also writes dist/updates.json,
// which Zotero reads from the latest GitHub release. Refuses to pack a file git
// does not track. Run: bun build.js
import { $, Glob } from 'bun'
import { join } from 'node:path'

const src = join(import.meta.dir, 'src')
const names = [...new Glob('**/*').scanSync({ cwd: src })].map((name) => name.replaceAll('\\', '/')).sort()
const tracked = new Set((await $`git ls-files -z`.cwd(src).text()).split('\0'))
for (const name of names) if (!tracked.has(name)) throw new Error(`Not tracked by git: ${name}`)

const u16 = (n) => [n & 255, (n >> 8) & 255]
const u32 = (n) => [...u16(n & 0xffff), ...u16(n >>> 16)]
const bytes = (...parts) => new Uint8Array(parts.flat())

const body = []
const directory = []
let offset = 0
for (const name of names) {
	const data = await Bun.file(join(src, name)).bytes()
	const path = new TextEncoder().encode(name)
	// version 20, UTF-8 names, stored, 00:00 on 1980-01-01
	const common = [u16(20), u16(0x800), u16(0), u16(0), u16(0x21), u32(Bun.hash.crc32(data)),
		u32(data.length), u32(data.length), u16(path.length), u16(0)].flat()
	const local = [bytes(u32(0x04034b50), common), path, data]
	body.push(...local)
	directory.push(bytes(u32(0x02014b50), u16(20), common, u16(0), u16(0), u16(0), u32(0), u32(offset)), path)
	offset += local.reduce((sum, part) => sum + part.length, 0)
}
const size = directory.reduce((sum, part) => sum + part.length, 0)
const end = bytes(u32(0x06054b50), u32(0), u16(names.length), u16(names.length), u32(size), u32(offset), u16(0))

const out = join(import.meta.dir, 'dist', 'gotero.xpi')
await Bun.write(out, new Blob([...body, ...directory, end]))
const sha256 = new Bun.CryptoHasher('sha256').update(await Bun.file(out).bytes()).digest('hex')

const { version, applications: { zotero } } = await Bun.file(join(src, 'manifest.json')).json()
await Bun.write(join(import.meta.dir, 'dist', 'updates.json'), JSON.stringify({
	addons: { [zotero.id]: { updates: [{
		version,
		update_link: `https://github.com/aamoghS/gotero/releases/download/v${version}/gotero.xpi`,
		update_hash: `sha256:${sha256}`,
		applications: { zotero: { strict_min_version: zotero.strict_min_version, strict_max_version: zotero.strict_max_version } },
	}] } },
}, null, 2) + '\n')
console.log(`${out}: ${names.length} files, sha256 ${sha256}`)
