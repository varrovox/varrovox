package library

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"github.com/BurntSushi/toml"

	"github.com/varrovox/varrovox/server/internal/fsutil"
	"github.com/varrovox/varrovox/server/internal/model"
)

var bareKeyRe = regexp.MustCompile(`^[A-Za-z0-9_-]+$`)

// SeedBundledLexicons copies bundled *.toml shared lexicons (e.g. /app/lexicons in Docker)
// into s.LexiconsDir on first boot when s.LexiconsDir is missing or has no *.toml files yet.
// Existing user lexicons and intentional deletions after first boot are never overwritten.
func (s *Service) SeedBundledLexicons(bundledDir string) (int, error) {
	if s.LexiconsDir == "" || bundledDir == "" {
		return 0, nil
	}
	absSrc, err := filepath.Abs(bundledDir)
	if err != nil {
		return 0, err
	}
	absDst, err := filepath.Abs(s.LexiconsDir)
	if err != nil {
		return 0, err
	}
	if absSrc == absDst {
		return 0, nil
	}
	srcEntries, err := os.ReadDir(absSrc)
	if err != nil {
		if os.IsNotExist(err) {
			return 0, nil
		}
		return 0, err
	}
	if dstEntries, err := os.ReadDir(absDst); err == nil {
		for _, e := range dstEntries {
			if !e.IsDir() && strings.HasSuffix(e.Name(), ".toml") {
				return 0, nil
			}
		}
	} else if !os.IsNotExist(err) {
		return 0, err
	}
	var toCopy []string
	for _, e := range srcEntries {
		if !e.IsDir() && strings.HasSuffix(e.Name(), ".toml") {
			toCopy = append(toCopy, e.Name())
		}
	}
	if len(toCopy) == 0 {
		return 0, nil
	}
	if err := os.MkdirAll(absDst, 0o755); err != nil {
		return 0, err
	}
	seeded := 0
	for _, name := range toCopy {
		data, err := os.ReadFile(filepath.Join(absSrc, name))
		if err != nil {
			return seeded, err
		}
		dstPath := filepath.Join(absDst, name)
		f, err := os.OpenFile(dstPath, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o644)
		if err != nil {
			if os.IsExist(err) {
				continue
			}
			return seeded, err
		}
		_, werr := f.Write(data)
		cerr := f.Close()
		if werr != nil {
			return seeded, werr
		}
		if cerr != nil {
			return seeded, cerr
		}
		seeded++
	}
	return seeded, nil
}

func (s *Service) ListSharedLexicons() ([]SharedLexiconSummary, error) {
	entries, err := os.ReadDir(s.LexiconsDir)
	if err != nil {
		if os.IsNotExist(err) {
			return []SharedLexiconSummary{}, nil
		}
		return nil, err
	}
	out := []SharedLexiconSummary{}
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".toml") {
			continue
		}
		name := strings.TrimSuffix(e.Name(), ".toml")
		doc, err := s.ReadLexiconFile(name, filepath.Join(s.LexiconsDir, e.Name()))
		if err != nil {
			continue
		}
		out = append(out, SharedLexiconSummary{Name: name, Lang: doc.Lang, Count: len(doc.Entries)})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, nil
}

func (s *Service) ReadBookLexicon(slug string) (*LexiconDoc, error) {
	dir, err := s.BookDir(slug)
	if err != nil {
		return nil, err
	}
	path := filepath.Join(dir, "lexicon.toml")
	if !fsutil.FileExists(path) {
		cfg, _ := ReadBookToml(filepath.Join(dir, "book.toml"))
		lang := cfg.Lang
		if lang == "" {
			lang = model.DefaultLang
		}
		return &LexiconDoc{Name: slug, Lang: lang, Entries: []LexiconEntry{}}, nil
	}
	return s.ReadLexiconFile(slug, path)
}

func (s *Service) WriteBookLexicon(slug string, doc LexiconDoc) error {
	dir, err := s.BookDir(slug)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	return s.WriteLexiconFile(filepath.Join(dir, "lexicon.toml"), doc)
}

func (s *Service) ReadSharedLexicon(name string) (*LexiconDoc, error) {
	if err := fsutil.ValidateSlug(name); err != nil {
		return nil, err
	}
	return s.ReadLexiconFile(name, filepath.Join(s.LexiconsDir, name+".toml"))
}

func (s *Service) WriteSharedLexicon(name string, doc LexiconDoc) error {
	if err := fsutil.ValidateSlug(name); err != nil {
		return err
	}
	if err := os.MkdirAll(s.LexiconsDir, 0o755); err != nil {
		return err
	}
	return s.WriteLexiconFile(filepath.Join(s.LexiconsDir, name+".toml"), doc)
}

func (s *Service) ReadLexiconFile(name, path string) (*LexiconDoc, error) {
	raw := map[string]any{}
	if _, err := toml.DecodeFile(path, &raw); err != nil {
		return nil, err
	}
	doc := &LexiconDoc{Name: name, Entries: []LexiconEntry{}}
	if l, ok := raw["lang"].(string); ok {
		doc.Lang = l
	}
	keys := make([]string, 0, len(raw))
	for k, v := range raw {
		if k == "lang" {
			continue
		}
		if _, ok := v.(map[string]any); ok {
			keys = append(keys, k)
		}
	}
	sort.Strings(keys)
	for _, k := range keys {
		m := raw[k].(map[string]any)
		e := LexiconEntry{Word: k}
		if v, ok := m["ipa"].(string); ok {
			e.IPAStr = v
		} else if vm, ok := m["ipa"].(map[string]any); ok {
			e.IPA = mapStringString(vm)
		}
		if v, ok := m["ph"].(string); ok {
			e.PHStr = v
		} else if vm, ok := m["ph"].(map[string]any); ok {
			e.PH = mapStringString(vm)
		}
		if v, ok := m["say"].(string); ok {
			e.Say = v
		}
		if v, ok := m["respell"].(string); ok {
			e.Respell = v
		}
		if v, ok := m["example"].(string); ok {
			e.Example = v
		}
		if v, ok := m["note"].(string); ok {
			e.Note = v
		}
		if v, ok := m["case"].(bool); ok {
			e.Case = v
		}
		doc.Entries = append(doc.Entries, e)
	}
	return doc, nil
}

func (s *Service) WriteLexiconFile(path string, doc LexiconDoc) error {
	var b strings.Builder
	if doc.Lang != "" {
		fmt.Fprintf(&b, "lang = %s\n\n", tomlString(doc.Lang))
	}
	// Deduplicate by exact word key (TOML forbids duplicate [word] tables; last wins).
	dedup := make(map[string]LexiconEntry, len(doc.Entries))
	for _, e := range doc.Entries {
		w := strings.TrimSpace(e.Word)
		if w == "" {
			continue
		}
		e.Word = w
		dedup[w] = e
	}
	entries := make([]LexiconEntry, 0, len(dedup))
	for _, e := range dedup {
		entries = append(entries, e)
	}
	sort.Slice(entries, func(i, j int) bool {
		li, lj := strings.ToLower(entries[i].Word), strings.ToLower(entries[j].Word)
		if li != lj {
			return li < lj
		}
		return entries[i].Word < entries[j].Word
	})
	for _, e := range entries {
		fmt.Fprintf(&b, "[%s]\n", tomlKey(e.Word))
		if len(e.IPA) > 0 {
			fmt.Fprintf(&b, "ipa = %s\n", inlineTable(e.IPA))
		} else if e.IPAStr != "" {
			fmt.Fprintf(&b, "ipa = %s\n", tomlString(e.IPAStr))
		}
		if len(e.PH) > 0 {
			fmt.Fprintf(&b, "ph = %s\n", inlineTable(e.PH))
		} else if e.PHStr != "" {
			fmt.Fprintf(&b, "ph = %s\n", tomlString(e.PHStr))
		}
		if e.Say != "" {
			fmt.Fprintf(&b, "say = %s\n", tomlString(e.Say))
		}
		if e.Respell != "" {
			fmt.Fprintf(&b, "respell = %s\n", tomlString(e.Respell))
		}
		if e.Case {
			b.WriteString("case = true\n")
		}
		if e.Example != "" {
			fmt.Fprintf(&b, "example = %s\n", tomlString(e.Example))
		}
		if e.Note != "" {
			fmt.Fprintf(&b, "note = %s\n", tomlString(e.Note))
		}
		b.WriteString("\n")
	}
	return fsutil.AtomicWriteFile(path, []byte(b.String()))
}

func (s *Service) UpsertBookLexiconEntry(slug string, entry LexiconEntry) error {
	doc, err := s.ReadBookLexicon(slug)
	if err != nil {
		return err
	}
	entry.Word = strings.TrimSpace(entry.Word)
	replaced := false
	for i, cur := range doc.Entries {
		exactMatch := cur.Word == entry.Word
		ciMatch := !cur.Case && !entry.Case && strings.EqualFold(cur.Word, entry.Word)
		if exactMatch || ciMatch {
			doc.Entries[i] = entry
			replaced = true
			break
		}
	}
	if !replaced {
		doc.Entries = append(doc.Entries, entry)
	}
	return s.WriteBookLexicon(slug, *doc)
}

func mapStringString(m map[string]any) map[string]string {
	out := map[string]string{}
	for k, v := range m {
		if s, ok := v.(string); ok {
			out[k] = s
		}
	}
	return out
}

// tomlString encodes s as a strictly valid TOML basic string (avoiding Go %q's \xNN / \a / \v).
func tomlString(s string) string {
	var b strings.Builder
	b.Grow(len(s) + 2)
	b.WriteByte('"')
	for _, r := range s {
		switch r {
		case '\\':
			b.WriteString(`\\`)
		case '"':
			b.WriteString(`\"`)
		case '\b':
			b.WriteString(`\b`)
		case '\t':
			b.WriteString(`\t`)
		case '\n':
			b.WriteString(`\n`)
		case '\f':
			b.WriteString(`\f`)
		case '\r':
			b.WriteString(`\r`)
		default:
			if r < 0x20 || r == 0x7f {
				fmt.Fprintf(&b, `\u%04X`, r)
			} else {
				b.WriteRune(r)
			}
		}
	}
	b.WriteByte('"')
	return b.String()
}

func tomlKey(s string) string {
	if bareKeyRe.MatchString(s) {
		return s
	}
	return tomlString(s)
}

func inlineTable(m map[string]string) string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	parts := make([]string, 0, len(keys))
	for _, k := range keys {
		parts = append(parts, fmt.Sprintf("%s = %s", tomlKey(k), tomlString(m[k])))
	}
	return "{ " + strings.Join(parts, ", ") + " }"
}
