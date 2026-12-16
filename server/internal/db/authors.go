package db

import (
	"database/sql"
	"fmt"
	"strings"

	"github.com/google/uuid"

	"github.com/varrovox/varrovox/server/internal/textnorm"
)

const authorSelectColumns = `id, slug, name, sort_name, norm_key, bio, created_at, updated_at`

func scanAuthorRow(sc rowScanner) (*AuthorRow, error) {
	var a AuthorRow
	if err := sc.Scan(&a.ID, &a.Slug, &a.Name, &a.SortName, &a.NormKey, &a.Bio, &a.CreatedAt, &a.UpdatedAt); err != nil {
		return nil, err
	}
	return &a, nil
}

func ensureAuthorTx(tx *sql.Tx, name string) (*AuthorRow, error) {
	name = textnorm.NormalizeAuthorDisplay(name)
	normKey := textnorm.NormalizeAuthorKey(name)
	if name == "" || normKey == "" || textnorm.GenericAuthors[normKey] {
		return nil, nil
	}
	a, err := scanAuthorRow(tx.QueryRow(`SELECT `+authorSelectColumns+` FROM authors WHERE norm_key = ?`, normKey))
	if err == nil {
		return a, nil
	}
	if err != sql.ErrNoRows {
		return nil, err
	}
	now := nowUTC()
	created := AuthorRow{
		ID:        "aut-" + uuid.NewString()[:12],
		Slug:      allocUniqueSlugTx(tx, "authors", textnorm.OrgSlug(name), ""),
		Name:      name,
		SortName:  textnorm.AuthorSortName(name),
		NormKey:   normKey,
		CreatedAt: now,
		UpdatedAt: now,
	}
	if _, err := tx.Exec(`
		INSERT INTO authors (id, slug, name, sort_name, norm_key, bio, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, '', ?, ?)
	`, created.ID, created.Slug, created.Name, created.SortName, created.NormKey, created.CreatedAt, created.UpdatedAt); err != nil {
		return nil, err
	}
	return &created, nil
}

func syncBookAuthorsTx(tx *sql.Tx, bookSlug, rawAuthor string) error {
	if _, err := tx.Exec(`DELETE FROM book_authors WHERE book_slug = ?`, bookSlug); err != nil {
		return err
	}
	for i, pa := range textnorm.ParseAuthorList(rawAuthor) {
		aut, err := ensureAuthorTx(tx, pa.Name)
		if err != nil {
			return err
		}
		if aut == nil {
			continue
		}
		if _, err := tx.Exec(`
			INSERT OR IGNORE INTO book_authors (book_slug, author_id, role, position)
			VALUES (?, ?, ?, ?)
		`, bookSlug, aut.ID, pa.Role, i); err != nil {
			return err
		}
	}
	return nil
}

func refreshBookDenormalizedAuthorTx(tx *sql.Tx, bookSlug string) error {
	names, err := queryStringsTx(tx, `
		SELECT a.name
		FROM book_authors ba
		JOIN authors a ON a.id = ba.author_id
		WHERE ba.book_slug = ? AND ba.role = 'author'
		ORDER BY ba.position ASC, a.name COLLATE NOCASE ASC
	`, bookSlug)
	if err != nil {
		return err
	}
	var nonEmpty []string
	for _, n := range names {
		if n != "" {
			nonEmpty = append(nonEmpty, n)
		}
	}
	if len(nonEmpty) == 0 {
		return nil
	}
	_, err = tx.Exec(`UPDATE books SET author = ?, updated_at = ? WHERE slug = ?`, strings.Join(nonEmpty, ", "), nowUTC(), bookSlug)
	return err
}

func pruneEmptyAuthorsTx(tx *sql.Tx) error {
	_, err := tx.Exec(`
		DELETE FROM authors
		WHERE bio = ''
		  AND NOT EXISTS (SELECT 1 FROM book_authors ba WHERE ba.author_id = authors.id)
	`)
	return err
}

func (d *DB) ListAuthors() ([]AuthorRow, error) {
	rows, err := d.sql.Query(`SELECT ` + authorSelectColumns + ` FROM authors ORDER BY sort_name COLLATE NOCASE ASC, name COLLATE NOCASE ASC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []AuthorRow{}
	for rows.Next() {
		a, err := scanAuthorRow(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *a)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

func scanBookAuthorLinks(rows *sql.Rows) ([]BookAuthorLink, error) {
	out := []BookAuthorLink{}
	for rows.Next() {
		var l BookAuthorLink
		if err := rows.Scan(&l.BookSlug, &l.AuthorID, &l.AuthorSlug, &l.AuthorName, &l.Role, &l.Position); err != nil {
			return nil, err
		}
		out = append(out, l)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

func (d *DB) ListBookAuthorsForBook(bookSlug string) ([]BookAuthorLink, error) {
	rows, err := d.sql.Query(`
		SELECT ba.book_slug, ba.author_id, a.slug, a.name, ba.role, ba.position
		FROM book_authors ba
		JOIN authors a ON a.id = ba.author_id
		WHERE ba.book_slug = ?
		ORDER BY CASE WHEN ba.role = 'author' THEN 0 ELSE 1 END ASC, ba.position ASC
	`, bookSlug)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return scanBookAuthorLinks(rows)
}

func (d *DB) ListAllBookAuthors() ([]BookAuthorLink, error) {
	rows, err := d.sql.Query(`
		SELECT ba.book_slug, ba.author_id, a.slug, a.name, ba.role, ba.position
		FROM book_authors ba
		JOIN authors a ON a.id = ba.author_id
		ORDER BY ba.author_id ASC, ba.position ASC
	`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return scanBookAuthorLinks(rows)
}

func (d *DB) UpdateAuthor(slug string, name, bio *string) (*AuthorRow, error) {
	tx, err := d.sql.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()

	cur, err := scanAuthorRow(tx.QueryRow(`SELECT `+authorSelectColumns+` FROM authors WHERE slug = ?`, slug))
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}

	nameChanged := false
	if name != nil {
		v := textnorm.NormalizeAuthorDisplay(*name)
		nk := textnorm.NormalizeAuthorKey(v)
		if v == "" || nk == "" {
			return nil, fmt.Errorf("author name cannot be empty")
		}
		if err := checkNormKeyConflictTx(tx, "authors", "author", nk, cur.ID); err != nil {
			return nil, err
		}
		cur.Name = v
		cur.SortName = textnorm.AuthorSortName(v)
		cur.NormKey = nk
		cur.Slug = allocUniqueSlugTx(tx, "authors", textnorm.OrgSlug(v), cur.ID)
		nameChanged = true
	}
	if bio != nil {
		cur.Bio = textnorm.TruncateRunes(strings.TrimSpace(*bio), 4000)
	}
	cur.UpdatedAt = nowUTC()

	if _, err := tx.Exec(`
		UPDATE authors SET slug = ?, name = ?, sort_name = ?, norm_key = ?, bio = ?, updated_at = ?
		WHERE id = ?
	`, cur.Slug, cur.Name, cur.SortName, cur.NormKey, cur.Bio, cur.UpdatedAt, cur.ID); err != nil {
		return nil, err
	}

	if nameChanged {
		bSlugs, err := queryStringsTx(tx, `SELECT DISTINCT book_slug FROM book_authors WHERE author_id = ?`, cur.ID)
		if err != nil {
			return nil, err
		}
		for _, bs := range bSlugs {
			if err := refreshBookDenormalizedAuthorTx(tx, bs); err != nil {
				return nil, err
			}
			if err := lockBookFieldsTx(tx, bs, []string{"author"}, nil); err != nil {
				return nil, err
			}
		}
	}
	return cur, tx.Commit()
}

func (d *DB) MergeAuthors(targetSlug, sourceSlug string) (*AuthorRow, error) {
	if targetSlug == "" || sourceSlug == "" || targetSlug == sourceSlug {
		return nil, fmt.Errorf("invalid merge slugs")
	}
	tx, err := d.sql.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()

	target, err := scanAuthorRow(tx.QueryRow(`SELECT `+authorSelectColumns+` FROM authors WHERE slug = ?`, targetSlug))
	if err != nil {
		return nil, fmt.Errorf("target author %q not found", targetSlug)
	}
	source, err := scanAuthorRow(tx.QueryRow(`SELECT `+authorSelectColumns+` FROM authors WHERE slug = ?`, sourceSlug))
	if err != nil {
		return nil, fmt.Errorf("source author %q not found", sourceSlug)
	}

	rows, err := tx.Query(`SELECT book_slug, role, position FROM book_authors WHERE author_id = ?`, source.ID)
	if err != nil {
		return nil, err
	}
	type link struct {
		bookSlug string
		role     string
		pos      int
	}
	var links []link
	for rows.Next() {
		var l link
		if err := rows.Scan(&l.bookSlug, &l.role, &l.pos); err != nil {
			rows.Close()
			return nil, err
		}
		links = append(links, l)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, err
	}
	rows.Close()

	for _, l := range links {
		if _, err := tx.Exec(`INSERT OR IGNORE INTO book_authors (book_slug, author_id, role, position) VALUES (?, ?, ?, ?)`,
			l.bookSlug, target.ID, l.role, l.pos); err != nil {
			return nil, err
		}
	}
	if _, err := tx.Exec(`DELETE FROM book_authors WHERE author_id = ?`, source.ID); err != nil {
		return nil, err
	}
	if _, err := tx.Exec(`DELETE FROM authors WHERE id = ?`, source.ID); err != nil {
		return nil, err
	}

	seen := map[string]bool{}
	for _, l := range links {
		if seen[l.bookSlug] {
			continue
		}
		seen[l.bookSlug] = true
		if err := refreshBookDenormalizedAuthorTx(tx, l.bookSlug); err != nil {
			return nil, err
		}
		if err := lockBookFieldsTx(tx, l.bookSlug, []string{"author"}, nil); err != nil {
			return nil, err
		}
	}
	if target.Bio == "" && source.Bio != "" {
		target.Bio = source.Bio
		if _, err := tx.Exec(`UPDATE authors SET bio = ?, updated_at = ? WHERE id = ?`, target.Bio, nowUTC(), target.ID); err != nil {
			return nil, err
		}
	}
	return target, tx.Commit()
}

func (d *DB) SwapAuthorToNarrator(authorSlug, replacementAuthor string) (int, error) {
	tx, err := d.sql.Begin()
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()

	aut, err := scanAuthorRow(tx.QueryRow(`SELECT `+authorSelectColumns+` FROM authors WHERE slug = ?`, authorSlug))
	if err != nil {
		return 0, fmt.Errorf("author %q not found", authorSlug)
	}

	bookSlugs, err := queryStringsTx(tx, `SELECT DISTINCT book_slug FROM book_authors WHERE author_id = ? AND role = 'author'`, aut.ID)
	if err != nil {
		return 0, err
	}

	repl := strings.TrimSpace(replacementAuthor)
	now := nowUTC()
	for _, bs := range bookSlugs {
		if _, err := tx.Exec(`
			UPDATE books
			SET narrator = CASE WHEN narrator = '' THEN ? ELSE narrator END,
			    author = ?,
			    updated_at = ?
			WHERE slug = ?
		`, aut.Name, repl, now, bs); err != nil {
			return 0, err
		}
		if err := syncBookAuthorsTx(tx, bs, repl); err != nil {
			return 0, err
		}
		if err := lockBookFieldsTx(tx, bs, []string{"author", "narrator"}, nil); err != nil {
			return 0, err
		}
	}
	if err := pruneEmptyAuthorsTx(tx); err != nil {
		return 0, err
	}
	return len(bookSlugs), tx.Commit()
}
