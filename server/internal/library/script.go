package library

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/varrovox/varrovox/server/internal/fsutil"
)

func chapterSegmentMetadataFromBytes(raw []byte) ([]int, string, []SpineSegRange) {
	if len(raw) == 0 {
		return nil, "", nil
	}
	rangesBySpine := map[int]*SpineSegRange{}
	firstSegID := ""
	for _, bm := range segIDBracketRe.FindAllSubmatch(raw, -1) {
		for _, im := range segIDItemRe.FindAllSubmatch(bm[1], -1) {
			var sp, seq int
			if _, err := fmt.Sscanf(string(im[1]), "%d", &sp); err != nil {
				continue
			}
			if _, err := fmt.Sscanf(string(im[2]), "%d", &seq); err != nil {
				continue
			}
			if firstSegID == "" {
				firstSegID = string(im[0])
			}
			r, ok := rangesBySpine[sp]
			if !ok {
				rangesBySpine[sp] = &SpineSegRange{Spine: sp, FirstSeq: seq, LastSeq: seq}
			} else {
				if seq < r.FirstSeq {
					r.FirstSeq = seq
				}
				if seq > r.LastSeq {
					r.LastSeq = seq
				}
			}
		}
	}
	if len(rangesBySpine) == 0 {
		return nil, "", nil
	}
	spines := make([]int, 0, len(rangesBySpine))
	for sp := range rangesBySpine {
		spines = append(spines, sp)
	}
	sort.Ints(spines)
	ranges := make([]SpineSegRange, 0, len(spines))
	for _, sp := range spines {
		ranges = append(ranges, *rangesBySpine[sp])
	}
	return spines, firstSegID, ranges
}

func (s *Service) ReadChapterScript(slug, chapterFile string) (*ChapterScriptView, error) {
	if err := fsutil.ValidateSlug(chapterFile); err != nil {
		return nil, err
	}
	dir, err := s.BookDir(slug)
	if err != nil {
		return nil, err
	}
	scriptBytes, err := os.ReadFile(filepath.Join(dir, "script", chapterFile))
	if err != nil {
		return nil, err
	}
	sourceBytes, _ := os.ReadFile(filepath.Join(dir, "source", chapterFile))

	srcLines := parseIDLines(string(sourceBytes))
	scrLines := parseIDLines(string(scriptBytes))
	scrByID := map[string]parsedLine{}
	for _, l := range scrLines {
		if l.segID != "" {
			scrByID[l.segID] = l
		}
	}

	view := &ChapterScriptView{
		ChapterFile: chapterFile,
		RawScript:   string(scriptBytes),
		Sentences:   []ScriptSentence{},
	}

	seenIDs := map[string]bool{}
	for _, sl := range srcLines {
		if sl.segID == "" {
			continue
		}
		seenIDs[sl.segID] = true
		if cur, ok := scrByID[sl.segID]; ok {
			view.Sentences = append(view.Sentences, ScriptSentence{
				SegID:      sl.segID,
				Kind:       cur.kind,
				SourceText: sl.text,
				ScriptText: cur.text,
				Skipped:    false,
				Modified:   cur.text != sl.text,
			})
		} else {
			view.Sentences = append(view.Sentences, ScriptSentence{
				SegID:      sl.segID,
				Kind:       sl.kind,
				SourceText: sl.text,
				ScriptText: "",
				Skipped:    true,
				Modified:   true,
			})
		}
	}
	for _, cl := range scrLines {
		if cl.segID == "" {
			view.Sentences = append(view.Sentences, ScriptSentence{
				Kind:       cl.kind,
				ScriptText: cl.text,
				SpokenOnly: true,
			})
		} else if !seenIDs[cl.segID] {
			view.Sentences = append(view.Sentences, ScriptSentence{
				SegID:      cl.segID,
				Kind:       cl.kind,
				ScriptText: cl.text,
				Modified:   true,
			})
		}
	}
	return view, nil
}

// lineSegTagSpan returns the byte indices [start, end) of the leading [id1,id2,...] anchor
// on a script line (after optional #, ##, > prefix) and the list of IDs inside it.
func lineSegTagSpan(line string) (int, int, []string, bool) {
	i := 0
	for i < len(line) && (line[i] == ' ' || line[i] == '\t') {
		i++
	}
	if i < len(line) && (line[i] == '#' || line[i] == '>') {
		ch := line[i]
		for i < len(line) && line[i] == ch {
			i++
		}
		for i < len(line) && (line[i] == ' ' || line[i] == '\t') {
			i++
		}
	}
	m := segIDPrefixRe.FindStringSubmatchIndex(line[i:])
	if m == nil {
		return 0, 0, nil, false
	}
	ids := strings.Split(line[i+m[2]:i+m[3]], ",")
	closeBracket := i + m[3] + 1
	return i + m[0], closeBracket, ids, true
}

func lineHasSegID(line, target string) (int, int, bool) {
	s, e, ids, ok := lineSegTagSpan(line)
	if !ok {
		return 0, 0, false
	}
	for _, id := range ids {
		if id == target {
			return s, e, true
		}
	}
	return 0, 0, false
}

func (s *Service) PatchChapterScript(slug, chapterFile string, patch SentencePatch) (*ChapterScriptView, error) {
	if err := fsutil.ValidateSlug(chapterFile); err != nil || !strings.HasSuffix(strings.ToLower(chapterFile), ".md") {
		return nil, fmt.Errorf("invalid chapter script file %q", chapterFile)
	}
	dir, err := s.BookDir(slug)
	if err != nil {
		return nil, err
	}
	scriptPath := filepath.Join(dir, "script", chapterFile)
	if patch.Raw != "" {
		if !fsutil.FileExists(scriptPath) {
			return nil, fmt.Errorf("script %s not found", chapterFile)
		}
		if err := fsutil.AtomicWriteFile(scriptPath, []byte(patch.Raw)); err != nil {
			return nil, err
		}
		return s.ReadChapterScript(slug, chapterFile)
	}
	if patch.SegID == "" {
		return nil, fmt.Errorf("seg_id or raw is required")
	}

	rawBytes, err := os.ReadFile(scriptPath)
	if err != nil {
		return nil, err
	}
	lines := strings.Split(string(rawBytes), "\n")

	if patch.Restore {
		srcBytes, err := os.ReadFile(filepath.Join(dir, "source", chapterFile))
		if err != nil {
			return nil, err
		}
		srcLines := strings.Split(string(srcBytes), "\n")
		srcIdx := -1
		for i, ln := range srcLines {
			if _, _, ok := lineHasSegID(ln, patch.SegID); ok {
				srcIdx = i
				break
			}
		}
		if srcIdx == -1 {
			return nil, fmt.Errorf("segment %s not found in source", patch.SegID)
		}
		srcLine := srcLines[srcIdx]
		found := false
		for i, ln := range lines {
			if _, _, ok := lineHasSegID(ln, patch.SegID); ok {
				lines[i] = srcLine
				found = true
				break
			}
		}
		if !found {
			insertAt := -1
			for k := srcIdx - 1; k >= 0 && insertAt == -1; k-- {
				if _, _, ids, ok := lineSegTagSpan(srcLines[k]); ok && len(ids) > 0 {
					for i, ln := range lines {
						if _, _, hit := lineHasSegID(ln, ids[0]); hit {
							insertAt = i + 1
							break
						}
					}
				}
			}
			if insertAt == -1 {
				for k := srcIdx + 1; k < len(srcLines) && insertAt == -1; k++ {
					if _, _, ids, ok := lineSegTagSpan(srcLines[k]); ok && len(ids) > 0 {
						for i, ln := range lines {
							if _, _, hit := lineHasSegID(ln, ids[0]); hit {
								insertAt = i
								break
							}
						}
					}
				}
			}
			if insertAt >= 0 && insertAt <= len(lines) {
				lines = append(lines[:insertAt], append([]string{srcLine}, lines[insertAt:]...)...)
			} else {
				lines = append(lines, "", srcLine)
			}
		}
		if err := fsutil.AtomicWriteFile(scriptPath, []byte(strings.Join(lines, "\n"))); err != nil {
			return nil, err
		}
		return s.ReadChapterScript(slug, chapterFile)
	}

	foundIdx := -1
	tagEnd := 0
	for i, ln := range lines {
		if _, endPos, ok := lineHasSegID(ln, patch.SegID); ok {
			foundIdx = i
			tagEnd = endPos
			break
		}
	}
	if foundIdx == -1 {
		return nil, fmt.Errorf("segment %s not found in script %s", patch.SegID, chapterFile)
	}

	if patch.Skip {
		lines = append(lines[:foundIdx], lines[foundIdx+1:]...)
	} else {
		prefix := lines[foundIdx][:tagEnd]
		cleanText := strings.TrimSpace(strings.NewReplacer("\r\n", " ", "\n", " ", "\r", " ").Replace(patch.Text))
		lines[foundIdx] = prefix + " " + cleanText
	}
	if err := fsutil.AtomicWriteFile(scriptPath, []byte(strings.Join(lines, "\n"))); err != nil {
		return nil, err
	}
	return s.ReadChapterScript(slug, chapterFile)
}

type parsedLine struct {
	segID string
	kind  string
	text  string
}

func parseIDLines(md string) []parsedLine {
	out := []parsedLine{}
	for _, raw := range strings.Split(md, "\n") {
		ln := strings.TrimSpace(raw)
		if ln == "" || strings.HasPrefix(ln, "<!--") || ln == "---" || ln == "***" {
			continue
		}
		kind := "para"
		body := ln
		if strings.HasPrefix(ln, "##") {
			kind = "subheading"
			body = strings.TrimSpace(strings.TrimLeft(ln, "#"))
		} else if strings.HasPrefix(ln, "#") {
			kind = "heading"
			body = strings.TrimSpace(strings.TrimLeft(ln, "#"))
		} else if strings.HasPrefix(ln, ">") {
			kind = "caption"
			body = strings.TrimSpace(strings.TrimPrefix(ln, ">"))
		}
		if m := segIDPrefixRe.FindStringSubmatchIndex(body); m != nil {
			id := strings.Split(body[m[2]:m[3]], ",")[0]
			out = append(out, parsedLine{segID: id, kind: kind, text: strings.TrimSpace(body[m[1]:])})
		} else {
			out = append(out, parsedLine{kind: kind, text: body})
		}
	}
	return out
}
