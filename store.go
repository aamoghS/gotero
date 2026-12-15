package gotero

import (
	"context"
	"crypto/md5"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"path"
	"path/filepath"
	"strings"
	"sync"
)

const (
	// manifestName is the file in each output folder that remembers which file
	// belongs to which attachment, so a re-export updates a file in place.
	manifestName     = ".gotero.json"
	maxManifestBytes = 16 << 20
)

// manifestMu serializes manifest updates in this process. Each update reads the
// manifest from disk and merges its own entries, so concurrent exports and
// dumps into one folder do not lose each other's entries.
var manifestMu sync.Mutex

// attachmentLocks serializes concurrent downloads of the same attachment key
// into the same directory in this process, so two callers do not both treat it
// as new and leave a duplicate file behind.
var attachmentLocks keyLocks

type attachmentLockKey struct {
	dir string
	key string
}

type keyLockEntry struct {
	ch   chan struct{}
	refs int
}

type keyLocks struct {
	mu      sync.Mutex
	entries map[attachmentLockKey]*keyLockEntry
}

func (l *keyLocks) lock(ctx context.Context, key attachmentLockKey) (func(), error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	l.mu.Lock()
	if l.entries == nil {
		l.entries = map[attachmentLockKey]*keyLockEntry{}
	}
	e, ok := l.entries[key]
	if !ok {
		e = &keyLockEntry{ch: make(chan struct{}, 1)}
		l.entries[key] = e
	}
	e.refs++
	l.mu.Unlock()

	release := func() {
		l.mu.Lock()
		e.refs--
		if e.refs == 0 {
			delete(l.entries, key)
		}
		l.mu.Unlock()
	}

	select {
	case e.ch <- struct{}{}:
		return func() {
			<-e.ch
			release()
		}, nil
	case <-ctx.Done():
		release()
		return nil, ctx.Err()
	}
}

// fileStore is an output directory that downloads are written into. Every
// operation goes through an os.Root, so neither a ".." in a name nor a symlink
// inside the directory can lead a write outside it.
type fileStore struct {
	root *os.Root
	base string // the directory the root was opened on, used for reported paths

	mu      sync.Mutex
	folders map[string]*folder
}

func openStore(dir string) (*fileStore, error) {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, err
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, err
	}
	return &fileStore{root: root, base: dir, folders: map[string]*folder{}}, nil
}

func (s *fileStore) close() { _ = s.root.Close() }

func (s *fileStore) mkdir(rel string) error { return s.root.MkdirAll(rel, 0o755) }

// folder returns the state of the directory rel (relative to the store),
// creating the directory and reading its manifest on first use.
func (s *fileStore) folder(rel string) (*folder, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if f, ok := s.folders[rel]; ok {
		return f, nil
	}
	if err := s.mkdir(rel); err != nil {
		return nil, err
	}
	f := &folder{
		s: s, rel: rel,
		files: readManifest(s.root, rel),
		owner: map[string]string{}, sums: map[string]string{}, dirty: map[string]string{},
	}
	for key, name := range f.files {
		f.owner[strings.ToLower(name)] = key
	}
	s.folders[rel] = f
	return f, nil
}

// createTemp makes an empty temp file in rel. The mode is 0o644 before the
// umask, like any file a program creates.
func (s *fileStore) createTemp(rel string) (*os.File, string, error) {
	for range 10 {
		p := filepath.Join(rel, ".gotero-"+rand.Text()+".part")
		f, err := s.root.OpenFile(p, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
		if errors.Is(err, fs.ErrExist) {
			continue
		}
		return f, p, err
	}
	return nil, "", errors.New("zotero: could not create a temporary file")
}

// sum returns the hex md5 of the file at p, or "" if it cannot be read. Zotero
// reports attachment checksums as md5, so this is a comparison, not security.
func (s *fileStore) sum(p string) string {
	f, err := s.root.Open(p)
	if err != nil {
		return ""
	}
	defer f.Close()
	h := md5.New()
	if _, err := io.Copy(h, f); err != nil {
		return ""
	}
	return hex.EncodeToString(h.Sum(nil))
}

// folder is one directory of a fileStore: who owns which file name in it.
type folder struct {
	s   *fileStore
	rel string

	mu    sync.Mutex
	files map[string]string // attachment key to its file name, from the manifest and this run
	owner map[string]string // lower-cased file name to the key that owns it
	sums  map[string]string // lower-cased file name to the md5 of what it holds, when known
	dirty map[string]string // entries this run changed, merged into the manifest on save
}

// placement says what a claimed name needs.
type placement int

const (
	placeSkip placement = iota // the file is already there with the right content
	placeNew                   // a new name, reserved with an empty file
	placeOwn                   // the attachment's own earlier file, to be replaced
)

type claimResult struct {
	name    string
	action  placement
	adopted bool // an unrecorded file with the right content was adopted, so the manifest changed
}

// lockKey identifies key's attachment lock for this folder.
func (f *folder) lockKey(key string) attachmentLockKey {
	dir := filepath.Join(f.s.base, f.rel)
	if abs, err := filepath.Abs(dir); err == nil {
		dir = abs
	}
	if real, err := filepath.EvalSymlinks(dir); err == nil {
		dir = real
	}
	return attachmentLockKey{dir: dir, key: key}
}

// claim picks the file name for the attachment key, whose preferred name is
// want and whose md5 is sum ("" when unknown or not comparable).
//
// An attachment seen before gets its own file back, replaced only when the
// content differs. Otherwise the first free variant of want is used: " (2)",
// " (3)" and so on go to names another attachment owns or an unrelated file
// holds, and a file that already has the right content is reused instead of
// duplicated. A new name is reserved with O_EXCL, so concurrent callers, even
// ones with separate stores, are never handed the same name.
func (f *folder) claim(key, want, sum string) (claimResult, error) {
	f.mu.Lock()
	own, ok := f.files[key]
	f.mu.Unlock()
	if !ok {
		manifestMu.Lock()
		m := readManifest(f.s.root, f.rel)
		manifestMu.Unlock()
		if name, found := m[key]; found {
			f.mu.Lock()
			if _, exists := f.files[key]; !exists {
				f.files[key] = name
				f.owner[strings.ToLower(name)] = key
			}
			own, ok = f.files[key]
			f.mu.Unlock()
		}
	}
	if ok {
		if sum != "" && f.s.sum(filepath.Join(f.rel, own)) == sum {
			f.mu.Lock()
			f.sums[strings.ToLower(own)] = sum
			f.mu.Unlock()
			return claimResult{name: own, action: placeSkip}, nil
		}
		return claimResult{name: own, action: placeOwn}, nil
	}

	f.mu.Lock()
	defer f.mu.Unlock()
	ext := path.Ext(want)
	stem := strings.TrimSuffix(want, ext)
	for i := 1; ; i++ {
		cand := want
		if i > 1 {
			cand = fmt.Sprintf("%s (%d)%s", stem, i, ext)
		}
		lower, p := strings.ToLower(cand), filepath.Join(f.rel, cand)

		if _, taken := f.owner[lower]; taken {
			have := f.sums[lower]
			if have == "" {
				have = f.s.sum(p)
			}
			if sum != "" && have == sum {
				return claimResult{name: cand, action: placeSkip}, nil
			}
			continue
		}
		_, err := f.s.root.Lstat(p)
		if err == nil {
			if sum != "" && f.s.sum(p) == sum {
				f.record(key, cand, sum)
				return claimResult{name: cand, action: placeSkip, adopted: true}, nil
			}
			continue
		}
		if !errors.Is(err, fs.ErrNotExist) {
			return claimResult{}, err
		}
		placeholder, err := f.s.root.OpenFile(p, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
		if errors.Is(err, fs.ErrExist) {
			continue
		}
		if err != nil {
			return claimResult{}, err
		}
		placeholder.Close()
		f.owner[lower], f.sums[lower] = key, sum
		return claimResult{name: cand, action: placeNew}, nil
	}
}

// record notes that name holds key's file. f.mu must be held.
func (f *folder) record(key, name, sum string) {
	lower := strings.ToLower(name)
	f.files[key], f.owner[lower], f.sums[lower], f.dirty[key] = name, key, sum, name
}

// release undoes a claim whose download failed. A reserved name is freed and
// its empty placeholder removed; an attachment's own earlier file is left alone.
func (f *folder) release(name string, a placement) {
	if a != placeNew {
		return
	}
	f.mu.Lock()
	lower := strings.ToLower(name)
	delete(f.owner, lower)
	delete(f.sums, lower)
	f.mu.Unlock()
	_ = f.s.root.Remove(filepath.Join(f.rel, name))
}

// commit records a finished download in the manifest.
func (f *folder) commit(key, name, sum string) error {
	f.mu.Lock()
	f.record(key, name, sum)
	f.mu.Unlock()
	return f.save()
}

// save merges this run's entries into the manifest on disk.
func (f *folder) save() error {
	f.mu.Lock()
	changed := maps.Clone(f.dirty)
	f.mu.Unlock()

	manifestMu.Lock()
	defer manifestMu.Unlock()
	m := readManifest(f.s.root, f.rel)
	maps.Copy(m, changed)
	return f.s.writeManifest(f.rel, m)
}

// readManifest returns the key to file name map stored in rel. A missing or
// unreadable manifest is an empty one, and entries whose name is not a plain
// file name are ignored.
func readManifest(root *os.Root, rel string) map[string]string {
	out := map[string]string{}
	f, err := root.Open(filepath.Join(rel, manifestName))
	if err != nil {
		return out
	}
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, maxManifestBytes))
	if err != nil {
		return out
	}
	var raw map[string]string
	if json.Unmarshal(b, &raw) != nil {
		return out
	}
	for key, name := range raw {
		if validManifestName(name) {
			out[key] = name
		}
	}
	return out
}

func validManifestName(n string) bool {
	return n != "" && n != "." && n != ".." && n != manifestName && !strings.ContainsAny(n, "/\\:\x00")
}

// writeManifest replaces the manifest in rel atomically.
func (s *fileStore) writeManifest(rel string, m map[string]string) (err error) {
	b, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return err
	}
	tmp, tmpPath, err := s.createTemp(rel)
	if err != nil {
		return err
	}
	defer func() {
		if err != nil {
			tmp.Close()
			_ = s.root.Remove(tmpPath)
		}
	}()
	if _, err = tmp.Write(append(b, '\n')); err != nil {
		return err
	}
	if err = tmp.Close(); err != nil {
		return err
	}
	return s.root.Rename(tmpPath, filepath.Join(rel, manifestName))
}

// fetchTo downloads the stored file of key into the folder as name. The bytes
// are written to a temp file and hashed on the way; the temp file replaces the
// final name atomically only when the transfer completed and, if wantSum is
// set, the md5 matches. A failure leaves nothing behind.
func (c *Client) fetchTo(ctx context.Context, f *folder, name, key, wantSum string) (err error) {
	rc, err := c.File(ctx, key)
	if err != nil {
		return err
	}
	defer rc.Close()

	tmp, tmpPath, err := f.s.createTemp(f.rel)
	if err != nil {
		return err
	}
	defer func() {
		if err != nil {
			tmp.Close()
			_ = f.s.root.Remove(tmpPath)
		}
	}()
	h := md5.New()
	if _, err = io.Copy(io.MultiWriter(tmp, h), rc); err != nil {
		return fmt.Errorf("zotero: download %s: %w", name, err)
	}
	if got := hex.EncodeToString(h.Sum(nil)); wantSum != "" && got != wantSum {
		return fmt.Errorf("zotero: download %s: checksum mismatch (got md5 %s, server has %s)", name, got, wantSum)
	}
	if err = tmp.Close(); err != nil {
		return err
	}
	return f.s.root.Rename(tmpPath, filepath.Join(f.rel, name))
}
