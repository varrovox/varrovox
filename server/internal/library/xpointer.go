package library

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"encoding/xml"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/varrovox/varrovox/server/internal/db"
)

type segmentsDoc struct {
	Spine []struct {
		Index     int    `json:"index"`
		ID        string `json:"id"`
		Href      string `json:"href"`
		MediaType string `json:"media_type"`
	} `json:"spine"`
	Segments []segmentEntry `json:"segments"`
}

type segmentEntry struct {
	ID             string `json:"id"`
	SpineIndex     int    `json:"spine_index"`
	SpineHref      string `json:"spine_href"`
	BlockIndex     int    `json:"block_index"`
	ParagraphIndex int    `json:"paragraph_index"`
	Kind           string `json:"kind"`
	Text           string `json:"text"`
}

func (s *Service) loadSegmentsDoc(slug string) (*segmentsDoc, error) {
	dir, err := s.BookDir(slug)
	if err != nil {
		return nil, err
	}
	raw, err := os.ReadFile(filepath.Join(dir, "segments.json"))
	if err != nil {
		return nil, err
	}
	var doc segmentsDoc
	if err := json.Unmarshal(raw, &doc); err != nil {
		return nil, err
	}
	return &doc, nil
}

func normalizeMatchText(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	lastSpace := true
	for _, r := range strings.ToLower(s) {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			b.WriteRune(r)
			lastSpace = false
		} else if !lastSpace {
			b.WriteByte(' ')
			lastSpace = true
		}
	}
	return strings.TrimSpace(b.String())
}

// isSegmentBlockTag matches varrovox/segment.py's BLOCK_TAGS.
func isSegmentBlockTag(tag string) bool {
	switch tag {
	case "p", "div", "h1", "h2", "h3", "h4", "h5", "h6",
		"li", "blockquote", "figcaption", "pre", "td", "th", "caption", "dt", "dd":
		return true
	}
	return false
}

// domNode represents either an XHTML element or a text node inside <body>,
// preserving exact document order and sibling numbering for crengine XPointers.
type domNode struct {
	isText          bool
	tag             string
	id              string
	sameIndex       int // 1-based index among siblings of same tag (or among text siblings)
	siblingCount    int // total siblings of same tag (or total text siblings)
	hasSegBlockDesc bool
	parent          *domNode
	children        []*domNode
	text            string // raw text when isText == true
}

func (n *domNode) isLeafSegBlock() bool {
	return !n.isText && isSegmentBlockTag(n.tag) && !n.hasSegBlockDesc
}

// canonPath returns a canonical 1-based explicit path from <body> (e.g. "div[1]/p[80]")
// used to match elements 1-to-1 between original.epub and segmented xhtml/.
func (n *domNode) canonPath() string {
	var parts []string
	for cur := n; cur != nil && cur.parent != nil; cur = cur.parent {
		if cur.isText {
			parts = append(parts, fmt.Sprintf("text()[%d]", cur.sameIndex))
		} else {
			parts = append(parts, fmt.Sprintf("%s[%d]", cur.tag, cur.sameIndex))
		}
	}
	for i, j := 0, len(parts)-1; i < j; i, j = i+1, j-1 {
		parts[i], parts[j] = parts[j], parts[i]
	}
	return strings.Join(parts, "/")
}

// crenginePath returns a crengine-compatible relative XPointer path from <body>
// (e.g. "div/p[80]" or "div/p[80]/span/text()[2]").
func (n *domNode) crenginePath() string {
	var parts []string
	for cur := n; cur != nil && cur.parent != nil; cur = cur.parent {
		if cur.isText {
			if cur.siblingCount > 1 {
				parts = append(parts, fmt.Sprintf("text()[%d]", cur.sameIndex))
			} else {
				parts = append(parts, "text()")
			}
		} else {
			if cur.siblingCount > 1 {
				parts = append(parts, fmt.Sprintf("%s[%d]", cur.tag, cur.sameIndex))
			} else {
				parts = append(parts, cur.tag)
			}
		}
	}
	for i, j := 0, len(parts)-1; i < j; i, j = i+1, j-1 {
		parts[i], parts[j] = parts[j], parts[i]
	}
	return strings.Join(parts, "/")
}

func (n *domNode) fullText() string {
	var b strings.Builder
	var walk func(cur *domNode)
	walk = func(cur *domNode) {
		if cur.isText {
			b.WriteString(cur.text)
			return
		}
		for _, ch := range cur.children {
			walk(ch)
		}
	}
	walk(n)
	return b.String()
}

func (n *domNode) hasNonSpaceText() bool {
	if n.isText {
		return strings.TrimSpace(n.text) != ""
	}
	for _, ch := range n.children {
		if ch.hasNonSpaceText() {
			return true
		}
	}
	return false
}

func parseBodyDOM(raw []byte) *domNode {
	dec := xml.NewDecoder(bytes.NewReader(raw))
	dec.Strict = false
	dec.AutoClose = xml.HTMLAutoClose
	dec.Entity = xml.HTMLEntity

	var bodyRoot *domNode
	var stack []*domNode

	for {
		tok, err := dec.Token()
		if err != nil {
			break
		}
		switch t := tok.(type) {
		case xml.StartElement:
			tag := strings.ToLower(t.Name.Local)
			if bodyRoot == nil {
				if tag == "body" {
					bodyRoot = &domNode{tag: "body", sameIndex: 1, siblingCount: 1}
					stack = []*domNode{bodyRoot}
				}
				continue
			}
			var idAttr string
			for _, attr := range t.Attr {
				if strings.EqualFold(attr.Name.Local, "id") {
					idAttr = attr.Value
					break
				}
			}
			parent := stack[len(stack)-1]
			node := &domNode{
				tag:    tag,
				id:     idAttr,
				parent: parent,
			}
			parent.children = append(parent.children, node)
			stack = append(stack, node)
		case xml.EndElement:
			if bodyRoot == nil || len(stack) == 0 {
				continue
			}
			tag := strings.ToLower(t.Name.Local)
			for i := len(stack) - 1; i >= 0; i-- {
				if stack[i].tag == tag {
					stack = stack[:i]
					break
				}
			}
			if len(stack) == 0 {
				finalizeBodyDOM(bodyRoot)
				return bodyRoot
			}
		case xml.CharData:
			if len(stack) == 0 {
				continue
			}
			s := string(t)
			if s == "" {
				continue
			}
			parent := stack[len(stack)-1]
			// Coalesce adjacent CharData tokens (e.g. around decoded HTML entities)
			// into a single text node matching crengine's DOM.
			if n := len(parent.children); n > 0 && parent.children[n-1].isText {
				parent.children[n-1].text += s
			} else {
				parent.children = append(parent.children, &domNode{
					isText: true,
					parent: parent,
					text:   s,
				})
			}
		}
	}
	if bodyRoot != nil {
		finalizeBodyDOM(bodyRoot)
	}
	return bodyRoot
}

// finalizeBodyDOM marks container blocks, prunes inter-block whitespace text nodes
// (matching crengine's HTML parser), and assigns 1-based sibling indices & totals.
func finalizeBodyDOM(bodyRoot *domNode) {
	var markBlocks func(n *domNode) bool
	markBlocks = func(n *domNode) bool {
		if n.isText {
			return false
		}
		childHas := false
		for _, ch := range n.children {
			if markBlocks(ch) {
				childHas = true
			}
		}
		n.hasSegBlockDesc = childHas
		return childHas || isSegmentBlockTag(n.tag)
	}
	markBlocks(bodyRoot)

	var indexNode func(n *domNode)
	indexNode = func(n *domNode) {
		if n.isText {
			return
		}
		// Drop pure-whitespace text nodes between block children (crengine strips these).
		if n == bodyRoot || n.hasSegBlockDesc {
			kept := n.children[:0]
			for _, ch := range n.children {
				if ch.isText && strings.TrimSpace(ch.text) == "" {
					continue
				}
				kept = append(kept, ch)
			}
			n.children = kept
		}
		tagCounts := map[string]int{}
		textCount := 0
		for _, ch := range n.children {
			if ch.isText {
				textCount++
				ch.sameIndex = textCount
			} else {
				tagCounts[ch.tag]++
				ch.sameIndex = tagCounts[ch.tag]
			}
		}
		for _, ch := range n.children {
			if ch.isText {
				ch.siblingCount = textCount
			} else {
				ch.siblingCount = tagCounts[ch.tag]
				indexNode(ch)
			}
		}
	}
	indexNode(bodyRoot)
}

type wsCollapser struct {
	count      int
	inSpace    bool
	hasEmitted bool
}

func (c *wsCollapser) advance(s string) {
	for _, r := range s {
		if unicode.IsSpace(r) {
			if c.hasEmitted && !c.inSpace {
				c.count++
				c.inSpace = true
			}
		} else {
			c.count++
			c.inSpace = false
			c.hasEmitted = true
		}
	}
}

func (c *wsCollapser) advanceRunes(s string, maxRunes int) {
	if maxRunes <= 0 {
		return
	}
	seen := 0
	for _, r := range s {
		if seen >= maxRunes {
			break
		}
		seen++
		if unicode.IsSpace(r) {
			if c.hasEmitted && !c.inSpace {
				c.count++
				c.inSpace = true
			}
		} else {
			c.count++
			c.inSpace = false
			c.hasEmitted = true
		}
	}
}

// collapsedOffsetInBlock computes the collapsed-whitespace rune offset of (target, textRuneOff)
// relative to the start of ancestor block `blk`.
func collapsedOffsetInBlock(blk, target *domNode, textRuneOff int) int {
	if blk == nil || target == nil || blk == target {
		return 0
	}
	var c wsCollapser
	found := false
	var walk func(n *domNode)
	walk = func(n *domNode) {
		if found {
			return
		}
		if n == target {
			if n.isText && textRuneOff > 0 {
				c.advanceRunes(n.text, textRuneOff)
			}
			found = true
			return
		}
		if n.isText {
			c.advance(n.text)
			return
		}
		for _, ch := range n.children {
			walk(ch)
			if found {
				return
			}
		}
	}
	walk(blk)
	return c.count
}

// findTextPointAtCollapsedOffset locates the text node and raw rune offset inside `blk`
// corresponding to `targetOffset` collapsed-whitespace runes from the start of `blk`.
func findTextPointAtCollapsedOffset(blk *domNode, targetOffset int) (*domNode, int) {
	if blk == nil || targetOffset <= 0 {
		return nil, 0
	}
	var c wsCollapser
	var hitNode *domNode
	hitOff := 0
	var walk func(n *domNode)
	walk = func(n *domNode) {
		if hitNode != nil {
			return
		}
		if n.isText {
			runeIdx := 0
			for _, r := range n.text {
				if !unicode.IsSpace(r) && c.count >= targetOffset {
					hitNode = n
					hitOff = runeIdx
					return
				}
				if unicode.IsSpace(r) {
					if c.hasEmitted && !c.inSpace {
						c.count++
						c.inSpace = true
					}
				} else {
					c.count++
					c.inSpace = false
					c.hasEmitted = true
				}
				runeIdx++
			}
			return
		}
		for _, ch := range n.children {
			walk(ch)
			if hitNode != nil {
				return
			}
		}
	}
	walk(blk)
	return hitNode, hitOff
}

// nextTextNodeFrom finds the first text node with non-whitespace content at or after `start`
// in document order (searching descendants of `start`, then following siblings up the tree).
func nextTextNodeFrom(start *domNode) *domNode {
	if start == nil {
		return nil
	}
	var firstTextIn func(n *domNode) *domNode
	firstTextIn = func(n *domNode) *domNode {
		if n.isText {
			if strings.TrimSpace(n.text) != "" {
				return n
			}
			return nil
		}
		for _, ch := range n.children {
			if hit := firstTextIn(ch); hit != nil {
				return hit
			}
		}
		return nil
	}
	if hit := firstTextIn(start); hit != nil {
		return hit
	}
	for cur := start; cur != nil && cur.parent != nil; cur = cur.parent {
		p := cur.parent
		after := false
		for _, sib := range p.children {
			if after {
				if hit := firstTextIn(sib); hit != nil {
					return hit
				}
			} else if sib == cur {
				after = true
			}
		}
	}
	return nil
}

// prevTextNodeBefore finds the last text node with non-whitespace content before `start`
// in document order (used when an XPointer lands on a trailing anchor after the final paragraph).
func prevTextNodeBefore(start *domNode) *domNode {
	if start == nil {
		return nil
	}
	var lastTextIn func(n *domNode) *domNode
	lastTextIn = func(n *domNode) *domNode {
		if n.isText {
			if strings.TrimSpace(n.text) != "" {
				return n
			}
			return nil
		}
		for i := len(n.children) - 1; i >= 0; i-- {
			if hit := lastTextIn(n.children[i]); hit != nil {
				return hit
			}
		}
		return nil
	}
	for cur := start; cur != nil && cur.parent != nil; cur = cur.parent {
		p := cur.parent
		idx := -1
		for i, sib := range p.children {
			if sib == cur {
				idx = i
				break
			}
		}
		for i := idx - 1; i >= 0; i-- {
			if hit := lastTextIn(p.children[i]); hit != nil {
				return hit
			}
		}
	}
	return nil
}

// nearestSegmentBlock returns the nearest ancestor (or self) matching Varrovox's segment block tags.
func nearestSegmentBlock(n *domNode) *domNode {
	for cur := n; cur != nil; cur = cur.parent {
		if !cur.isText && isSegmentBlockTag(cur.tag) {
			return cur
		}
	}
	return nil
}

// findElemByCanonPath looks up an element inside `body` using a canonPath like "div[1]/p[80]".
func findElemByCanonPath(body *domNode, path string) *domNode {
	if body == nil || path == "" {
		return body
	}
	cur := body
	for _, step := range strings.Split(path, "/") {
		if step == "" {
			continue
		}
		sm := xpStepRe.FindStringSubmatch(step)
		if sm == nil {
			return nil
		}
		wantTag := strings.ToLower(sm[1])
		wantIdx := 1
		if sm[2] != "" {
			if n, err := strconv.Atoi(sm[2]); err == nil && n >= 1 {
				wantIdx = n
			}
		}
		var next *domNode
		for _, ch := range cur.children {
			if !ch.isText && ch.tag == wantTag && ch.sameIndex == wantIdx {
				next = ch
				break
			}
		}
		if next == nil {
			return nil
		}
		cur = next
	}
	return cur
}

var segSpanIDRe = regexp.MustCompile(`^p\d+-s\d+$`)

func findSpanByID(root *domNode, id string) *domNode {
	if root == nil || id == "" {
		return nil
	}
	var hit *domNode
	var walk func(n *domNode)
	walk = func(n *domNode) {
		if hit != nil || n.isText {
			return
		}
		if n.id == id {
			hit = n
			return
		}
		for _, ch := range n.children {
			walk(ch)
			if hit != nil {
				return
			}
		}
	}
	walk(root)
	return hit
}

type segSpanRange struct {
	id    string
	start int
	end   int
}

// collectBlockSpanRanges collects all <span id="pXXX-sYYYY"> ranges within a segmented block
// in collapsed-whitespace rune coordinates matching collapsedOffsetInBlock.
func collectBlockSpanRanges(blk *domNode) []segSpanRange {
	if blk == nil {
		return nil
	}
	var out []segSpanRange
	var c wsCollapser
	var walk func(n *domNode)
	walk = func(n *domNode) {
		if n.isText {
			c.advance(n.text)
			return
		}
		if n.tag == "span" && segSpanIDRe.MatchString(n.id) {
			start := c.count
			for _, ch := range n.children {
				walk(ch)
			}
			end := c.count
			if c.inSpace && end > start {
				end--
			}
			out = append(out, segSpanRange{id: n.id, start: start, end: end})
			return
		}
		for _, ch := range n.children {
			walk(ch)
		}
	}
	walk(blk)
	return out
}

func pickSpanForOffset(ranges []segSpanRange, offset int) string {
	if len(ranges) == 0 {
		return ""
	}
	if offset <= 0 {
		return ranges[0].id
	}
	for _, r := range ranges {
		if offset >= r.start && offset < r.end {
			return r.id
		}
	}
	// Offset fell on whitespace/gap between spans: pick the first span ending after offset.
	for _, r := range ranges {
		if r.end > offset {
			return r.id
		}
	}
	return ranges[len(ranges)-1].id
}

func readEPUBEntry(epubPath, href string) ([]byte, error) {
	zr, err := zip.OpenReader(epubPath)
	if err != nil {
		return nil, err
	}
	defer zr.Close()
	want := strings.TrimPrefix(filepath.ToSlash(href), "/")
	for _, f := range zr.File {
		if f.Name == want {
			rc, err := f.Open()
			if err != nil {
				return nil, err
			}
			defer rc.Close()
			return io.ReadAll(rc)
		}
	}
	return nil, fmt.Errorf("entry %q not found in %s", href, epubPath)
}

func readSegmentedXHTML(bookDir, spineHref string) ([]byte, error) {
	rel := filepath.Join("xhtml", filepath.FromSlash(strings.TrimPrefix(spineHref, "/")))
	if !isSafeSubpath(bookDir, rel) {
		return nil, fmt.Errorf("unsafe xhtml path %q", spineHref)
	}
	return os.ReadFile(filepath.Join(bookDir, rel))
}

func (s *Service) loadAlignment(slug string) (*AlignmentFile, error) {
	dir, err := s.BookDir(slug)
	if err != nil {
		return nil, err
	}
	raw, err := os.ReadFile(filepath.Join(dir, "out", "alignment.json"))
	if err != nil {
		return nil, err
	}
	var a AlignmentFile
	if err := json.Unmarshal(raw, &a); err != nil {
		return nil, err
	}
	return &a, nil
}

type blockGroup struct {
	blockIndex int
	segs       []segmentEntry
	fullNorm   string
	fullRaw    string
}

func collapseSpace(s string) string {
	return strings.Join(strings.Fields(s), " ")
}

func groupSpineBlocks(segs []segmentEntry, spineIdx int) []blockGroup {
	var groups []blockGroup
	byIdx := map[int]int{}
	for _, seg := range segs {
		if seg.SpineIndex != spineIdx {
			continue
		}
		gi, exists := byIdx[seg.BlockIndex]
		if !exists {
			gi = len(groups)
			byIdx[seg.BlockIndex] = gi
			groups = append(groups, blockGroup{blockIndex: seg.BlockIndex})
		}
		groups[gi].segs = append(groups[gi].segs, seg)
	}
	for i := range groups {
		var b strings.Builder
		for j, seg := range groups[i].segs {
			if j > 0 {
				b.WriteByte(' ')
			}
			b.WriteString(seg.Text)
		}
		joined := b.String()
		groups[i].fullNorm = normalizeMatchText(joined)
		groups[i].fullRaw = collapseSpace(joined)
	}
	return groups
}

func collectLeafTextBlocks(body *domNode) []*domNode {
	var blocks []*domNode
	var walk func(n *domNode)
	walk = func(n *domNode) {
		if n.isText {
			return
		}
		if n.isLeafSegBlock() && n.hasNonSpaceText() {
			blocks = append(blocks, n)
			return
		}
		for _, ch := range n.children {
			walk(ch)
		}
	}
	walk(body)
	return blocks
}

// blockMatchScore scores how closely a block's full normalized text matches another.
// Avoids false positives from short sentences appearing as substrings inside unrelated paragraphs.
func blockMatchScore(a, b string) int {
	if a == "" || b == "" {
		return 0
	}
	if a == b {
		return 10000 + len(a)
	}
	shorter, longer := a, b
	if len(shorter) > len(longer) {
		shorter, longer = longer, shorter
	}
	// Require substantial coverage so a short sentence ("the yips", "it is") never hijacks a long paragraph.
	if strings.Contains(longer, shorter) && len(shorter)*100 >= len(longer)*60 {
		return 5000 + (len(shorter)*1000)/len(longer)
	}
	// Prefix overlap fallback (e.g. footnote numbers stripped from segments.json text)
	aWords := strings.Fields(a)
	bWords := strings.Fields(b)
	if len(aWords) == 0 || len(bWords) == 0 {
		return 0
	}
	bSet := make(map[string]int, len(bWords))
	for _, w := range bWords {
		bSet[w]++
	}
	common := 0
	for _, w := range aWords {
		if bSet[w] > 0 {
			common++
			bSet[w]--
		}
	}
	maxWords := len(aWords)
	if len(bWords) > maxWords {
		maxWords = len(bWords)
	}
	if common*100 >= maxWords*70 {
		return 1000 + (common*1000)/maxWords
	}
	return 0
}

func absInt(x int) int {
	if x < 0 {
		return -x
	}
	return x
}

// ProgressToKoSyncXPointer resolves a Varrovox ProgressRow to a crengine/KOReader EPUB XPointer
// (e.g. "/body/DocFragment[14]/body/div/p[80]" or ".../span/text()[2].14") using xhtml/,
// segments.json, alignment.json, and original.epub.
func (s *Service) ProgressToKoSyncXPointer(slug string, b *db.BookRow, p *db.ProgressRow) string {
	if p == nil {
		return ""
	}
	// If we already have a crengine XPointer stored from KOReader, return it as-is.
	ext := strings.TrimSpace(p.ExternalProgress)
	if strings.HasPrefix(ext, "/body/") || strings.HasPrefix(ext, "/body[") {
		return ext
	}
	segDoc, err := s.loadSegmentsDoc(slug)
	if err != nil || len(segDoc.Segments) == 0 {
		return ""
	}

	// 1. Resolve sentence ID if missing (via alignment.json chapter_file + position_ms)
	sentenceID := strings.TrimSpace(p.SentenceID)
	if sentenceID == "" && p.ChapterFile != "" {
		if align, err := s.loadAlignment(slug); err == nil && align != nil {
			for _, ch := range align.Chapters {
				if ch.File == p.ChapterFile {
					var lastID string
					for _, seg := range ch.Segments {
						if seg.ID != nil && *seg.ID != "" {
							lastID = *seg.ID
							if seg.EndMS >= p.PositionMS {
								sentenceID = *seg.ID
								break
							}
						}
					}
					if sentenceID == "" && lastID != "" {
						sentenceID = lastID
					}
					break
				}
			}
		}
	}

	// 2. Find the matching segment in segments.json
	segIdx := -1
	if sentenceID != "" {
		for i := range segDoc.Segments {
			if segDoc.Segments[i].ID == sentenceID {
				segIdx = i
				break
			}
		}
	}
	if segIdx < 0 {
		pct := db.ProgressToPercentage(b, p)
		segIdx = int(pct * float64(len(segDoc.Segments)-1))
		if segIdx < 0 {
			segIdx = 0
		}
		if segIdx >= len(segDoc.Segments) {
			segIdx = len(segDoc.Segments) - 1
		}
	}
	target := segDoc.Segments[segIdx]
	baseXP := fmt.Sprintf("/body/DocFragment[%d]/body", target.SpineIndex+1)

	dir, err := s.BookDir(slug)
	if err != nil {
		return baseXP
	}
	origEPUB, origErr := s.ResolveOriginalEPUB(slug)
	if origErr != nil {
		return baseXP
	}
	rawOrig, err := readEPUBEntry(origEPUB, target.SpineHref)
	if err != nil {
		return baseXP
	}
	origBody := parseBodyDOM(rawOrig)
	if origBody == nil {
		return baseXP
	}

	var origBlk *domNode
	targetOffset := 0

	// 3. Primary path: resolve exact block & sentence offset directly from segmented xhtml/
	if rawSeg, err := readSegmentedXHTML(dir, target.SpineHref); err == nil {
		if segBody := parseBodyDOM(rawSeg); segBody != nil {
			if span := findSpanByID(segBody, target.ID); span != nil {
				if segBlk := nearestSegmentBlock(span); segBlk != nil {
					origBlk = findElemByCanonPath(origBody, segBlk.canonPath())
					for _, r := range collectBlockSpanRanges(segBlk) {
						if r.id == target.ID {
							targetOffset = r.start
							break
						}
					}
				}
			}
		}
	}

	// 4. Fallback path (when xhtml/ is absent): match full normalized block text with ordinal tie-breaking
	if origBlk == nil {
		groups := groupSpineBlocks(segDoc.Segments, target.SpineIndex)
		var targetGroup *blockGroup
		targetOrd := 0
		for i := range groups {
			if groups[i].blockIndex == target.BlockIndex {
				targetGroup = &groups[i]
				targetOrd = i
				break
			}
		}
		if targetGroup != nil {
			var c wsCollapser
			for i, seg := range targetGroup.segs {
				if i > 0 {
					c.advance(" ")
				}
				if seg.ID == target.ID {
					targetOffset = c.count
					break
				}
				c.advance(seg.Text)
			}
			origBlocks := collectLeafTextBlocks(origBody)
			bestScore := 0
			bestDist := 1 << 30
			for ord, blk := range origBlocks {
				blkTxt := blk.fullText()
				sc := blockMatchScore(normalizeMatchText(blkTxt), targetGroup.fullNorm)
				if sc == 0 && targetGroup.fullNorm == "" && targetGroup.fullRaw != "" && collapseSpace(blkTxt) == targetGroup.fullRaw {
					sc = 5000
				}
				if sc == 0 {
					continue
				}
				dist := absInt(ord - targetOrd)
				if sc > bestScore || (sc == bestScore && dist < bestDist) {
					bestScore = sc
					bestDist = dist
					origBlk = blk
				}
			}
		}
	}

	if origBlk == nil {
		return baseXP
	}

	// For mid-paragraph sentences (offset > 0), point directly to the exact text node & rune offset
	// so KOReader lands on the right page even inside long multi-page paragraphs.
	if targetOffset > 0 {
		if tn, rawOff := findTextPointAtCollapsedOffset(origBlk, targetOffset); tn != nil {
			if rel := tn.crenginePath(); rel != "" {
				return fmt.Sprintf("%s/%s.%d", baseXP, rel, rawOff)
			}
		}
	}
	if rel := origBlk.crenginePath(); rel != "" {
		return baseXP + "/" + rel
	}
	return baseXP
}

var (
	docFragRe  = regexp.MustCompile(`^/body(?:\[\d+\])?/DocFragment(?:\[(\d+)\])?/body(?:\[\d+\])?(?:(/.*)|(\.\d+))?$`)
	xpStepRe   = regexp.MustCompile(`^([A-Za-z0-9_-]+)(?:\[(\d+)\])?$`)
	xpTextRe   = regexp.MustCompile(`^text\(\)(?:\[(\d+)\])?$`)
	xpNodeIdxR = regexp.MustCompile(`^(\d+)$`)
)

// walkCrengineXPointer traverses an original.epub <body> DOM along a crengine XPointer tail
// (including element steps, text()[N], numeric node steps, and trailing .N text/element points).
func walkCrengineXPointer(body *domNode, tail string, bodyPoint string) (node *domNode, textRuneOff int) {
	cur := body
	pointOff := -1
	if bodyPoint != "" {
		if n, err := strconv.Atoi(strings.TrimPrefix(bodyPoint, ".")); err == nil && n >= 0 {
			pointOff = n
		}
	}

	tail = strings.TrimPrefix(tail, "/")
	if tail != "" {
		steps := strings.Split(tail, "/")
		for i, rawStep := range steps {
			if rawStep == "" {
				continue
			}
			// Extract optional trailing ".N" point offset on the final (or any) step
			if dot := strings.LastIndexByte(rawStep, '.'); dot >= 0 {
				suffix := rawStep[dot+1:]
				if n, err := strconv.Atoi(suffix); err == nil && n >= 0 {
					pointOff = n
					rawStep = rawStep[:dot]
				}
			}

			if tm := xpTextRe.FindStringSubmatch(rawStep); tm != nil {
				wantIdx := 1
				if tm[1] != "" {
					if n, err := strconv.Atoi(tm[1]); err == nil && n >= 1 {
						wantIdx = n
					}
				}
				var next, lastText *domNode
				for _, ch := range cur.children {
					if ch.isText {
						lastText = ch
						if ch.sameIndex == wantIdx {
							next = ch
							break
						}
					}
				}
				if next == nil {
					next = lastText
				}
				if next != nil {
					cur = next
				}
				break
			}

			if nm := xpNodeIdxR.FindStringSubmatch(rawStep); nm != nil {
				if idx, err := strconv.Atoi(nm[1]); err == nil && idx >= 1 && idx <= len(cur.children) {
					cur = cur.children[idx-1]
					continue
				}
				break
			}

			sm := xpStepRe.FindStringSubmatch(rawStep)
			if sm == nil {
				break
			}
			wantTag := strings.ToLower(sm[1])
			wantIdx := 1
			if sm[2] != "" {
				if n, err := strconv.Atoi(sm[2]); err == nil && n >= 1 {
					wantIdx = n
				}
			}
			var next *domNode
			for _, ch := range cur.children {
				if !ch.isText && ch.tag == wantTag && ch.sameIndex == wantIdx {
					next = ch
					break
				}
			}
			// crengine V1 compatibility: unwrap single child wrapper if step wasn't found directly
			if next == nil && len(cur.children) == 1 && !cur.children[0].isText {
				for _, ch := range cur.children[0].children {
					if !ch.isText && ch.tag == wantTag && ch.sameIndex == wantIdx {
						next = ch
						break
					}
				}
			}
			if next == nil {
				// Step missed (e.g. minor HTML difference); stay at current container and stop
				if i == len(steps)-1 {
					pointOff = -1
				}
				break
			}
			cur = next
		}
	}

	if pointOff >= 0 {
		if cur.isText {
			nRunes := utf8.RuneCountInString(cur.text)
			if pointOff > nRunes {
				pointOff = nRunes
			}
			return cur, pointOff
		}
		// Element point offset `.N` selects 0-based child N in crengine
		if len(cur.children) > 0 {
			idx := pointOff
			if idx >= len(cur.children) {
				idx = len(cur.children) - 1
			}
			return cur.children[idx], 0
		}
	}
	return cur, 0
}

// resolveXPointerBlock converts a landed DOM node + rune offset into the target segment block
// and collapsed-whitespace rune offset within that block.
func resolveXPointerBlock(body, landed *domNode, textRuneOff int) (blk *domNode, blockOffset int) {
	if landed == nil || body == nil {
		return nil, 0
	}

	// Case 1: Landed directly on a text node -> anchor to its enclosing segment block.
	if landed.isText {
		if blk := nearestSegmentBlock(landed); blk != nil {
			return blk, collapsedOffsetInBlock(blk, landed, textRuneOff)
		}
	}

	// Case 2: Landed on a leaf segment block itself (e.g. /div/p[80] or /div/h1).
	if landed.isLeafSegBlock() && landed.hasNonSpaceText() {
		return landed, 0
	}

	// Case 3: Landed on an inline element (or anchor like <a id="page_84"/>) INSIDE a leaf block.
	if !landed.isText && landed != body {
		if enc := nearestSegmentBlock(landed.parent); enc != nil && enc.isLeafSegBlock() && enc.hasNonSpaceText() {
			return enc, collapsedOffsetInBlock(enc, landed, 0)
		}
	}

	// Case 4: Landed on a container (body, div) or empty element outside a leaf block
	// (e.g. <a id="O600000017"/> at top of chapter or <a id="page_90"/> between paragraphs).
	// Advance forward in document order to the first text node at or after this position.
	if nextTxt := nextTextNodeFrom(landed); nextTxt != nil {
		if blk := nearestSegmentBlock(nextTxt); blk != nil {
			return blk, collapsedOffsetInBlock(blk, nextTxt, 0)
		}
	}
	// Trailing anchor after the last paragraph in the fragment: step back to the last text node.
	if prevTxt := prevTextNodeBefore(landed); prevTxt != nil {
		if blk := nearestSegmentBlock(prevTxt); blk != nil {
			return blk, collapsedOffsetInBlock(blk, prevTxt, utf8.RuneCountInString(prevTxt.text))
		}
	}
	return nil, 0
}

func scriptContainsSentenceID(raw []byte, sentenceID string) bool {
	if sentenceID == "" {
		return false
	}
	// Match both single `[p014-s0005]` and merged `[p014-s0005,p014-s0006]` markers.
	idBytes := []byte(sentenceID)
	offset := 0
	for {
		idx := bytes.Index(raw[offset:], idBytes)
		if idx < 0 {
			return false
		}
		start := offset + idx
		end := start + len(idBytes)
		beforeOK := start > 0 && (raw[start-1] == '[' || raw[start-1] == ',')
		afterOK := end < len(raw) && (raw[end] == ']' || raw[end] == ',')
		if beforeOK && afterOK {
			return true
		}
		offset = end
	}
}

// KoSyncXPointerToProgress maps a crengine EPUB XPointer pushed by KOReader back to Varrovox's
// (chapterFile, sentenceID, positionMS) so opening the web/audio reader lands on the exact sentence.
func (s *Service) KoSyncXPointerToProgress(slug, xpointer string) (chapterFile, sentenceID string, positionMS int64, ok bool) {
	m := docFragRe.FindStringSubmatch(strings.TrimSpace(xpointer))
	if m == nil {
		return "", "", 0, false
	}
	fragNum := 1
	if m[1] != "" {
		if n, err := strconv.Atoi(m[1]); err == nil && n >= 1 {
			fragNum = n
		}
	}
	spineIdx := fragNum - 1

	segDoc, err := s.loadSegmentsDoc(slug)
	if err != nil || spineIdx < 0 || spineIdx >= len(segDoc.Spine) {
		return "", "", 0, false
	}
	spineHref := segDoc.Spine[spineIdx].Href

	var targetBlock *domNode
	var targetOffset int
	var origBody *domNode

	dir, dirErr := s.BookDir(slug)
	if origEPUB, origErr := s.ResolveOriginalEPUB(slug); origErr == nil {
		if rawOrig, err := readEPUBEntry(origEPUB, spineHref); err == nil {
			origBody = parseBodyDOM(rawOrig)
			if origBody != nil {
				landed, textOff := walkCrengineXPointer(origBody, m[2], m[3])
				targetBlock, targetOffset = resolveXPointerBlock(origBody, landed, textOff)
			}
		}
	}

	// 1. Primary path: exact DOM block path + character offset in segmented xhtml/
	if targetBlock != nil && dirErr == nil {
		if rawSeg, err := readSegmentedXHTML(dir, spineHref); err == nil {
			if segBody := parseBodyDOM(rawSeg); segBody != nil {
				if segBlk := findElemByCanonPath(segBody, targetBlock.canonPath()); segBlk != nil {
					if sid := pickSpanForOffset(collectBlockSpanRanges(segBlk), targetOffset); sid != "" {
						sentenceID = sid
					}
				}
			}
		}
	}

	// 2. Fallback path (when xhtml/ is absent): full block matching + offset selection
	if sentenceID == "" && targetBlock != nil {
		groups := groupSpineBlocks(segDoc.Segments, spineIdx)
		blkFullTxt := targetBlock.fullText()
		targetNorm := normalizeMatchText(blkFullTxt)
		targetRaw := collapseSpace(blkFullTxt)
		targetOrd := -1
		if origBody != nil {
			for i, b := range collectLeafTextBlocks(origBody) {
				if b == targetBlock {
					targetOrd = i
					break
				}
			}
		}
		var bestGroup *blockGroup
		bestScore := 0
		bestDist := 1 << 30
		for i := range groups {
			sc := blockMatchScore(groups[i].fullNorm, targetNorm)
			if sc == 0 && targetNorm == "" && targetRaw != "" && groups[i].fullRaw == targetRaw {
				sc = 5000
			}
			if sc == 0 {
				continue
			}
			dist := 0
			if targetOrd >= 0 {
				dist = absInt(i - targetOrd)
			}
			if sc > bestScore || (sc == bestScore && dist < bestDist) {
				bestScore = sc
				bestDist = dist
				bestGroup = &groups[i]
			}
		}
		if bestGroup != nil && len(bestGroup.segs) > 0 {
			sentenceID = bestGroup.segs[0].ID
			if targetOffset > 0 {
				var c wsCollapser
				for i, seg := range bestGroup.segs {
					if i > 0 {
						c.advance(" ")
					}
					start := c.count
					c.advance(seg.Text)
					end := c.count
					if c.inSpace && end > start {
						end--
					}
					sentenceID = seg.ID
					if targetOffset < end {
						break
					}
				}
			}
		}
	}

	// 3. Final fallback: first segment in this spine item (e.g. XPointer pointed to /body with no path)
	if sentenceID == "" {
		for _, seg := range segDoc.Segments {
			if seg.SpineIndex == spineIdx {
				sentenceID = seg.ID
				break
			}
		}
	}
	if sentenceID == "" {
		return "", "", 0, false
	}

	// Resolve chapterFile + positionMS from alignment.json if rendered
	if align, err := s.loadAlignment(slug); err == nil && align != nil {
		type alignHit struct {
			file    string
			segID   string
			startMS int64
		}
		byID := map[string]alignHit{}
		for _, ch := range align.Chapters {
			for _, seg := range ch.Segments {
				if seg.ID != nil && *seg.ID != "" {
					byID[*seg.ID] = alignHit{file: ch.File, segID: *seg.ID, startMS: seg.StartMS}
				}
			}
		}
		if hit, ok := byID[sentenceID]; ok {
			return hit.file, hit.segID, hit.startMS, true
		}
		// Skipped/non-spoken segments (e.g. scene dividers like "· · ·") appear in segments.json
		// and script/*.md but not alignment.json: snap to the nearest rendered segment in the
		// same spine item so audio position stays accurate instead of resetting to 0ms.
		segIdx := -1
		for i := range segDoc.Segments {
			if segDoc.Segments[i].ID == sentenceID {
				segIdx = i
				break
			}
		}
		if segIdx >= 0 {
			for j := segIdx + 1; j < len(segDoc.Segments) && segDoc.Segments[j].SpineIndex == spineIdx; j++ {
				if hit, ok := byID[segDoc.Segments[j].ID]; ok {
					return hit.file, hit.segID, hit.startMS, true
				}
			}
			for j := segIdx - 1; j >= 0 && segDoc.Segments[j].SpineIndex == spineIdx; j-- {
				if hit, ok := byID[segDoc.Segments[j].ID]; ok {
					return hit.file, hit.segID, hit.startMS, true
				}
			}
		}
	}

	// Fallback for unrendered chapters: find which script/*.md file references this sentenceID
	if dirErr == nil {
		if cfg, err := readBookToml(filepath.Join(dir, "book.toml")); err == nil {
			for _, ch := range cfg.Chapters {
				raw, err := os.ReadFile(filepath.Join(dir, "script", ch.File))
				if err == nil && scriptContainsSentenceID(raw, sentenceID) {
					return ch.File, sentenceID, 0, true
				}
			}
		}
	}
	return "", sentenceID, 0, false
}
