package watch

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io/fs"
	"log"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/varrovox/varrovox/server/internal/db"
	"github.com/varrovox/varrovox/server/internal/fsutil"
	"github.com/varrovox/varrovox/server/internal/jobs"
	"github.com/varrovox/varrovox/server/internal/model"
)

type cachedHash struct {
	size    int64
	modNano int64
	count   int
	sha     string
}

// Watcher polls an inbound directory for:
//   - loose ebooks, prose docs, or PDFs (`.epub`, `.azw3`, `.mobi`, `.fb2`, `.docx`, `.md`, `.txt`, `.html`, `.rtf`, `.pdf`) -> `extract`
//   - loose DRM-free audiobooks (`.m4b`, `.mp3`, `.m4a`, `.opus`, `.flac`, etc.) -> `import_audio`
//   - dropped directories containing audio files (standalone audiobook -> `import_audio`)
//     or both an ebook (`.epub`, `.azw3`, `.kf8`, `.mobi`, `.fb2`) and audio files (paired book -> `align`)
//
// Every entry waits for at least one scan tick with unchanged size/file-count before hashing
// and enqueueing so large SMB/rsync/NAS copies never start half-written.
type Watcher struct {
	Dir      string
	Interval time.Duration
	DB       *db.DB
	Jobs     *jobs.Manager

	scanMu    sync.Mutex
	seenSize  map[string]int64
	seenState map[string]dirSig
	hashCache map[string]cachedHash
	stopCh    chan struct{}
	stopOnce  sync.Once
	wg        sync.WaitGroup
}

type dirSig struct {
	totalSize int64
	fileCount int
	maxMod    int64
}

func NewWatcher(dir string, database *db.DB, jm *jobs.Manager) *Watcher {
	return &Watcher{
		Dir:       dir,
		Interval:  10 * time.Second,
		DB:        database,
		Jobs:      jm,
		seenSize:  map[string]int64{},
		seenState: map[string]dirSig{},
		hashCache: map[string]cachedHash{},
		stopCh:    make(chan struct{}),
	}
}

func (w *Watcher) Start() {
	if w.Dir == "" {
		return
	}
	if err := os.MkdirAll(w.Dir, 0o755); err != nil {
		log.Printf("[watch] cannot create watch dir %s: %v", w.Dir, err)
		return
	}
	log.Printf("[watch] watching %s for new EPUBs, audiobooks, and paired book folders", w.Dir)
	w.wg.Add(1)
	go func() {
		defer w.wg.Done()
		w.ScanOnce()
		t := time.NewTicker(w.Interval)
		defer t.Stop()
		for {
			select {
			case <-w.stopCh:
				return
			case <-t.C:
				w.ScanOnce()
			}
		}
	}()
}

func (w *Watcher) Close() {
	w.stopOnce.Do(func() {
		close(w.stopCh)
	})
	w.wg.Wait()
}

// ScanOnce runs one directory scan pass, updating size-stabilization tracking and
// enqueuing any newly stabilized ebooks, audiobooks, or paired folders.
func (w *Watcher) ScanOnce() {
	w.scanMu.Lock()
	defer w.scanMu.Unlock()
	rootResolved, err := filepath.EvalSymlinks(w.Dir)
	if err != nil {
		return
	}
	entries, err := os.ReadDir(rootResolved)
	if err != nil {
		return
	}
	present := make(map[string]bool, len(entries))
	for _, e := range entries {
		name := e.Name()
		if strings.HasPrefix(name, ".") || name == "__MACOSX" {
			continue
		}
		// Never follow symlinks dropped into an inbound watch folder.
		if e.Type()&fs.ModeSymlink != 0 {
			continue
		}
		full := filepath.Join(rootResolved, name)
		if e.IsDir() {
			dirRes, dErr := filepath.EvalSymlinks(full)
			if dErr != nil || !fsutil.PathStrictlyInsideDir(rootResolved, dirRes) {
				continue
			}
			present[full] = true
			w.scanDirectoryEntry(rootResolved, full, name)
			continue
		}
		if ok, iErr := fsutil.IsPathInsideDir(rootResolved, full); iErr != nil || !ok {
			continue
		}

		lower := strings.ToLower(name)
		isEbook := fsutil.IsUploadEbookExt(lower)
		isAudio := fsutil.IsAudioExt(lower)
		if !isEbook && !isAudio {
			continue
		}
		present[full] = true
		info, err := os.Lstat(full)
		if err != nil || !info.Mode().IsRegular() || info.Size() == 0 {
			continue
		}
		size := info.Size()
		modNano := info.ModTime().UnixNano()
		prev, existed := w.seenSize[full]
		w.seenSize[full] = size
		if !existed || prev != size {
			// Wait one tick to ensure large copies finish before hashing/extracting
			delete(w.hashCache, full)
			continue
		}
		var sha string
		if cached, ok := w.hashCache[full]; ok && cached.size == size && cached.modNano == modNano {
			sha = cached.sha
		} else {
			if isEbook {
				sha, err = fsutil.SHA256File(full)
			} else {
				sha, err = fsutil.FastFingerprintFile(full)
			}
			if err != nil {
				continue
			}
			w.hashCache[full] = cachedHash{size: size, modNano: modNano, count: 1, sha: sha}
		}
		seen, err := w.DB.IsWatchSeen(sha)
		if err != nil || seen {
			continue
		}
		if isEbook {
			log.Printf("[watch] discovered new ebook: %s", name)
			if _, err = w.Jobs.Enqueue("", model.JobKindExtract, map[string]any{
				"epub":         full,
				"watch_sha":    sha,
				"source_title": strings.TrimSpace(strings.TrimSuffix(name, filepath.Ext(name))),
			}); err != nil {
				log.Printf("[watch] enqueue extract failed for %s: %v", name, err)
				continue
			}
		} else {
			log.Printf("[watch] discovered new standalone audiobook: %s", name)
			if _, err = w.Jobs.Enqueue("", model.JobKindImportAudio, map[string]any{
				"audio":        []string{full},
				"watch_sha":    sha,
				"watch_name":   name,
				"source_title": strings.TrimSpace(strings.TrimSuffix(name, filepath.Ext(name))),
			}); err != nil {
				log.Printf("[watch] enqueue import_audio failed for %s: %v", name, err)
				continue
			}
		}
		if err := w.DB.MarkWatchSeen(sha, name, ""); err != nil {
			log.Printf("[watch] mark seen failed for %s: %v", name, err)
		}
	}

	for k := range w.seenSize {
		if !present[k] {
			delete(w.seenSize, k)
			delete(w.seenState, k)
			delete(w.hashCache, k)
		}
	}
	for k := range w.seenState {
		if !present[k] {
			delete(w.seenState, k)
			delete(w.hashCache, k)
		}
	}
}

func isLooseDocClutter(path string) bool {
	base := strings.ToLower(strings.TrimSuffix(filepath.Base(path), filepath.Ext(path)))
	switch base {
	case "readme", "read me", "read_me", "license", "licence", "notes", "note", "info", "changelog", "credits", "booklet", "supplemental", "companion":
		return true
	}
	return strings.HasPrefix(base, "readme") || strings.Contains(base, "tracklist")
}

func (w *Watcher) scanDirectoryEntry(rootResolved, dirPath, dirName string) {
	type fileEntry struct {
		path string
		rel  string
		size int64
		mod  int64
	}
	var strictEbooks []fileEntry // .epub, .azw3, .kf8, .mobi, .fb2 (safe to pair with audio!)
	var looseDocs []fileEntry    // .docx, .md, .txt, .html, .rtf, .pdf (excluded from audio folder fingerprints & never auto-paired)
	var audios []fileEntry

	_ = filepath.WalkDir(dirPath, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		base := d.Name()
		if p != dirPath && (strings.HasPrefix(base, ".") || base == "__MACOSX") {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		// Never traverse or ingest symlinks inside a watched subfolder.
		if d.Type()&fs.ModeSymlink != 0 {
			return nil
		}
		if d.IsDir() {
			return nil
		}
		if ok, iErr := fsutil.IsPathInsideDir(rootResolved, p); iErr != nil || !ok {
			return nil
		}
		lower := strings.ToLower(base)
		isStrictEbook := fsutil.IsExternalEbookExt(lower)
		isLooseDoc := !isStrictEbook && fsutil.IsUploadEbookExt(lower)
		isAudio := fsutil.IsAudioExt(lower)
		if !isStrictEbook && !isLooseDoc && !isAudio {
			return nil
		}
		info, err := os.Lstat(p)
		if err != nil || !info.Mode().IsRegular() || info.Size() == 0 {
			return nil
		}
		rel, _ := filepath.Rel(dirPath, p)
		fe := fileEntry{path: p, rel: rel, size: info.Size(), mod: info.ModTime().UnixNano()}
		if isStrictEbook {
			strictEbooks = append(strictEbooks, fe)
		} else if isLooseDoc {
			looseDocs = append(looseDocs, fe)
		} else {
			audios = append(audios, fe)
		}
		return nil
	})

	// Build dirSig and relFiles ONLY from the relevant files for this folder's media type so
	// existing audiobook folders containing README.txt or Booklet.pdf keep identical fingerprints!
	var relevant []fileEntry
	switch {
	case len(strictEbooks) > 0 && len(audios) > 0:
		relevant = append(relevant, strictEbooks...)
		relevant = append(relevant, audios...)
	case len(audios) > 0:
		relevant = append(relevant, audios...)
	case len(strictEbooks) > 0:
		relevant = append(relevant, strictEbooks...)
	case len(looseDocs) > 0:
		relevant = append(relevant, looseDocs...)
	}

	var sig dirSig
	relFiles := make([]string, 0, len(relevant))
	for _, fe := range relevant {
		sig.fileCount++
		sig.totalSize += fe.size
		if fe.mod > sig.maxMod {
			sig.maxMod = fe.mod
		}
		relFiles = append(relFiles, fe.rel)
	}

	if sig.fileCount == 0 {
		delete(w.seenState, dirPath)
		delete(w.seenSize, dirPath)
		delete(w.hashCache, dirPath)
		return
	}

	prev, existed := w.seenState[dirPath]
	w.seenState[dirPath] = sig
	w.seenSize[dirPath] = sig.totalSize
	if !existed || prev != sig {
		// Wait at least one full tick with unchanged file count, total size, and mtime
		delete(w.hashCache, dirPath)
		return
	}

	var sha string
	if cached, ok := w.hashCache[dirPath]; ok && cached.size == sig.totalSize && cached.modNano == sig.maxMod && cached.count == sig.fileCount {
		sha = cached.sha
	} else {
		var err error
		sha, err = fingerprintDir(dirPath, relFiles)
		if err != nil {
			return
		}
		w.hashCache[dirPath] = cachedHash{size: sig.totalSize, modNano: sig.maxMod, count: sig.fileCount, sha: sha}
	}

	seen, err := w.DB.IsWatchSeen(sha)
	if err != nil || seen {
		return
	}

	sortEbooks := func(list []fileEntry) {
		sort.Slice(list, func(i, j int) bool {
			ci, cj := isLooseDocClutter(list[i].path), isLooseDocClutter(list[j].path)
			if ci != cj {
				return !ci
			}
			ri, rj := fsutil.EbookFormatRank(list[i].path), fsutil.EbookFormatRank(list[j].path)
			if ri != rj {
				return ri < rj
			}
			return list[i].path < list[j].path
		})
	}
	sortEbooks(strictEbooks)
	sortEbooks(looseDocs)
	sort.Slice(audios, func(i, j int) bool { return audios[i].path < audios[j].path })
	audioPaths := make([]string, 0, len(audios))
	for _, a := range audios {
		audioPaths = append(audioPaths, a.path)
	}

	switch {
	case len(strictEbooks) > 0 && len(audios) > 0:
		log.Printf("[watch] discovered paired ebook+audiobook folder: %s (%d ebook, %d audio)", dirName, len(strictEbooks), len(audios))
		if _, err := w.Jobs.Enqueue("", model.JobKindAlign, map[string]any{
			"epub":         strictEbooks[0].path,
			"audio":        audioPaths,
			"watch_sha":    sha,
			"watch_name":   dirName,
			"source_title": dirName,
		}); err != nil {
			log.Printf("[watch] enqueue align failed for %s: %v", dirName, err)
			return
		}
	case len(audios) > 0:
		log.Printf("[watch] discovered multi-file audiobook folder: %s (%d files)", dirName, len(audios))
		if _, err := w.Jobs.Enqueue("", model.JobKindImportAudio, map[string]any{
			"audio":        audioPaths,
			"watch_sha":    sha,
			"watch_name":   dirName,
			"source_title": dirName,
		}); err != nil {
			log.Printf("[watch] enqueue import_audio failed for %s: %v", dirName, err)
			return
		}
	case len(strictEbooks) > 0:
		log.Printf("[watch] discovered ebook in folder: %s", dirName)
		if _, err := w.Jobs.Enqueue("", model.JobKindExtract, map[string]any{
			"epub":         strictEbooks[0].path,
			"watch_sha":    sha,
			"source_title": dirName,
		}); err != nil {
			log.Printf("[watch] enqueue extract failed for %s: %v", dirName, err)
			return
		}
	case len(looseDocs) > 0:
		log.Printf("[watch] discovered document in folder: %s", dirName)
		if _, err := w.Jobs.Enqueue("", model.JobKindExtract, map[string]any{
			"epub":         looseDocs[0].path,
			"watch_sha":    sha,
			"source_title": dirName,
		}); err != nil {
			log.Printf("[watch] enqueue extract failed for %s: %v", dirName, err)
			return
		}
	default:
		return
	}

	if err := w.DB.MarkWatchSeen(sha, dirName, ""); err != nil {
		log.Printf("[watch] mark seen failed for %s: %v", dirName, err)
	}
}

func fingerprintDir(dirPath string, relFiles []string) (string, error) {
	sorted := append([]string(nil), relFiles...)
	sort.Strings(sorted)
	h := sha256.New()
	_, _ = fmt.Fprint(h, "dir-v1:")
	for _, rel := range sorted {
		full := filepath.Join(dirPath, rel)
		fp, err := fsutil.FastFingerprintFile(full)
		if err != nil {
			return "", err
		}
		_, _ = fmt.Fprintf(h, "%s=%s;", filepath.ToSlash(rel), fp)
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}
