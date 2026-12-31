// Package filestore writes downloaded files into an output directory without
// overwriting unrelated files or leaving the directory.
package filestore

import (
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

// Store is an output directory that downloads are written into. Every
// operation goes through an os.Root, so neither a ".." in a name nor a symlink
// inside the directory can lead a write outside it.
type Store struct {
	root *os.Root
	base string // the directory the root was opened on, used for reported paths

	mu      sync.Mutex
	folders map[string]*Folder
}

func OpenStore(dir string) (*Store, error) {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, err
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, err
	}
	return &Store{root: root, base: dir, folders: map[string]*Folder{}}, nil
}

func (s *Store) Close() { _ = s.root.Close() }

func (s *Store) Mkdir(rel string) error { return s.root.MkdirAll(rel, 0o755) }

// Folder returns the state of the directory rel (relative to the store),
// creating the directory and reading its manifest on first use.
func (s *Store) Folder(rel string) (*Folder, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if f, ok := s.folders[rel]; ok {
		return f, nil
	}
	if err := s.Mkdir(rel); err != nil {
		return nil, err
	}
	f := &Folder{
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
func (s *Store) createTemp(rel string) (*os.File, string, error) {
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
func (s *Store) sum(p string) string {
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

// Folder is one directory of a Store: who owns which file name in it.
type Folder struct {
	s   *Store
	rel string

	mu    sync.Mutex
	files map[string]string // attachment key to its file name, from the manifest and this run
	owner map[string]string // lower-cased file name to the key that owns it
	sums  map[string]string // lower-cased file name to the md5 of what it holds, when known
	dirty map[string]string // entries this run changed, merged into the manifest on save
}

// Dir is the path of the folder, built on the directory the store was opened on.
func (f *Folder) Dir() string { return filepath.Join(f.s.base, f.rel) }

// Placement says what a claimed name needs.
type Placement int

const (
	PlaceSkip Placement = iota // the file is already there with the right content
	placeNew                   // a new name, reserved with an empty file
	placeOwn                   // the attachment's own earlier file, to be replaced
)

type ClaimResult struct {
	Name    string
	Action  Placement
	Adopted bool // an unrecorded file with the right content was adopted, so the manifest changed
}

// Claim picks the file name for the attachment key, whose preferred name is
// want and whose md5 is sum ("" when unknown or not comparable).
//
// An attachment seen before gets its own file back, replaced only when the
// content differs. Otherwise the first free variant of want is used: " (2)",
// " (3)" and so on go to names another attachment owns or an unrelated file
// holds, and a file that already has the right content is reused instead of
// duplicated. A new name is reserved with O_EXCL, so concurrent callers, even
// ones with separate stores, are never handed the same name.
func (f *Folder) Claim(key, want, sum string) (ClaimResult, error) {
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
			return ClaimResult{Name: own, Action: PlaceSkip}, nil
		}
		return ClaimResult{Name: own, Action: placeOwn}, nil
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
				return ClaimResult{Name: cand, Action: PlaceSkip}, nil
			}
			continue
		}
		_, err := f.s.root.Lstat(p)
		if err == nil {
			if sum != "" && f.s.sum(p) == sum {
				f.record(key, cand, sum)
				return ClaimResult{Name: cand, Action: PlaceSkip, Adopted: true}, nil
			}
			continue
		}
		if !errors.Is(err, fs.ErrNotExist) {
			return ClaimResult{}, err
		}
		placeholder, err := f.s.root.OpenFile(p, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
		if errors.Is(err, fs.ErrExist) {
			continue
		}
		if err != nil {
			return ClaimResult{}, err
		}
		placeholder.Close()
		f.owner[lower], f.sums[lower] = key, sum
		return ClaimResult{Name: cand, Action: placeNew}, nil
	}
}

// record notes that name holds key's file. f.mu must be held.
func (f *Folder) record(key, name, sum string) {
	lower := strings.ToLower(name)
	f.files[key], f.owner[lower], f.sums[lower], f.dirty[key] = name, key, sum, name
}

// Release undoes a claim whose download failed. A reserved name is freed and
// its empty placeholder removed; an attachment's own earlier file is left alone.
func (f *Folder) Release(name string, a Placement) {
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

// Commit records a finished download in the manifest.
func (f *Folder) Commit(key, name, sum string) error {
	f.mu.Lock()
	f.record(key, name, sum)
	f.mu.Unlock()
	return f.Save()
}

// Save merges this run's entries into the manifest on disk.
func (f *Folder) Save() error {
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
func (s *Store) writeManifest(rel string, m map[string]string) (err error) {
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

// WriteFile stores r in the folder as name. The bytes are written to a temp
// file and hashed on the way; the temp file replaces the final name atomically
// only when the transfer completed and, if wantSum is set, the md5 matches. A
// failure leaves nothing behind.
func (f *Folder) WriteFile(name string, r io.Reader, wantSum string) (err error) {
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
	if _, err = io.Copy(io.MultiWriter(tmp, h), r); err != nil {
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
