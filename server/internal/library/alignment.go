package library

import (
	"encoding/json"
	"os"
	"path/filepath"
)

func ReadAlignmentFile(path string) (*AlignmentFile, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var al AlignmentFile
	if err := json.Unmarshal(raw, &al); err != nil {
		return nil, err
	}
	return &al, nil
}

func (s *Service) ReadAlignment(slug string) (*AlignmentFile, error) {
	dir, err := s.BookDir(slug)
	if err != nil {
		return nil, err
	}
	return ReadAlignmentFile(filepath.Join(dir, "out", "alignment.json"))
}
