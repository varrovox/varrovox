package db

import (
	"database/sql"
	"fmt"
	"strings"

	"github.com/google/uuid"

	"github.com/varrovox/varrovox/server/internal/textnorm"
)

const collectionSelectColumns = `id, slug, name, sort_name, description, cover_path, kind, collapse_on_shelf, owner_user_id, auto_created, created_at, updated_at`

func scanCollectionRow(sc rowScanner) (*CollectionRow, error) {
	var c CollectionRow
	var col, auto int
	if err := sc.Scan(&c.ID, &c.Slug, &c.Name, &c.SortName, &c.Description, &c.CoverPath, &c.Kind, &col, &c.OwnerUserID, &auto, &c.CreatedAt, &c.UpdatedAt); err != nil {
		return nil, err
	}
	c.CollapseOnShelf = col != 0
	c.AutoCreated = auto != 0
	return &c, nil
}

func normalizeCollectionKind(kind string) string {
	switch strings.ToLower(strings.TrimSpace(kind)) {
	case "universe":
		return "universe"
	case "catalog":
		return "catalog"
	case "playlist":
		return "playlist"
	default:
		return "manual"
	}
}

func (d *DB) ListCollectionsForUser(userID string) ([]CollectionRow, error) {
	userID = normUserID(userID)
	rows, err := d.sql.Query(`
		SELECT `+collectionSelectColumns+`
		FROM collections
		WHERE owner_user_id = '' OR owner_user_id = ?
		ORDER BY CASE WHEN owner_user_id = '' THEN 0 ELSE 1 END ASC, sort_name COLLATE NOCASE ASC, name COLLATE NOCASE ASC
	`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []CollectionRow{}
	for rows.Next() {
		c, err := scanCollectionRow(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *c)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

func (d *DB) GetCollectionBySlug(slug string) (*CollectionRow, error) {
	c, err := scanCollectionRow(d.sql.QueryRow(`SELECT `+collectionSelectColumns+` FROM collections WHERE slug = ?`, slug))
	if err == sql.ErrNoRows {
		return nil, nil
	}
	return c, err
}

func (d *DB) CountPrivateCollectionsForUser(userID string) (int, error) {
	userID = normUserID(userID)
	var n int
	err := d.sql.QueryRow(`SELECT COUNT(*) FROM collections WHERE owner_user_id = ?`, userID).Scan(&n)
	return n, err
}

func privateCollectionSlugBase(name, id string) string {
	base := textnorm.OrgSlug(name)
	suffix := strings.TrimPrefix(id, "col-")
	if len(suffix) > 6 {
		suffix = suffix[:6]
	}
	if suffix != "" {
		return base + "-" + suffix
	}
	return base
}

func (d *DB) CreateCollection(name, description, kind string, collapseOnShelf bool, ownerUserID string, autoCreated bool) (*CollectionRow, error) {
	name = textnorm.TruncateRunes(textnorm.CleanWhitespace(name), 200)
	if name == "" {
		return nil, fmt.Errorf("collection name is required")
	}
	if ownerUserID != "" {
		ownerUserID = normUserID(ownerUserID)
	}
	kind = normalizeCollectionKind(kind)
	tx, err := d.sql.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()

	now := nowUTC()
	colID := "col-" + uuid.NewString()[:12]
	slugBase := textnorm.OrgSlug(name)
	if ownerUserID != "" {
		// Append an opaque suffix on private collections so slug allocation never acts as a
		// cross-user existence oracle for another user's private collection name.
		slugBase = privateCollectionSlugBase(name, colID)
	}
	c := CollectionRow{
		ID:              colID,
		Slug:            allocUniqueSlugTx(tx, "collections", slugBase, ""),
		Name:            name,
		SortName:        textnorm.SeriesSortName(name),
		Description:     textnorm.TruncateRunes(strings.TrimSpace(description), 4000),
		Kind:            kind,
		CollapseOnShelf: collapseOnShelf,
		OwnerUserID:     ownerUserID,
		AutoCreated:     autoCreated,
		CreatedAt:       now,
		UpdatedAt:       now,
	}
	if _, err := tx.Exec(`
		INSERT INTO collections (id, slug, name, sort_name, description, cover_path, kind, collapse_on_shelf, owner_user_id, auto_created, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, '', ?, ?, ?, ?, ?, ?)
	`, c.ID, c.Slug, c.Name, c.SortName, c.Description, c.Kind, boolToInt(c.CollapseOnShelf), c.OwnerUserID, boolToInt(c.AutoCreated), c.CreatedAt, c.UpdatedAt); err != nil {
		return nil, err
	}
	return &c, tx.Commit()
}

func (d *DB) EnsureAutoCollection(name, kind string, collapseOnShelf bool) (*CollectionRow, error) {
	name = textnorm.CleanWhitespace(name)
	if name == "" {
		return nil, nil
	}
	row := d.sql.QueryRow(`
		SELECT `+collectionSelectColumns+`
		FROM collections WHERE owner_user_id = '' AND LOWER(name) = LOWER(?) LIMIT 1
	`, name)
	if existing, err := scanCollectionRow(row); err == nil {
		return existing, nil
	}
	return d.CreateCollection(name, "", kind, collapseOnShelf, "", true)
}

func (d *DB) UpdateCollection(slug string, name, description, kind, coverPath *string, collapseOnShelf *bool, ownerUserID *string) (*CollectionRow, error) {
	tx, err := d.sql.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()

	cur, err := scanCollectionRow(tx.QueryRow(`SELECT `+collectionSelectColumns+` FROM collections WHERE slug = ?`, slug))
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}

	if ownerUserID != nil {
		if *ownerUserID == "" {
			cur.OwnerUserID = ""
		} else {
			cur.OwnerUserID = normUserID(*ownerUserID)
		}
	}
	if name != nil {
		v := textnorm.TruncateRunes(textnorm.CleanWhitespace(*name), 200)
		if v == "" {
			return nil, fmt.Errorf("collection name cannot be empty")
		}
		cur.Name = v
		cur.SortName = textnorm.SeriesSortName(v)
		slugBase := textnorm.OrgSlug(v)
		if cur.OwnerUserID != "" {
			slugBase = privateCollectionSlugBase(v, cur.ID)
		}
		cur.Slug = allocUniqueSlugTx(tx, "collections", slugBase, cur.ID)
	}
	if description != nil {
		cur.Description = textnorm.TruncateRunes(strings.TrimSpace(*description), 4000)
	}
	if kind != nil {
		cur.Kind = normalizeCollectionKind(*kind)
	}
	if coverPath != nil {
		cur.CoverPath = strings.TrimSpace(*coverPath)
	}
	if collapseOnShelf != nil {
		cur.CollapseOnShelf = *collapseOnShelf
	}
	cur.AutoCreated = false
	cur.UpdatedAt = nowUTC()

	if _, err := tx.Exec(`
		UPDATE collections
		SET slug = ?, name = ?, sort_name = ?, description = ?, cover_path = ?, kind = ?, collapse_on_shelf = ?, owner_user_id = ?, auto_created = 0, updated_at = ?
		WHERE id = ?
	`, cur.Slug, cur.Name, cur.SortName, cur.Description, cur.CoverPath, cur.Kind, boolToInt(cur.CollapseOnShelf), cur.OwnerUserID, cur.UpdatedAt, cur.ID); err != nil {
		return nil, err
	}
	return cur, tx.Commit()
}

func (d *DB) DeleteCollection(slug string) error {
	tx, err := d.sql.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var id string
	if err := tx.QueryRow(`SELECT id FROM collections WHERE slug = ?`, slug).Scan(&id); err != nil {
		if err == sql.ErrNoRows {
			return nil
		}
		return err
	}
	if _, err := tx.Exec(`DELETE FROM collection_items WHERE collection_id = ?`, id); err != nil {
		return err
	}
	if _, err := tx.Exec(`DELETE FROM collections WHERE id = ?`, id); err != nil {
		return err
	}
	return tx.Commit()
}

func (d *DB) AddCollectionItems(collectionID string, bookSlugs, seriesIDs []string) error {
	if collectionID == "" || (len(bookSlugs) == 0 && len(seriesIDs) == 0) {
		return nil
	}
	tx, err := d.sql.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()

	var maxPos int
	if err := tx.QueryRow(`SELECT COALESCE(MAX(position), -1) FROM collection_items WHERE collection_id = ?`, collectionID).Scan(&maxPos); err != nil {
		return err
	}
	now := nowUTC()
	addKind := func(itemType string, ids []string) error {
		for _, id := range ids {
			id = strings.TrimSpace(id)
			if id == "" {
				continue
			}
			maxPos++
			if _, err := tx.Exec(`
				INSERT OR IGNORE INTO collection_items (collection_id, item_type, item_id, position, added_at)
				VALUES (?, ?, ?, ?, ?)
			`, collectionID, itemType, id, maxPos, now); err != nil {
				return err
			}
		}
		return nil
	}
	if err := addKind("series", seriesIDs); err != nil {
		return err
	}
	if err := addKind("book", bookSlugs); err != nil {
		return err
	}
	if _, err := tx.Exec(`UPDATE collections SET updated_at = ? WHERE id = ?`, now, collectionID); err != nil {
		return err
	}
	return tx.Commit()
}

func (d *DB) RemoveCollectionItems(collectionID string, bookSlugs, seriesIDs []string) error {
	if collectionID == "" || (len(bookSlugs) == 0 && len(seriesIDs) == 0) {
		return nil
	}
	tx, err := d.sql.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for _, sid := range seriesIDs {
		if _, err := tx.Exec(`DELETE FROM collection_items WHERE collection_id = ? AND item_type = 'series' AND item_id = ?`, collectionID, sid); err != nil {
			return err
		}
	}
	for _, bs := range bookSlugs {
		if _, err := tx.Exec(`DELETE FROM collection_items WHERE collection_id = ? AND item_type = 'book' AND item_id = ?`, collectionID, bs); err != nil {
			return err
		}
	}
	if _, err := tx.Exec(`UPDATE collections SET updated_at = ? WHERE id = ?`, nowUTC(), collectionID); err != nil {
		return err
	}
	return tx.Commit()
}

func (d *DB) ListAllCollectionItems() ([]CollectionItemRow, error) {
	rows, err := d.sql.Query(`
		SELECT collection_id, item_type, item_id, position, added_at
		FROM collection_items
		ORDER BY collection_id ASC, position ASC, added_at ASC
	`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []CollectionItemRow{}
	for rows.Next() {
		var it CollectionItemRow
		if err := rows.Scan(&it.CollectionID, &it.ItemType, &it.ItemID, &it.Position, &it.AddedAt); err != nil {
			return nil, err
		}
		out = append(out, it)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

func (d *DB) ListCollectionItemsForUser(userID string) ([]CollectionItemRow, error) {
	userID = normUserID(userID)
	rows, err := d.sql.Query(`
		SELECT ci.collection_id, ci.item_type, ci.item_id, ci.position, ci.added_at
		FROM collection_items ci
		INNER JOIN collections c ON c.id = ci.collection_id
		WHERE c.owner_user_id = '' OR c.owner_user_id = ?
		ORDER BY ci.collection_id ASC, ci.position ASC, ci.added_at ASC
	`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []CollectionItemRow{}
	for rows.Next() {
		var it CollectionItemRow
		if err := rows.Scan(&it.CollectionID, &it.ItemType, &it.ItemID, &it.Position, &it.AddedAt); err != nil {
			return nil, err
		}
		out = append(out, it)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return out, nil
}
