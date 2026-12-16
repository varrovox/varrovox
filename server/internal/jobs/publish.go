package jobs

import (
	"log"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/varrovox/varrovox/server/internal/db"
	"github.com/varrovox/varrovox/server/internal/fsutil"
	"github.com/varrovox/varrovox/server/internal/model"
)

// BumpPublishGen increments a per-book monotonic generation counter whenever audio or M4B
// metadata changes so an in-flight package job never clears stale=true for a newer edit.
func (m *Manager) BumpPublishGen(slug string) uint64 {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.publishGen[slug]++
	return m.publishGen[slug]
}

func (m *Manager) PublishGen(slug string) uint64 {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.publishGen[slug]
}

func (m *Manager) IsAutoPublishM4B() bool {
	if m.Lib != nil {
		return m.Lib.IsAutoPublishM4BEnabled(m.AutoPublishM4BDefault)
	}
	return m.AutoPublishM4BDefault
}

func (m *Manager) CancelRepublishTimer(slug string) {
	m.mu.Lock()
	if t, ok := m.republishTimers[slug]; ok {
		t.Stop()
		delete(m.republishTimers, slug)
	}
	delete(m.pendingRepublish, slug)
	m.mu.Unlock()
}

// HasScheduledRepublish reports whether a debounced or queued M4B republish is pending for slug.
func (m *Manager) HasScheduledRepublish(slug string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	_, hasTimer := m.republishTimers[slug]
	return hasTimer || m.pendingRepublish[slug]
}

// ScheduleRepublishM4B schedules (or resets) a debounced M4B republish job after hot-fix renders.
// If another render/package job is still active when the debounce fires, the slug is queued in
// pendingRepublish and triggered immediately when the active job finishes (no polling timers).
func (m *Manager) ScheduleRepublishM4B(slug string) {
	if slug == "" || m.shuttingDown.Load() {
		return
	}
	delay := m.HotfixPublishDebounce
	if delay <= 0 {
		delay = 2 * time.Minute
	}
	m.mu.Lock()
	if m.shuttingDown.Load() {
		m.mu.Unlock()
		return
	}
	if prev, ok := m.republishTimers[slug]; ok {
		prev.Stop()
	}
	var self *time.Timer
	self = time.AfterFunc(delay, func() {
		m.mu.Lock()
		cur, ok := m.republishTimers[slug]
		if !ok || cur != self || m.shuttingDown.Load() {
			m.mu.Unlock()
			return
		}
		delete(m.republishTimers, slug)
		m.wg.Add(1)
		m.mu.Unlock()
		defer m.wg.Done()

		m.tryEnqueueRepublish(slug)
	})
	m.republishTimers[slug] = self
	m.mu.Unlock()
}

func (m *Manager) tryEnqueueRepublish(slug string) {
	if slug == "" || m.shuttingDown.Load() || m.DB == nil || m.Lib == nil || !m.Lib.HasActiveM4BPublishDir() {
		return
	}
	pub, err := m.DB.GetPublishedExport(slug, "m4b")
	if err != nil || pub == nil || !pub.Stale {
		return
	}
	// If the user manually deleted the published M4B from Plex/ABS, prune the dead row and do not resurrect it.
	if !m.Lib.IsPathInsidePublishDir(pub.DestPath) {
		_ = m.DB.DeletePublishedExport(slug, "m4b")
		return
	}
	if active, err := m.DB.HasActiveJobKindForSlug(slug, model.JobKindRender, model.JobKindPackage); err == nil && active {
		m.mu.Lock()
		if !m.shuttingDown.Load() {
			m.pendingRepublish[slug] = true
		}
		m.mu.Unlock()
		return
	}
	if _, err := m.Enqueue(slug, model.JobKindPackage, map[string]any{
		"m4b":       true,
		"mp3":       false,
		"readaloud": false,
		"publish":   true,
	}); err != nil {
		log.Printf("[jobs] debounced M4B republish enqueue failed for %s: %v", slug, err)
	}
}

func (m *Manager) flushPendingRepublish(slug string) {
	if slug == "" || m.shuttingDown.Load() {
		return
	}
	m.mu.Lock()
	pending := m.pendingRepublish[slug]
	if pending {
		delete(m.pendingRepublish, slug)
	}
	m.mu.Unlock()
	if pending {
		m.tryEnqueueRepublish(slug)
	}
}

// cleanupSupersededPublishedM4B removes a previously published Varrovox-owned M4B after a
// rename/metadata update publishes to a new path, verifying ownership and publish-root containment
// so unrelated human audiobooks can never be deleted.
func (m *Manager) cleanupSupersededPublishedM4B(slug string, prev *db.PublishedExportRow, probeFn func(string) (string, error)) {
	if m.Lib == nil || prev == nil || prev.DestPath == "" {
		return
	}
	pubRoot := m.Lib.PublishRootForPath(prev.DestPath)
	if pubRoot == "" || !m.Lib.IsPathInsidePublishDir(prev.DestPath) {
		return
	}
	st, err := os.Lstat(prev.DestPath)
	if err != nil || st.IsDir() || (st.Mode()&os.ModeSymlink != 0) {
		return
	}
	owned := false
	if probeFn != nil {
		if tagSlug, pErr := probeFn(prev.DestPath); pErr == nil && strings.TrimSpace(tagSlug) != "" {
			owned = strings.TrimSpace(tagSlug) == slug
		}
	}
	if !owned && prev.FastFingerprint != "" {
		if curFP, fErr := fsutil.FastFingerprintFile(prev.DestPath); fErr == nil && curFP == prev.FastFingerprint {
			owned = true
		}
	}
	if !owned {
		return
	}
	if err := os.Remove(prev.DestPath); err != nil {
		return
	}
	cur := filepath.Dir(prev.DestPath)
	for i := 0; i < 3; i++ {
		if fsutil.SameFileOrPath(cur, pubRoot) {
			break
		}
		if err := os.Remove(cur); err != nil {
			break
		}
		cur = filepath.Dir(cur)
	}
}
