package db

import "database/sql"

func (d *DB) ReplacePendingProposals(bookSlug string, items []ProposalRow) error {
	tx, err := d.sql.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.Exec(`DELETE FROM prep_proposals WHERE book_slug = ? AND status = 'pending'`, bookSlug); err != nil {
		return err
	}
	now := nowUTC()
	for _, p := range items {
		if p.CreatedAt == "" {
			p.CreatedAt = now
		}
		if p.Status == "" {
			p.Status = "pending"
		}
		if _, err := tx.Exec(`
			INSERT INTO prep_proposals (id, book_slug, kind, target, payload_json, rationale, status, created_at)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?)
		`, p.ID, bookSlug, p.Kind, p.Target, p.PayloadJSON, p.Rationale, p.Status, p.CreatedAt); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func (d *DB) ListProposals(bookSlug string) ([]ProposalRow, error) {
	rows, err := d.sql.Query(`
		SELECT id, book_slug, kind, target, payload_json, rationale, status, created_at
		FROM prep_proposals WHERE book_slug = ? ORDER BY created_at DESC, kind ASC, target ASC
	`, bookSlug)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []ProposalRow{}
	for rows.Next() {
		var p ProposalRow
		if err := rows.Scan(&p.ID, &p.BookSlug, &p.Kind, &p.Target, &p.PayloadJSON, &p.Rationale, &p.Status, &p.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

func (d *DB) GetProposal(id string) (*ProposalRow, error) {
	var p ProposalRow
	err := d.sql.QueryRow(`
		SELECT id, book_slug, kind, target, payload_json, rationale, status, created_at
		FROM prep_proposals WHERE id = ?
	`, id).Scan(&p.ID, &p.BookSlug, &p.Kind, &p.Target, &p.PayloadJSON, &p.Rationale, &p.Status, &p.CreatedAt)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &p, nil
}

func (d *DB) SetProposalStatus(id, status string) error {
	_, err := d.sql.Exec(`UPDATE prep_proposals SET status = ? WHERE id = ?`, status, id)
	return err
}

func (d *DB) CountAnnotationsForUserBook(bookSlug, userID string) (int, error) {
	userID = normUserID(userID)
	var n int
	err := d.sql.QueryRow(`SELECT COUNT(*) FROM annotations WHERE book_slug = ? AND user_id = ?`, bookSlug, userID).Scan(&n)
	return n, err
}

func (d *DB) CreateAnnotation(a AnnotationRow) error {
	a.UserID = normUserID(a.UserID)
	now := nowUTC()
	if a.CreatedAt == "" {
		a.CreatedAt = now
	}
	if a.UpdatedAt == "" {
		a.UpdatedAt = now
	}
	if a.Color == "" {
		a.Color = "amber"
	}
	_, err := d.sql.Exec(`
		INSERT INTO annotations (id, user_id, book_slug, kind, chapter_file, sentence_id, quote_text, note, color, resolved, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
	`, a.ID, a.UserID, a.BookSlug, a.Kind, a.ChapterFile, a.SentenceID, a.QuoteText, a.Note, a.Color, boolToInt(a.Resolved), a.CreatedAt, a.UpdatedAt)
	return err
}

func (d *DB) ListAnnotations(bookSlug, userID string, includeAllFlags bool) ([]AnnotationRow, error) {
	userID = normUserID(userID)
	query := `
		SELECT id, user_id, book_slug, kind, chapter_file, sentence_id, quote_text, note, color, resolved, created_at, updated_at
		FROM annotations WHERE book_slug = ? AND user_id = ? ORDER BY created_at DESC
	`
	if includeAllFlags {
		query = `
			SELECT id, user_id, book_slug, kind, chapter_file, sentence_id, quote_text, note, color, resolved, created_at, updated_at
			FROM annotations WHERE book_slug = ? AND (user_id = ? OR kind = 'pronunciation_flag') ORDER BY created_at DESC
		`
	}
	rows, err := d.sql.Query(query, bookSlug, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []AnnotationRow{}
	for rows.Next() {
		var a AnnotationRow
		var res int
		if err := rows.Scan(&a.ID, &a.UserID, &a.BookSlug, &a.Kind, &a.ChapterFile, &a.SentenceID, &a.QuoteText, &a.Note, &a.Color, &res, &a.CreatedAt, &a.UpdatedAt); err != nil {
			return nil, err
		}
		a.Resolved = res != 0
		out = append(out, a)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

func (d *DB) UpdateAnnotation(bookSlug, id, userID string, isAdmin bool, note *string, color *string, resolved *bool) (*AnnotationRow, error) {
	userID = normUserID(userID)
	var a AnnotationRow
	var res int
	err := d.sql.QueryRow(`
		SELECT id, user_id, book_slug, kind, chapter_file, sentence_id, quote_text, note, color, resolved, created_at, updated_at
		FROM annotations WHERE id = ? AND book_slug = ?
	`, id, bookSlug).Scan(&a.ID, &a.UserID, &a.BookSlug, &a.Kind, &a.ChapterFile, &a.SentenceID, &a.QuoteText, &a.Note, &a.Color, &res, &a.CreatedAt, &a.UpdatedAt)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if a.UserID != userID && !(isAdmin && a.Kind == "pronunciation_flag") {
		return nil, nil
	}
	a.Resolved = res != 0
	if note != nil {
		a.Note = *note
	}
	if color != nil && *color != "" {
		a.Color = *color
	}
	if resolved != nil && isAdmin {
		a.Resolved = *resolved
	}
	a.UpdatedAt = nowUTC()
	_, err = d.sql.Exec(`
		UPDATE annotations SET note=?, color=?, resolved=?, updated_at=? WHERE id=? AND book_slug=?
	`, a.Note, a.Color, boolToInt(a.Resolved), a.UpdatedAt, id, bookSlug)
	if err != nil {
		return nil, err
	}
	return &a, nil
}

func (d *DB) DeleteAnnotation(bookSlug, id, userID string, isAdmin bool) (string, error) {
	userID = normUserID(userID)
	tx, err := d.sql.Begin()
	if err != nil {
		return "", err
	}
	defer tx.Rollback()

	var kind string
	if isAdmin {
		err = tx.QueryRow(`SELECT kind FROM annotations WHERE id = ? AND book_slug = ? AND (user_id = ? OR kind = 'pronunciation_flag')`, id, bookSlug, userID).Scan(&kind)
	} else {
		err = tx.QueryRow(`SELECT kind FROM annotations WHERE id = ? AND book_slug = ? AND user_id = ?`, id, bookSlug, userID).Scan(&kind)
	}
	if err == sql.ErrNoRows {
		return "", nil
	}
	if err != nil {
		return "", err
	}

	var res sql.Result
	if isAdmin {
		res, err = tx.Exec(`DELETE FROM annotations WHERE id = ? AND book_slug = ? AND (user_id = ? OR kind = 'pronunciation_flag')`, id, bookSlug, userID)
	} else {
		res, err = tx.Exec(`DELETE FROM annotations WHERE id = ? AND book_slug = ? AND user_id = ?`, id, bookSlug, userID)
	}
	if err != nil {
		return "", err
	}
	affected, _ := res.RowsAffected()
	if err := tx.Commit(); err != nil {
		return "", err
	}
	if affected == 0 {
		return "", nil
	}
	return kind, nil
}

func (d *DB) ResolveFlagsForSentence(bookSlug, sentenceID string) error {
	if sentenceID == "" {
		return nil
	}
	_, err := d.sql.Exec(`
		UPDATE annotations SET resolved = 1, updated_at = ?
		WHERE book_slug = ? AND sentence_id = ? AND kind = 'pronunciation_flag' AND resolved = 0
	`, nowUTC(), bookSlug, sentenceID)
	return err
}
