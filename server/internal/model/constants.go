package model

import "strings"

const (
	DefaultVoice     = "bm_lewis"
	DefaultLang      = "b"
	DefaultSpeed     = 1.0
	DefaultUserID    = "default"
	CacheCoverPrefix = "@cache/covers/"

	JobStatusQueued    = "queued"
	JobStatusRunning   = "running"
	JobStatusDone      = "done"
	JobStatusFailed    = "failed"
	JobStatusCancelled = "cancelled"

	JobKindExtract        = "extract"
	JobKindImportAudio    = "import_audio"
	JobKindAlign          = "align"
	JobKindScan           = "scan"
	JobKindPrepAI         = "prep_ai"
	JobKindRender         = "render"
	JobKindPackage        = "package"
	JobKindEnrichMetadata = "enrich_metadata"
)

func IsTerminalJobStatus(status string) bool {
	switch status {
	case JobStatusDone, JobStatusFailed, JobStatusCancelled:
		return true
	default:
		return false
	}
}

// DefaultPauseConfig returns the standard TTS narration pause defaults so unextracted
// external books never serialize all-zero pauses when edited in Book Settings.
func DefaultPauseConfig() PauseConfig {
	return PauseConfig{
		Heading:      1.0,
		Subheading:   0.8,
		Paragraph:    0.5,
		Section:      1.4,
		ChapterStart: 0.5,
		ChapterEnd:   2.0,
	}
}

func CanAccessTags(isAdmin bool, allowedTags, bookTags []string) bool {
	if isAdmin || len(allowedTags) == 0 {
		return true
	}
	allowed := map[string]bool{}
	for _, t := range allowedTags {
		if norm := strings.ToLower(strings.TrimSpace(t)); norm != "" {
			allowed[norm] = true
		}
	}
	if len(allowed) == 0 {
		return true
	}
	for _, bt := range bookTags {
		if allowed[strings.ToLower(strings.TrimSpace(bt))] {
			return true
		}
	}
	return false
}

func IsBookReadyToSync(b BookRow) bool {
	return b.HasEPUB && b.HasExternalAudio && !b.HasAlignment && !b.Missing && !b.Hidden
}
